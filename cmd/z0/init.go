// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/generate"
)

const mainTemplate = `package main

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/lifecycle"

	SCHEMA_IMPORT
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	owner := os.Getenv("Z0_OWNER")
	if owner != "" && !plainID(owner) {
		log.Fatal("Z0_OWNER must be an actor id: 1 to 128 characters, letters, digits and . _ : @ | + - only")
	}
	if owner != "" && len(os.Args) == 1 { // serving: say what the one name is for
		tail := "; if nobody can sign in as a person, use ` + "`policy force-activate`" + `"
		if _, err := os.Stat("policy/seed.json"); err != nil {
			tail = "" // with no seed and no version in force the policy engine says where to put one
		}
		n := 1 // the owner and the other admins named at init, counted once each
		for _, a := range admins {
			if a != owner {
				n++
			}
		}
		log.Printf("policy population: %s (from Z0_OWNER); the lock-out check counts %d in all (the owner and the other admins named at init); who may draft, approve and activate is the list of admins in policy/seed.json (the meta rows' who)%s", owner, n, tail)
	}
	schemas, err := policy.Schemas(schema.All) // the resources and the four of the policy
	if err != nil {
		log.Fatal(err)
	}
	// The first start puts policy/seed.json in force; after that the policy is changed through the API (docs/policy.md).
	z0.Run(schemas, policy.Options(policy.WithPopulation(people))...)
}

// people lists who is present: the people who could approve a change of the policy. z0 refuses a first policy that nobody present can
// change again. This is an input of that check, not a rule: who may approve is in the policy. Replace it with your own list (the accounts
// of your identity module, a table of yours); until then they are the person whose actor id is in Z0_OWNER and the other admins named at init.
func people(context.Context) ([]lifecycle.Present, error) {
	owner := os.Getenv("Z0_OWNER")
	if !plainID(owner) {
		return nil, errors.New("set Z0_OWNER to the actor id of the person who owns this app (1 to 128 characters: letters, digits and . _ : @ | + - only), or list your people in main.go")
	}
	present := []lifecycle.Present{{Actor: owner, Kind: z0.KindPerson}}
	for _, a := range admins {
		if a != owner {
			present = append(present, lifecycle.Present{Actor: a, Kind: z0.KindPerson})
		}
	}
	return present, nil
}

// admins are the other admins named by z0 init (-owner more than once): present besides Z0_OWNER, so the first start counts them.
var admins = []string{ADMINS}

func plainID(s string) bool {
	return s != "" && len(s) <= 128 && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._:@|+-", r))
	}) < 0
}
`

const invoiceTemplate = `// Package schema declares the resources of the application.
package schema

import "github.com/agentum-cloud/z0"

// Invoice is one invoice: a day, an amount and a free note. Who may reach it is a row of policy/seed.json, not code.
type Invoice struct {
	z0.Schema
}

// Fields lists the fields of an invoice.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Filter(),
		z0.Date("issued").Filter().Sort(),
		z0.Decimal("amount", 10, 2).Filter().Sort(),
		z0.Text("note").Optional(),
	}
}
`

// minAdmins is the fewest admins a template of meta rows can start with: four-eyes asks two approvers for a widening, none of them its writer.
var minAdmins = map[string]int{"person-only": 1, "policy-admin": 1, "four-eyes": 3}

// quoteList writes ids as the body of a Go []string literal.
func quoteList(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = strconv.Quote(id)
	}
	return strings.Join(q, ", ")
}

// metaTemplates are the shipped templates of meta rows a new app may start with.
var metaTemplates = []string{"person-only", "four-eyes", "policy-admin"}

