// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The module writes through core only: it holds no SQL, never opens a database, and never makes a writer of its own (the Writer of a Hook,
// z0.Do and a module's authority are the ways core lets code write records outside a request).
func TestTheModuleHasNoSQLAndNoWriterOfItsOwn(t *testing.T) {
	sql := regexp.MustCompile(`(?i)\b(select\b.*\bfrom|insert\s+into|update\s+\w+\s+set|delete\s+from|create\s+(table|index)|alter\s+table)\b`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	more, _ := filepath.Glob("*/*.go")
	files = append(files, more...)
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(p, "github.com/jackc/") || p == "database/sql" || strings.HasPrefix(p, "database/sql/") {
				t.Errorf("%s imports %s: the module has no database of its own", name, p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					if s, _ := strconv.Unquote(x.Value); sql.MatchString(s) {
						t.Errorf("%s: a string that is SQL: %q", name, s)
					}
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "z0" {
					switch x.Sel.Name {
					case "Writer", "WriterFrom", "Do", "AsModule", "WithModule", "Wrote", "PadWrote", "Serializable":
						t.Errorf("%s: z0.%s: the module writes through the API only", name, x.Sel.Name)
					}
				}
			}
			return true
		})
	}
	if checked < 5 {
		t.Fatalf("looked at %d source files: the glob finds none", checked)
	}
}
