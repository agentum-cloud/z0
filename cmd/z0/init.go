// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/generate"
)

const mainTemplate = `package main

import (
	"log"
	"os"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"

	SCHEMA_IMPORT
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	owner := os.Getenv("Z0_OWNER")
	if owner != "" && !plainID(owner) { // empty: no owner is seeded (a command such as ddl needs none)
		log.Fatal("Z0_OWNER must be an actor id: 1 to 128 characters, letters, digits and . _ : @ | + - only")
	}
	// The first start puts the first decision tables in force for these owners; after that they are changed through the API (docs/policy.md).
	schemas, opts, err := policy.Decisions(schema.All, policy.WithOwners(append([]string{owner}, admins...)...))
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(schemas, opts...)
}

// admins are the other owners named by z0 init (-owner more than once): they own the decision tables besides Z0_OWNER.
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

// Invoice is one invoice: a day, an amount and a free note. Who may reach it is a row of a decision table, not code.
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

// quoteList writes ids as the body of a Go []string literal.
func quoteList(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = strconv.Quote(id)
	}
	return strings.Join(q, ", ")
}

// policyModule is the module that holds the policy engine and the offline command that prints its SQL.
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

// noPolicyModule is the refusal of a module that does not require the policy module, with the line to run.
func noPolicyModule() refusal {
	return refusal("go.mod does not require " + policyModule + ": run `go get " + policyModule + "` first (nothing is downloaded by z0): nothing written")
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

// initApp writes main.go, z0/schema/invoice.go and z0/migrations/ into dir, then the list of the schema types. It writes no policy document:
// the app's first decision tables are put in force at its first start, for the owners (policy.WithOwners). It writes nothing when dir has no
// go.mod, already holds main.go or z0, or its go.mod does not require the policy module.
func initApp(dir string, owners []string, stdout io.Writer) error {
	if len(owners) == 0 || slices.ContainsFunc(owners, func(o string) bool { return !plainID(o) }) {
		return refusal("the owner is required: -owner ID or Z0_OWNER, an actor id of 1 to 128 characters (letters, digits and . _ : @ | + - only); -owner may be repeated to name more owners: nothing written")
	}
	if len(slices.Compact(slices.Sorted(slices.Values(owners)))) != len(owners) {
		return refusal("-owner names the same owner twice: nothing written")
	}
	owner := owners[0]
	mod, err := modulePath(filepath.Join(dir, "go.mod"))
	if err != nil {
		return err
	}
	for _, name := range []string{"main.go", "z0"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return refusal(fmt.Sprintf("%s already exists in %s: nothing written", name, dir))
		}
	}
	if !requiresPolicy(filepath.Join(dir, "go.mod")) {
		return noPolicyModule()
	}
	schemaDir := filepath.Join(dir, "z0", "schema")
	migrations := filepath.Join(dir, "z0", "migrations")
	for _, d := range []string{schemaDir, migrations} {
		if err := os.MkdirAll(d, 0o755); err != nil { // #nosec G301 -- the source tree of a project, readable like any directory git makes
			return err
		}
	}
	files := map[string]string{
		filepath.Join(dir, "main.go"):          strings.NewReplacer("SCHEMA_IMPORT", strconv.Quote(mod+"/z0/schema"), "ADMINS", quoteList(owners[1:])).Replace(mainTemplate),
		filepath.Join(schemaDir, "invoice.go"): invoiceTemplate,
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
	say(stdout, "z0 init: wrote main.go, z0/schema/invoice.go, z0/schema/"+generate.File+", z0/migrations/")
	say(stdout, "z0 init: no policy document is written: the first start puts the first decision tables in force for "+strings.Join(owners, ", ")+" (run it with Z0_OWNER="+owner+"); every other resource is closed until a table names it (docs/policy.md)")
	say(stdout, "z0 init: a trial with no sign-in is not available until a later release")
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
