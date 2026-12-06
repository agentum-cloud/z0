// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/generate"
)

const mainTemplate = `package main

import (
	"github.com/agentum-cloud/z0"

	SCHEMA_IMPORT
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	// "go run . init --owner ID" puts the first decision tables in force once; after that they are changed through the API (docs/policy.md).
	z0.Run(schema.All, z0.WithDecisionTables(nil))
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

// refusal is an error of the request, not of the machine: exit 2.
type refusal string

func (r refusal) Error() string { return string(r) }

// initApp writes main.go, z0/schema/invoice.go and z0/migrations/ into dir, then the list of the schema types. It writes no policy document:
// the app's first decision tables are put in force by `<app> init --owner ID` (z0.WithDecisionTables). It writes nothing when dir has no go.mod or
// already holds main.go or z0.
func initApp(dir string, stdout io.Writer) error {
	mod, err := modulePath(filepath.Join(dir, "go.mod"))
	if err != nil {
		return err
	}
	for _, name := range []string{"main.go", "z0"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return refusal(fmt.Sprintf("%s already exists in %s: nothing written", name, dir))
		}
	}
	schemaDir := filepath.Join(dir, "z0", "schema")
	migrations := filepath.Join(dir, "z0", "migrations")
	for _, d := range []string{schemaDir, migrations} {
		if err := os.MkdirAll(d, 0o755); err != nil { // #nosec G301 -- the source tree of a project, readable like any directory git makes
			return err
		}
	}
	files := map[string]string{
		filepath.Join(dir, "main.go"):          strings.Replace(mainTemplate, "SCHEMA_IMPORT", strconv.Quote(mod+"/z0/schema"), 1),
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
	say(stdout, "z0 init: no policy document is written: once the tables exist, `go run . init --owner ID` puts the first decision tables in force; every other resource is closed until a table names it (docs/policy.md)")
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
