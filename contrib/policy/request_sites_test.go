// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// requestSites scans every Go file of the module tree (read only, no test file, and not contrib/policy itself, examples/ or testdata/) for the
// places that build or rewrite a z0.Request, decided by TYPE with go/types and not by the words a function spells. It flags a composite literal
// of Request (the elided ones of a []Request or a map of Request too); an assignment whose left side is a Request or a member of one (`r.Move =`,
// `r.Old[k] =`, `*r = *o`, `req := request(...)`, through an alias, a method of a struct holding a *Request); delete, clear, copy and maps.Copy on
// a member; the address of a member (`&r.Move`); and the binding of a map or a slice member to a variable (`m := r.New`, `var w = r.Writers`).
// And, by name as before, a function that spells Request and sets the Actor, Via, Kind or Anonymous of anything. Each is "dir/file.go:function"
// (Recv.Name for a method, "var name" for a package-level variable). Known limits, not seen: a member map or slice passed to a function that
// writes it (`f(r.New)`), a write through encoding/json or reflect, a function value stored and called later, a type that only another module
// names (the tree is type-checked from source with the standard library; a package of another module is an empty stub). It may name a place that
// only fills another Request or only reads a member.
func requestSites(t *testing.T) []string { return scanRequestSites(t, filepath.Join("..", ".."), true) }

// treeImporter type-checks the packages of the tree on demand from their parsed files, the standard library from source, and gives an empty
// package for anything else (errors of the checker are ignored: what is unresolved is not a Request).
type treeImporter struct {
	fset  *token.FileSet
	files map[string][]*ast.File // import path -> files
	pkgs  map[string]*types.Package
	infos map[string]*types.Info
	std   types.Importer
}

func (im *treeImporter) Import(path string) (*types.Package, error) {
	if p := im.pkgs[path]; p != nil {
		return p, nil
	}
	if fs, ok := im.files[path]; ok {
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
		im.infos[path] = info
		conf := types.Config{Importer: im, Error: func(error) {}}
		p, _ := conf.Check(path, im.fset, fs, info)
		im.pkgs[path] = p
		return p, nil
	}
	if p, err := im.std.Import(path); err == nil {
		return p, nil
	}
	p := types.NewPackage(path, filepath.Base(path))
	p.MarkComplete()
	im.pkgs[path] = p
	return p, nil
}

