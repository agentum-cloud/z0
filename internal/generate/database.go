// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package generate

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A type package such as pgtype opens no connection.
var databaseDriver = regexp.MustCompile(`^(database/sql|gorm\.io/driver/postgres|github\.com/(lib/pq|uptrace/bun/driver/pgdriver|go-pg/pg(/v\d+)?|jackc/(pgconn|pgx(/v\d+)?(/(pgxpool|stdlib|pgconn))?)))$`)

var databaseAddress = regexp.MustCompile("^[\"`](DATABASE_URL|Z0_(CONTROL|DEV|MIGRATOR|INSTALLER)_DATABASE_URL)[\"`]$")

// databaseUses looks in the whole application, including main and its helpers, and follows no dependency. A line
// //z0:database <reason> in a file lets what it opens through. A single package outside a module can still be generated.
func databaseUses(dir string) (uses []string, err error) {
	root, _, err := Module(dir)
	if err != nil {
		root = dir
	}
	module, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = module.Close() }()
	files := module.FS()
	err = fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil && p != "." {
			return nil // inaccessible directory
		}
		if err != nil || p == "." {
			return err
		}
		n := d.Name()
		if d.IsDir() {
			_, err := fs.Stat(files, p+"/go.mod")
			if n[0] == '.' || n[0] == '_' || n == "vendor" || n == "node_modules" || n == "testdata" || err == nil {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || n[0] == '.' || n[0] == '_' || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			return nil
		}
		set := token.NewFileSet()
		src, err := fs.ReadFile(files, p)
		if err != nil {
			return err
		}
		// Use the same platform and build constraints as Go, on the bytes already read.
		ctx := build.Default
		ctx.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }
		if ok, _ := ctx.MatchFile(path.Dir(p), n); !ok {
			return nil
		}
		f, err := parser.ParseFile(set, p, src, parser.ParseComments)
		if err != nil {
			return nil // a template, say: the compiler reads what is code
		}
		reason := ""
		for _, g := range f.Comments {
			for _, c := range g.List {
				if why, ok := strings.CutPrefix(c.Text, "//z0:database "); ok {
					reason = strings.TrimSpace(why)
				}
			}
		}
		imports := map[string]string{}
		for _, imp := range f.Imports {
			pkg, _ := strconv.Unquote(imp.Path.Value)
			if pkg == modulePath || pkg == "os" {
				imports[pkg] = path.Base(pkg)
				if imp.Name != nil {
					imports[pkg] = imp.Name.Name
				}
			}
		}
		imported := func(expr ast.Expr, pkg string) string {
			switch x := expr.(type) {
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Obj == nil && id.Name == imports[pkg] {
					return x.Sel.Name
				}
			case *ast.Ident:
				if imports[pkg] == "." && slices.Contains(f.Unresolved, x) {
					return x.Name
				}
			}
			return ""
		}
		for x := range ast.Preorder(f) {
			what := ""
			switch x := x.(type) {
			case *ast.ImportSpec:
				if path, _ := strconv.Unquote(x.Path.Value); databaseDriver.MatchString(path) {
					what = path
				}
			case *ast.CallExpr:
				name := imported(ast.Unparen(x.Fun), "os")
				if len(x.Args) == 1 && (name == "Getenv" || name == "LookupEnv") {
					if lit, ok := x.Args[0].(*ast.BasicLit); ok && databaseAddress.MatchString(lit.Value) {
						what = lit.Value
					}
				}
			case ast.Expr:
				if name := imported(x, modulePath); name == "WithPool" || name == "WithPools" {
					what = "z0." + name
				}
			}
			if what == "" {
				continue
			}
			use := fmt.Sprintf("%s:%d: %s", p, set.Position(x.Pos()).Line, what)
			if reason == "" {
				return fmt.Errorf("%s opens the database beside z0. Use Do, a Hook's Writer or a handler, If-Match for the version you read, and a file for /batch for first records. For an embedding that needs this, write //z0:database <reason> in this file", use)
			}
			uses = append(uses, p+": "+what+" — "+reason) // no line: an unrelated edit leaves the file as it is
		}
		return nil
	})
	return uses, err
}
