// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// The README table and the doc comment of Run name every command of the table of commands.go, so a command cannot be added in one
// place only.
func TestCommandListIsTheSameEverywhere(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "run.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var doc string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "Run" {
			doc = fn.Doc.Text()
		}
	}
	for _, c := range commands {
		var name []string // the words of use that are not an argument (NAME)
		for _, w := range strings.Fields(strings.Trim(c.use, "[]")) {
			if w != strings.ToUpper(w) {
				name = append(name, w)
			}
		}
		if !strings.Contains(string(readme), "| `"+c.use+"` |") {
			t.Errorf("README.md has no table row for `%s`", c.use)
		}
		if !strings.Contains(strings.Join(strings.Fields(doc), " "), strings.Join(name, " ")) {
			t.Errorf("the doc comment of Run does not name the command %q", strings.Join(name, " "))
		}
	}
}
