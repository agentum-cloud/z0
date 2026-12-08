// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const corePath = "github.com/agentum-cloud/z0"

// databasePackage reports whether an import path is a way to a database.
func databasePackage(p string) bool {
	return strings.HasPrefix(p, "github.com/jackc/") || strings.HasPrefix(p, "github.com/lib/pq") ||
		p == "database/sql" || strings.HasPrefix(p, "database/sql/")
}

// queryMethods are the names a database handle answers a statement to.
var queryMethods = []string{"Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext", "Prepare", "PrepareContext", "SendBatch", "CopyFrom"}

// coreWrites are the names of z0 that write records outside a request.
var coreWrites = []string{"Writer", "WriterFrom", "Do", "AsModule", "WithModule", "Wrote", "PadWrote", "Serializable"}

// fold returns the string an expression of string literals and "+" stands for, and false when any part is not a literal.
func fold(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.ParenExpr:
		return fold(x.X)
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := fold(x.X)
		r, rok := fold(x.Y)
		return l + r, lok && rok
	}
	return "", false
}

// The module writes through core only: it holds no SQL, never opens a database, and never makes a writer of its own (the Writer of a Hook,
// z0.Do and a module's authority are the ways core lets code write records outside a request). The test reads every Go file of the module
// that is not a test, in every directory, with go/ast: the imports of a database package under any name, a call to a method a database
// handle answers a statement to (whatever its receiver: no types are loaded), a string that is SQL even when written as literals joined
// with "+", and the selectors of z0 that write, found by the import path of z0 and the name the file gives it.
// What it cannot see: SQL built at run time from parts that are not literals (a string made by fmt.Sprintf or a join of variables), a
// database reached through a package the lists above do not name, and a name a file gives to z0 by a dot import (refused here, so it cannot
// hide a selector).
func TestTheModuleHasNoSQLAndNoWriterOfItsOwn(t *testing.T) {
	sql := regexp.MustCompile(`(?i)\b(select\b.*\bfrom|insert\s+into|update\s+\w+\s+set|delete\s+from|create\s+(table|index)|alter\s+table)\b`)
	checked := 0
	err := filepath.WalkDir(".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		checked++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			return err
		}
		core := "" // the name this file gives z0
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if databasePackage(p) {
				t.Errorf("%s imports %s: the module has no database of its own", name, p)
			}
			if p == corePath {
				core = "z0"
				if imp.Name != nil {
					core = imp.Name.Name
				}
				if core == "." {
					t.Errorf("%s imports z0 with a dot: the test cannot see which names it uses", name)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit, *ast.BinaryExpr:
				if s, ok := fold(x.(ast.Expr)); ok && sql.MatchString(s) {
					t.Errorf("%s: a string that is SQL: %q", name, s)
					return false // the parts of a joined string are not reported again
				}
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && slices.Contains(queryMethods, sel.Sel.Name) {
					t.Errorf("%s: a call to %s: the module has no database handle", name, sel.Sel.Name)
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && core != "" && id.Name == core && slices.Contains(coreWrites, x.Sel.Name) {
					t.Errorf("%s: z0.%s: the module writes through the API only", name, x.Sel.Name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 5 {
		t.Fatalf("looked at %d source files: the walk finds none", checked)
	}
}