// scanRequestSites is the scan of the tree at root (skipPolicy leaves out contrib/policy itself).
func scanRequestSites(t *testing.T, root string, skipPolicy bool) []string {
	t.Helper()
	skip := map[string]bool{".git": true, "examples": true, "testdata": true, "node_modules": true}
	module := "example.test/z0"
	if b, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil {
		if m, ok := strings.CutPrefix(strings.SplitN(string(b), "\n", 2)[0], "module "); ok {
			module = strings.TrimSpace(m)
		}
	}
	fset := token.NewFileSet()
	im := &treeImporter{fset: fset, files: map[string][]*ast.File{}, pkgs: map[string]*types.Package{}, infos: map[string]*types.Info{},
		std: importer.ForCompiler(fset, "source", nil)}
	rels := map[*ast.File]string{}
	var paths []string // the import paths, in the order walked
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && (skip[d.Name()] || skipPolicy && rel == "contrib/policy"):
			return filepath.SkipDir
		case !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go"):
			file, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			path := module
			if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." {
				path += "/" + dir
			}
			if _, ok := im.files[path]; !ok {
				paths = append(paths, path)
			}
			im.files[path] = append(im.files[path], file)
			rels[file] = rel
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := im.Import(path); err != nil {
			t.Fatal(err)
		}
	}
	// a Request is a named type of the tree called Request, through any alias and pointer
	isRequest := func(ty types.Type) bool {
		for ty != nil {
			ty = types.Unalias(ty)
			if p, ok := ty.(*types.Pointer); ok {
				ty = p.Elem()
				continue
			}
			break
		}
		n, ok := ty.(*types.Named)
		return ok && n.Obj().Name() == "Request" && n.Obj().Pkg() != nil && im.files[n.Obj().Pkg().Path()] != nil
	}
	set := map[string]bool{}
	for _, path := range paths {
		info := im.infos[path]
		typeOf := func(e ast.Expr) types.Type {
			if tv, ok := info.Types[e]; ok {
				return tv.Type
			}
			if id, ok := e.(*ast.Ident); ok {
				if o := info.Defs[id]; o != nil {
					return o.Type()
				}
				if o := info.Uses[id]; o != nil {
					return o.Type()
				}
			}
			return nil
		}
		// inRequest says e is a Request, or a member of one at any depth: r.Move, r.Old[k], r.Outer.New[k]
		var inRequest func(e ast.Expr) bool
		inRequest = func(e ast.Expr) bool {
			if isRequest(typeOf(e)) {
				return true
			}
			switch x := e.(type) {
			case *ast.SelectorExpr:
				return inRequest(x.X)
			case *ast.IndexExpr:
				return inRequest(x.X)
			case *ast.ParenExpr:
				return inRequest(x.X)
			}
			return false
		}
		// aliasOfMember says e is a map or a slice that is a member of a Request (r.New, r.Old, r.Writers): bound to a variable, it is written
		// through the variable, which no assignment to the Request shows
		aliasOfMember := func(e ast.Expr) bool {
			s, ok := e.(*ast.SelectorExpr)
			if !ok || !inRequest(s.X) {
				return false
			}
			ty := typeOf(s)
			if ty == nil {
				return false
			}
			switch ty.Underlying().(type) {
			case *types.Map, *types.Slice:
				return true
			}
			return false
		}
		for _, f := range im.files[path] {
			visit := func(node ast.Node, names []string) {
				found, mentions, sets := false, false, false
				ast.Inspect(node, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.Ident:
						mentions = mentions || x.Name == "Request"
					case *ast.SelectorExpr:
						mentions = mentions || x.Sel.Name == "Request"
					case *ast.CompositeLit:
						found = found || isRequest(typeOf(x))
					case *ast.AssignStmt:
						for _, r := range x.Rhs {
							found = found || aliasOfMember(r)
						}
						for _, l := range x.Lhs {
							found = found || inRequest(l)
							if s, ok := l.(*ast.SelectorExpr); ok && slices.Contains([]string{"Actor", "Via", "Kind", "Anonymous"}, s.Sel.Name) {
								sets = true
							}
						}
					case *ast.UnaryExpr: // the address of a member: a write through the pointer is not seen as an assignment
						found = found || x.Op == token.AND && inRequest(x.X) && !isRequest(typeOf(x.X))
					case *ast.IncDecStmt:
						found = found || inRequest(x.X)
					case *ast.ValueSpec:
						for _, r := range x.Values {
							found = found || aliasOfMember(r)
						}
					case *ast.CallExpr:
						name := ""
						switch fn := x.Fun.(type) {
						case *ast.Ident:
							name = fn.Name
						case *ast.SelectorExpr:
							name = fn.Sel.Name
						}
						if len(x.Args) > 0 && slices.Contains([]string{"delete", "clear", "copy", "Copy", "DeleteFunc"}, name) {
							found = found || inRequest(x.Args[0])
						}
					}
					return true
				})
				if found || mentions && sets { // the principal of a request, set where the name Request is spelled, is a site as before
					for _, name := range names {
						set[rels[f]+":"+name] = true
					}
				}
			}
			for _, d := range f.Decls {
				switch x := d.(type) {
				case *ast.FuncDecl:
					name := x.Name.Name
					if x.Recv != nil && len(x.Recv.List) == 1 {
						recv := x.Recv.List[0].Type
						if s, ok := recv.(*ast.StarExpr); ok {
							recv = s.X
						}
						if id, ok := recv.(*ast.Ident); ok {
							name = id.Name + "." + name
						}
					}
					visit(x, []string{name})
				case *ast.GenDecl:
					for _, sp := range x.Specs {
						if v, ok := sp.(*ast.ValueSpec); ok {
							var names []string
							for _, n := range v.Names {
								names = append(names, "var "+n.Name)
							}
							visit(v, names)
						}
					}
				}
			}
		}
	}
	return slices.Sorted(func(yield func(string) bool) {
		for k := range set {
			if !yield(k) {
				return
			}
		}
	})
}

