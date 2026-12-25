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
	z0.Run(schema.All)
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
// the app's first decision tables are put in force by `<app> init --owner ID`. It writes nothing when dir has no go.mod or
// already holds main.go or z0.
func initApp(dir string, stdout io.Writer) error {
	mod, err := generate.ModulePath(filepath.Join(dir, "go.mod"))
	var none generate.NoModule
	if errors.As(err, &none) {
		return refusal(none)
	} else if err != nil {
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
	say(stdout, "z0 init: no policy document is written: `go run . init --owner ID` puts the first decision tables in force; every other resource is closed until a table names it (docs/policy.md)")
	say(stdout, "z0 init: a trial with no sign-in is not available until a later release")
	return nil
}
