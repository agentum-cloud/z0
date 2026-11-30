// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestTheGoAPIGolden: testdata/api.txt holds the exported declarations of package z0 and, for each type that z0 aliases to
// internal/model (type Request = model.Request: go doc and apidiff see no member of it), the declaration and the exported methods of
// that type; no comment and no body, so it changes only when a name or a signature does. The Go API is not promised before v1.0.0
// (docs/stability.md); the file makes a change show in review, and apidiff is run against the first tag. Z0_UPDATE=1 rewrites it.
func TestTheGoAPIGolden(t *testing.T) {
	aliased := map[string]bool{}
	for _, g := range files(t) {
		ast.Inspect(g.f, func(n ast.Node) bool {
			if ts, ok := n.(*ast.TypeSpec); ok && !g.test && filepath.Dir(g.path) == "../.." && ts.Assign.IsValid() && ts.Name.IsExported() && strings.HasPrefix(types.ExprString(ts.Type), "model.") {
				aliased[strings.TrimPrefix(types.ExprString(ts.Type), "model.")] = true // by the type it names: z0.Filter is model.Cond
			}
			return true
		})
	}
	if len(aliased) < 7 {
		t.Fatalf("found %d aliased types, the walk misses files", len(aliased))
	}
	var decls []string // each with the name that orders it
	for _, g := range files(t) {
		root := filepath.Dir(g.path) == "../.."
		if g.test || !root && filepath.Dir(g.path) != "../../internal/model" {
			continue
		}
		fset := token.NewFileSet() // a copy: the other tests read the unexported names of g.f
		f, err := parser.ParseFile(fset, g.path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.FileExports(f) // only the exported names, fields and methods stay
		for _, d := range f.Decls {
			var key string // the type or function, with its receiver
			switch d := d.(type) {
			case *ast.FuncDecl:
				key, d.Body, d.Doc = d.Name.Name, nil, nil
				if d.Recv != nil {
					recv := strings.TrimPrefix(types.ExprString(d.Recv.List[0].Type), "*")
					if !ast.IsExported(recv) {
						continue // a method of an unexported type is no API (cacheWriter.Flush)
					}
					key = recv + "." + key
					if !root && !aliased[recv] {
						continue
					}
				} else if !root {
					continue
				}
			case *ast.GenDecl:
				d.Doc = nil
				d.Specs = slices.DeleteFunc(d.Specs, func(s ast.Spec) bool {
					switch s := s.(type) {
					case *ast.TypeSpec:
						s.Doc, s.Comment, key = nil, nil, s.Name.Name
						return !root && !aliased[s.Name.Name]
					case *ast.ValueSpec:
						s.Doc, s.Comment, key = nil, nil, s.Names[0].Name
						return !root
					}
					return true
				})
				if len(d.Specs) == 0 {
					continue
				}
			default:
				continue
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if f, ok := n.(*ast.Field); ok {
					f.Doc, f.Comment = nil, nil
				}
				return true
			})
			var b strings.Builder
			if err := (&printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}).Fprint(&b, fset, d); err != nil {
				t.Fatal(err)
			}
			decls = append(decls, key+"\x00"+b.String())
		}
	}
	slices.Sort(decls)
	got := "// The exported declarations of package z0, and the members of the types it aliases from internal/model. No comment, no body.\n"
	for _, d := range decls {
		got += "\n" + strings.SplitN(d, "\x00", 2)[1] + "\n"
	}
	if os.Getenv("Z0_UPDATE") != "" {
		if err := os.WriteFile("testdata/api.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want := read(t, "internal/repo/testdata/api.txt"); got != want {
		t.Fatal("the Go API differs from internal/repo/testdata/api.txt: review the change, then rerun with Z0_UPDATE=1")
	}
}

// TestTheGoAPIGoldenSkipsUnexportedReceivers: the golden lists no method of an unexported type (it is not API, and a rename of
// the type must not move the golden).
func TestTheGoAPIGoldenSkipsUnexportedReceivers(t *testing.T) {
	for _, l := range strings.Split(read(t, "internal/repo/testdata/api.txt"), "\n") {
		if rest, ok := strings.CutPrefix(l, "func ("); ok {
			recv, _, _ := strings.Cut(rest, ")") // "c *cacheWriter", "pos" or "App"
			f := strings.Fields(recv)
			recv = strings.TrimPrefix(f[len(f)-1], "*")
			if !ast.IsExported(recv) {
						continue // a method of an unexported type is no API (cacheWriter.Flush)
					}
					key = recv + "." + key
					if !root && !aliased[recv] {
						continue
					}
				} else if !root {
					continue
				}
			case *ast.GenDecl:
				d.Doc = nil
				d.Specs = slices.DeleteFunc(d.Specs, func(s ast.Spec) bool {
					switch s := s.(type) {
					case *ast.TypeSpec:
						s.Doc, s.Comment, key = nil, nil, s.Name.Name
						return !root && !aliased[s.Name.Name]
					case *ast.ValueSpec:
						s.Doc, s.Comment, key = nil, nil, s.Names[0].Name
						return !root
					}
					return true
				})
				if len(d.Specs) == 0 {
					continue
				}
			default:
				continue
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if f, ok := n.(*ast.Field); ok {
					f.Doc, f.Comment = nil, nil
				}
				return true
			})
			var b strings.Builder
			if err := (&printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}).Fprint(&b, fset, d); err != nil {
				t.Fatal(err)
			}
			decls = append(decls, key+"\x00"+b.String())
		}
	}
	slices.Sort(decls)
	got := "// The exported declarations of package z0, and the members of the types it aliases from internal/model. No comment, no body.\n"
	for _, d := range decls {
		got += "\n" + strings.SplitN(d, "\x00", 2)[1] + "\n"
	}
	if os.Getenv("Z0_UPDATE") != "" {
		if err := os.WriteFile("testdata/api.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want := read(t, "internal/repo/testdata/api.txt"); got != want {
		t.Fatal("the Go API differs from internal/repo/testdata/api.txt: review the change, then rerun with Z0_UPDATE=1")
	}
}

// TestTheGoAPIGoldenSkipsUnexportedReceivers: the golden lists no method of an unexported type (it is not API, and a rename of
// the type must not move the golden).
func TestTheGoAPIGoldenSkipsUnexportedReceivers(t *testing.T) {
	for _, l := range strings.Split(read(t, "internal/repo/testdata/api.txt"), "\n") {
		if rest, ok := strings.CutPrefix(l, "func ("); ok {
			recv := strings.TrimPrefix(strings.Fields(rest)[len(strings.Fields(rest))-1], "*")
			recv = strings.TrimSuffix(strings.TrimPrefix(recv, "*"), ")")
			if !ast.IsExported(recv) {
				t.Errorf("the golden lists a method of the unexported type %s: %s", recv, l)
			}
		}
	}
}