// expand runs the offline command of the policy module on the template spec and returns the document it prints: the z0 tool links no
// module of contrib/, so it asks the module the app already requires. A test replaces it.
var expand = func(dir string, spec []byte) ([]byte, error) {
	c := exec.Command("go", "run", policyModule+"/cmd/z0policy", "expand", "-")
	// The policy module as the go.mod of the app resolves it (a replace included): no workspace file (a parent go.work could swap the code
	// that writes the first policy), no flag from the environment (-modfile, -overlay, -toolexec), never a download, never a change of go.mod.
	c.Dir, c.Stdin, c.Env = dir, bytes.NewReader(spec), append(os.Environ(), "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOWORK=off")
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	if err := c.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s(the version of go.mod must be in the module cache and have cmd/z0policy)", err, errs.String())
	}
	return out.Bytes(), nil
}

// policyModule is the module that holds the policy engine, its templates and the offline command.
const policyModule = "github.com/agentum-cloud/z0/contrib/policy"

// requiresPolicy says whether the go.mod file has a require of the policy module, in a require line or a require block (an exclude, a
// replace or a retract of it, or a comment, does not count; a text test: the go command decides the rest).
func requiresPolicy(file string) bool {
	b, _ := os.ReadFile(file) // #nosec G304 -- the go.mod of the project the operator runs z0 in
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		line, _, _ = strings.Cut(line, "//")
		f := strings.Fields(line)
		switch {
		case in && len(f) == 1 && f[0] == ")":
			in = false
		case in && len(f) >= 2 && f[0] == policyModule:
			return true
		case !in && len(f) == 2 && f[0] == "require" && f[1] == "(":
			in = true
		case !in && len(f) >= 3 && f[0] == "require" && f[1] == policyModule:
			return true
		}
	}
	return false
}

// goMod finds the go.mod of the module dir is in: dir or the nearest parent that has one.
func goMod(dir string) string {
	abs, err := filepath.Abs(dir)
	for err == nil {
		if _, err := os.Stat(filepath.Join(abs, "go.mod")); err == nil {
			return filepath.Join(abs, "go.mod")
		}
		next := filepath.Dir(abs)
		if next == abs {
			break
		}
		abs = next
	}
	return filepath.Join(dir, "go.mod")
}

// noPolicyModule is the refusal of a module that does not require the policy module, with the line to run.
func noPolicyModule() refusal {
	return refusal("go.mod does not require " + policyModule + ": run `go get " + policyModule + "` first (nothing is downloaded by z0): nothing written")
}

// seedSpec is the template spec of a new app: the owner-only rows for the generated resource and one template of meta rows.
// The meta template names who may change the policy: the owner alone, or every person (anyone) when the author asked for it.
func seedSpec(meta string, owners []string, anyone bool) []byte {
	who := map[string]any{"admins": owners}
	if anyone {
		who = map[string]any{"anyone": true}
	}
	spec, _ := json.Marshal(map[string]any{"templates": []any{
		map[string]any{"name": "z0/owner-only", "version": 1, "parameters": map[string]any{"resources": []string{"invoice"}}},
		map[string]any{"name": "z0/" + meta, "version": 2, "parameters": who},
	}})
	return spec
}

// plainID says whether s is an actor id the seed and the first start accept: 1 to 128 characters, letters, digits and . _ : @ | + - only.
func plainID(s string) bool {
	return s != "" && len(s) <= 128 && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._:@|+-", r)
	}) < 0
}

// refusal is an error of the request, not of the machine: exit 2.
type refusal string

func (r refusal) Error() string { return string(r) }

