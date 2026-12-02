// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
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
		log.Printf("policy population: %s (from Z0_OWNER): the lock-out check counts this one person; who may approve and activate is in the policy (under person-only, any person who signs in)%s", owner, tail)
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
// of your identity module, a table of yours); until then the owner is the one person whose actor id is in Z0_OWNER.
func people(context.Context) ([]lifecycle.Present, error) {
	owner := os.Getenv("Z0_OWNER")
	if !plainID(owner) {
		return nil, errors.New("set Z0_OWNER to the actor id of the person who owns this app (1 to 128 characters: letters, digits and . _ : @ | + - only), or list your people in main.go")
	}
	return []lifecycle.Present{{Actor: owner, Kind: z0.KindPerson}}, nil
}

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
	b, _ := os.ReadFile(file)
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
func seedSpec(meta string) []byte {
	return []byte(`{"templates":[{"name":"z0/owner-only","version":1,"parameters":{"resources":["invoice"]}},{"name":"z0/` + meta + `","version":1}]}`)
}

// refusal is an error of the request, not of the machine: exit 2.
type refusal string

func (r refusal) Error() string { return string(r) }

// initApp writes main.go, z0/schema/invoice.go, z0/migrations/ and policy/seed.json (the expansion of the shipped templates, meta being the
// one of meta rows) into dir, then the list of the schema types. It writes nothing when dir has no go.mod, already holds main.go, z0 or
// policy, or the seed cannot be made.
func initApp(dir, meta string, stdout io.Writer) error {
	if !slices.Contains(metaTemplates, meta) {
		return refusal(fmt.Sprintf("-meta %q: one of %s", meta, strings.Join(metaTemplates, ", ")))
	}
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
	seed, err := expand(dir, seedSpec(meta))
	if err != nil {
		return fmt.Errorf("policy/seed.json: %w", err)
	}
	schemaDir := filepath.Join(dir, "z0", "schema")
	migrations := filepath.Join(dir, "z0", "migrations")
	for _, d := range []string{schemaDir, migrations, filepath.Join(dir, "policy")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	files := map[string]string{
		filepath.Join(dir, "main.go"):             strings.ReplaceAll(mainTemplate, "SCHEMA_IMPORT", strconv.Quote(mod+"/z0/schema")),
		filepath.Join(schemaDir, "invoice.go"):    invoiceTemplate,
		filepath.Join(dir, "policy", "seed.json"): string(seed) + "\n",
		// git keeps no empty directory.
		filepath.Join(migrations, ".gitkeep"): "",
	}
	for p, content := range files {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err
		}
	}
	if _, err := generate.Generate(schemaDir); err != nil {
		return err
	}
	say(stdout, "z0 init: wrote main.go, z0/schema/invoice.go, z0/schema/"+generate.File+", z0/migrations/, policy/seed.json")
	say(stdout, "z0 init: the first start puts policy/seed.json in force (z0/owner-only, z0/"+meta+"); set Z0_OWNER to the actor id of the person who owns the app (the one person the first start counts), and add a sign-in (docs/auth.md)")
	say(stdout, "z0 init: a trial with no sign-in is not available until a later release")
	if meta == "four-eyes" {
		say(stdout, "z0 init: z0/four-eyes needs three people listed by people() in main.go before the first start")
	}
	return nil
}

// modulePath returns the module path of a go.mod file.
func modulePath(file string) (string, error) {
	b, err := os.ReadFile(file)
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