// A new or moved place that builds a z0.Request fails this test with the line to add to testdata/request_sites.txt, and a line there that the
// scan no longer finds fails it too: so the requests TestPossibleAdmitsEveryRequestZ0Sends plays are the ones z0 builds, and a new way to build
// one comes with a case (or a reason it sends none an authenticated principal's rule judges).
func TestEveryRequestBuilderHasACoveredCase(t *testing.T) {
	raw, err := os.ReadFile("testdata/request_sites.txt")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		site, reason, _ := strings.Cut(line, " #")
		listed[strings.TrimSpace(site)] = strings.TrimSpace(reason)
	}
	live := requestSites(t)
	for _, site := range live {
		reason, ok := listed[site]
		switch cases := requestSiteCases[site]; {
		case !ok:
			t.Errorf("%s builds a z0.Request and is not in testdata/request_sites.txt: add it with a case in requestSiteCases (a reason only if it sends none)", site)
		case len(cases) == 0 && reason == "":
			t.Errorf("%s is listed with neither a case nor a reason", site)
		case len(cases) > 0 && reason != "":
			t.Errorf("%s has cases and a reason: one of them is stale", site)
		default:
			for _, c := range cases {
				if !slices.Contains(doorCases, c) {
					t.Errorf("%s names the case %q, which TestPossibleAdmitsEveryRequestZ0Sends does not play", site, c)
				}
			}
		}
	}
	for site := range listed {
		if !slices.Contains(live, site) {
			t.Errorf("testdata/request_sites.txt lists %s, which builds no z0.Request now: remove or rename it", site)
		}
	}
	for site := range requestSiteCases {
		if !slices.Contains(live, site) {
			t.Errorf("requestSiteCases names %s, which builds no z0.Request now", site)
		}
	}
}

// The scan sees what a scan of the words alone passes: a builder that is not a plain function literal (a slice of elided literals, a package-level
// function value, a map of literals), and a function that only rewrites a request it was given, in every form, whatever it spells: a member, an
// index of a member, a delete on one, the whole value, a parameter of an alias type, a method of a struct that holds a pointer to one, and the
// request a builder returned.
func TestRequestSitesScanSeesElidedPackageLevelLiteralsAndEveryRewrite(t *testing.T) {
	dir := t.TempDir()
	src := `package z0

type Request struct {
	Actor, Move string
	Kind        int
	Old, New    map[string]any
	Outer       *Request
}

type R = Request

type holder struct{ req *Request }

func many(a string) []Request { return []Request{{Actor: a}} }

var viaVar = func(a string) Request { return Request{Actor: a} }

var byName = map[string]Request{"x": {Kind: 1}}

func unrelated() []string { return []string{"a"} }

func rewrite(r Request) Request { r.Move = ""; return r }

func rewriteOld(r *Request, old map[string]any) { r.Old = old }

func indexNew(r *Request) { r.New["owner"] = 1 }

func deep(r *Request) { r.Outer.New["owner"] = 1 }

func dropOld(r *Request, k string) { delete(r.Old, k) }

func whole(r, o *Request) { *r = *o }

func viaAlias(r *R) { r.Move = "" }

func (h *holder) clear() { h.req.Move = "" }

func build() Request { return Request{} }

func fromBuilder() { req := build(); req.Kind++ }

func readOnly(r *Request) string { return r.Move + string(rune(len(r.Old))) }

func pointer(r *Request) { p := &r.Move; *p = "" }

func mapAlias(r *Request) { m := r.New; m["owner"] = 1 }

func varAlias(r *Request) { var m = r.Old; m["owner"] = 1 }

func notARequest(x struct{ Move string }) { x.Move = "" }

func otherMap(m map[string]any) { delete(m, "a") }
`
	if err := os.WriteFile(filepath.Join(dir, "builders.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, n := range []string{"deep", "dropOld", "fromBuilder", "holder.clear", "indexNew", "many", "mapAlias", "pointer", "rewrite", "rewriteOld", "var byName", "var viaVar", "varAlias", "viaAlias", "whole", "build"} {
		want = append(want, "builders.go:"+n)
	}
	slices.Sort(want)
	if got := scanRequestSites(t, dir, false); !slices.Equal(got, want) {
		t.Fatalf("the scan found %v, want %v", got, want)
	}
}