// initApp writes main.go, z0/schema/invoice.go, z0/migrations/ and policy/seed.json (the expansion of the shipped templates, meta being the
// one of meta rows) into dir, then the list of the schema types. It writes nothing when dir has no go.mod, already holds main.go, z0 or
// policy, or the seed cannot be made.
func initApp(dir, meta string, owners []string, anyone bool, stdout io.Writer) error {
	if !slices.Contains(metaTemplates, meta) {
		return refusal(fmt.Sprintf("-meta %q: one of %s", meta, strings.Join(metaTemplates, ", ")))
	}
	if len(owners) == 0 || slices.ContainsFunc(owners, func(o string) bool { return !plainID(o) }) {
		return refusal("the owner is required: -owner ID or Z0_OWNER, an actor id of 1 to 128 characters (letters, digits and . _ : @ | + - only); -owner may be repeated to name more admins: nothing written")
	}
	if len(slices.Compact(slices.Sorted(slices.Values(owners)))) != len(owners) {
		return refusal("-owner names the same admin twice: nothing written")
	}
	// The lock-out refuses a first policy that fewer people than the rule needs could complete: one more than "need" when the rule keeps the
	// confirmers apart from the writer (lifecycle.LockOut). Refuse here the seed that check would always refuse.
	if least := minAdmins[meta]; len(owners) < least { // -anyone too: the population of the lock-out is the admins named, and four-eyes starts with fewer than it needs only to be refused
		return refusal(fmt.Sprintf("-meta %s needs at least %d admins (two approvers apart from the writer), %d named: add another -owner, or use -meta person-only: nothing written", meta, least, len(owners)))
	}
	owner := owners[0]
	mod, err := modulePath(filepath.Join(dir, "go.mod"))
	if err != nil {
		return err
	}
	for _, name := range []string{"main.go", "z0", "policy"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return refusal(fmt.Sprintf("%s already exists in %s: nothing written", name, dir))
		}
	}
	if !requiresPolicy(filepath.Join(dir, "go.mod")) {
		return noPolicyModule()
	}
	seed, err := expand(dir, seedSpec(meta, owners, anyone))
	if err != nil {
		return fmt.Errorf("policy/seed.json: %w", err)
	}
	schemaDir := filepath.Join(dir, "z0", "schema")
	migrations := filepath.Join(dir, "z0", "migrations")
	for _, d := range []string{schemaDir, migrations, filepath.Join(dir, "policy")} {
		if err := os.MkdirAll(d, 0o755); err != nil { // #nosec G301 -- the source tree of a project, readable like any directory git makes
			return err
		}
	}
	files := map[string]string{
		filepath.Join(dir, "main.go"):             strings.NewReplacer("SCHEMA_IMPORT", strconv.Quote(mod+"/z0/schema"), "ADMINS", quoteList(owners[1:])).Replace(mainTemplate),
		filepath.Join(schemaDir, "invoice.go"):    invoiceTemplate,
		filepath.Join(dir, "policy", "seed.json"): string(seed) + "\n",
		// git keeps no empty directory.
		filepath.Join(migrations, ".gitkeep"): "",
	}
	for p, content := range files {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil { // #nosec G306 -- project source, readable like any file git checks out
			return err
		}
	}
	if _, err := generate.Generate(schemaDir); err != nil {
		return err
	}
	say(stdout, "z0 init: wrote main.go, z0/schema/invoice.go, z0/schema/"+generate.File+", z0/migrations/, policy/seed.json")
	say(stdout, "z0 init: the first start puts policy/seed.json in force (z0/owner-only, z0/"+meta+"); run it with Z0_OWNER="+owner+" (the first start counts "+strconv.Itoa(len(owners))+" in all: the owner and every other admin named with -owner), and add a sign-in (docs/auth.md)")
	if anyone {
		say(stdout, "z0 init: -anyone: EVERY person who signs in may draft, approve and activate a change of the policy; the start line names it")
	} else {
		say(stdout, "z0 init: the policy can be changed by: "+strings.Join(owners, ", ")+"; add admins through a policy change approved by one of them")
	}
	say(stdout, "z0 init: a trial with no sign-in is not available until a later release")
	if meta == "four-eyes" {
		say(stdout, "z0 init: z0/four-eyes: the admins are present at the first start through people() in main.go; keep at least three of them")
	}
	return nil
}

// modulePath returns the module path of a go.mod file.
func modulePath(file string) (string, error) {
	b, err := os.ReadFile(file) // #nosec G304 -- the go.mod of the project the operator runs z0 in
	if errors.Is(err, os.ErrNotExist) {
		return "", refusal("no go.mod in the directory: run go mod init first")
	}
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line, _, _ = strings.Cut(line, "//") // go.mod allows a comment after the module line
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return strings.Trim(f[1], `"`), nil
		}
	}
	return "", refusal("go.mod has no module line: run go mod init first")
}
