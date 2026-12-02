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

func main() { z0.Run(schema.All) }
`

const invoiceTemplate = `// Package schema declares the resources of the application.
package schema

import "github.com/agentum-cloud/z0"

// Invoice is one invoice: a day, an amount and a free note. Owned is its rule (owned.go).
type Invoice struct {
	z0.Schema
	Owned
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

const ownedTemplate = `package schema

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Owned is a rule to embed in a resource: type Invoice struct{ z0.Schema; Owned }.
// A signed-in user reads and changes only the records they created.
type Owned struct{}

// devNoLogin allows every request that has no user: right only while you try z0 locally with no login.
// It also lets through a request your own middleware passes without z0.WithActor and anything behind a proxy on
// localhost. It refuses the system (z0.KindSystem): a handler's write-back and the mcp command without Z0_ACTOR.
// A handler that writes back must be allowed in your own rule: if req.Kind == z0.KindSystem { ... }.
// Set it to false when you add a login (docs/identity.md). Records created while it is true have no owner,
// so after that no user sees them.
const devNoLogin = true

// Policy lets a user reach the records they created.
func (Owned) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			if devNoLogin && !req.Anonymous && req.Kind != z0.KindSystem {
				return z0.Allow(), nil
			}
			return z0.Deny(), nil
		}
		return z0.Allow(z0.Eq("created_by", req.Actor)), nil
	}
}
`

// refusal is an error of the request, not of the machine: exit 2.
type refusal string

func (r refusal) Error() string { return string(r) }

// initApp writes main.go, z0/schema/invoice.go, z0/schema/owned.go and z0/migrations/ into dir, then the list of the schema types. It writes nothing
// when dir has no go.mod or already holds main.go or z0.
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
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	files := map[string]string{
		filepath.Join(dir, "main.go"):          strings.ReplaceAll(mainTemplate, "SCHEMA_IMPORT", strconv.Quote(mod+"/z0/schema")),
		filepath.Join(schemaDir, "invoice.go"): invoiceTemplate,
		filepath.Join(schemaDir, "owned.go"):   ownedTemplate,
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
	say(stdout, "z0 init: wrote main.go, z0/schema/invoice.go, z0/schema/owned.go, z0/schema/"+generate.File+", z0/migrations/")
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
