// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A string field named like an edge (x_id) is either an edge (z0.To) or says so: `.NotEdge()` with a Comment that names its class (the
// key of another system, the id of a record of a varying resource, a name made for a flow). This gate reads every non-test Go file of every module
// (core, contrib, examples), resolves each builder call with go/types and fails on a chain of a string builder of z0 whose name ends in
// _id (any case) and that has no `.NotEdge()`, so a reference is never left unchecked by accident (round table 97, story G5-C).
//
// What it resolves: a call whose result type is z0's field builder (*z0.FieldBuilder) and whose one argument is a constant string, named
// by any means: the import of z0 under any alias, a dot import, the root package's own call, a function value, a parenthesised callee,
// a wrapper that returns the builder; the name is the value of any constant expression (a literal, a const, a concatenation of consts).
// The import of z0 is a stub with the builder type and the string builders (imports are not loaded: each package is checked on its own
// files, which is fast and enough to type a call). The known ceiling: a name that is no constant (a variable, a call's result) and a
// constant of another package are not read; a wrapper that returns a builder it got from a non-string builder (z0.Int) is not typed; a
// wrapper declared in another package (its call is no call of z0's builder to a package checked on its own files) and a wrapper that
// returns a z0.Field (the builder already ended) are not seen: the review of a new field builder covers them (lead ruling, G5-C r3);
// a field named by meaning (actor, user, client) has no _id to see.

const z0Path = "github.com/agentum-cloud/z0"

// stringBuilders are the builders of z0's field DSL whose value is a string: any of them may hold a reference by id.
var stringBuilders = []string{"String", "Text", "Email", "Phone", "URL", "Domain", "IP", "CIDR", "Enum"}

// importStub answers every import with an empty, complete package named by the last element of its path: enough to bind a qualifier to
// the path it imports (Info.Uses of the qualifier is a PkgName), with no dependency loaded. The package of z0 holds the field builder
// and the string builders, so that a call of one, however it is named, has the type *z0.FieldBuilder.
type importStub map[string]*types.Package

func (s importStub) Import(path string) (*types.Package, error) {
	if s[path] == nil {
		p := types.NewPackage(path, filepath.Base(path))
		if path == z0Path {
			tn := types.NewTypeName(token.NoPos, p, "FieldBuilder", nil)
			ptr := types.NewPointer(types.NewNamed(tn, types.NewStruct(nil, nil), nil))
			p.Scope().Insert(tn)
			sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(types.NewParam(token.NoPos, p, "name", types.Typ[types.String])), types.NewTuple(types.NewParam(token.NoPos, p, "", ptr)), false)
			for _, b := range stringBuilders {
				p.Scope().Insert(types.NewFunc(token.NoPos, p, b, sig))
			}
		}
		p.MarkComplete()
		s[path] = p
	}
	return s[path], nil
}

// unmarkedIDFields is "file:line: builder(name)" for each builder chain of the package whose files are given (path to source, nil to read
// the file) that is a string builder of z0 named x_id and does not call NotEdge.
func unmarkedIDFields(srcs map[string]any) ([]string, error) {
	fset := token.NewFileSet()
	byName := map[string][]*ast.File{} // the files of each package name (a directory may hold a main beside a library)
	for _, path := range slices.Sorted(maps.Keys(srcs)) {
		f, err := parser.ParseFile(fset, path, srcs[path], 0)
		if err != nil {
			return nil, err
		}
		byName[f.Name.Name] = append(byName[f.Name.Name], f)
	}
	var out []string
	for _, files := range byName {
		dir := filepath.Dir(fset.Position(files[0].Pos()).Filename)
		path := "x/" + filepath.ToSlash(dir)
		if filepath.Clean(dir) == filepath.Clean("../..") {
			path = z0Path // the root package: its own calls of String are z0's
		}
		info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
		conf := types.Config{Importer: importStub{}, Error: func(error) {}, FakeImportC: true} // the faults of a package checked alone are no matter
		_, _ = conf.Check(path, fset, files, info)
		for _, f := range files {
			out = append(out, unmarked(fset, info, f)...)
		}
	}
	slices.Sort(out)
	return out, nil
}

// unmarked is the findings of one file: each top call of a chain is walked down to its first call, which must make a builder of z0.
func unmarked(fset *token.FileSet, info *types.Info, f *ast.File) []string {
	inner := map[*ast.CallExpr]bool{} // a call that is the receiver of another call of the chain
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
				if recv, ok := ast.Unparen(sel.X).(*ast.CallExpr); ok {
					inner[recv] = true
				}
			}
		}
		return true
	})
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		top, ok := n.(*ast.CallExpr)
		if !ok || inner[top] {
			return true
		}
		var methods []string
		c := top
		for { // walk down the chain to its first call
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				break
			}
			recv, ok := ast.Unparen(sel.X).(*ast.CallExpr)
			if !ok {
				break
			}
			methods = append(methods, sel.Sel.Name)
			c = recv
		}
		builder, name := builderCall(info, c)
		if strings.HasSuffix(strings.ToLower(name), "_id") && !slices.Contains(methods, "NotEdge") {
			p := fset.Position(c.Pos())
			out = append(out, fmt.Sprintf("%s:%d: %s(%q) is named like an edge: make it z0.To(...) or add .NotEdge() with a Comment", filepath.ToSlash(p.Filename), p.Line, builder, name))
		}
		return true
	})
	return out
}

// isBuilder says t is *z0.FieldBuilder.
func isBuilder(t types.Type) bool {
	p, ok := t.(*types.Pointer)
	if !ok {
		return false
	}
	n, ok := p.Elem().(*types.Named)
	return ok && n.Obj().Name() == "FieldBuilder" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == z0Path
}

// builderCall is the callee and the constant name of a call that makes a z0 builder (its result is *z0.FieldBuilder) from one constant
// string, "" for any other call. A method of a builder held in a variable (b.Comment("x_id")) is not one: it does not make the builder.
func builderCall(info *types.Info, c *ast.CallExpr) (builder, name string) {
	if len(c.Args) != 1 || !isBuilder(info.TypeOf(c)) {
		return "", ""
	}
	if sel, ok := ast.Unparen(c.Fun).(*ast.SelectorExpr); ok && isBuilder(info.TypeOf(sel.X)) {
		return "", ""
	}
	if tv, ok := info.Types[c.Args[0]]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		builder = types.ExprString(ast.Unparen(c.Fun))
		return builder[strings.LastIndex(builder, ".")+1:], constant.StringVal(tv.Value)
	}
	return "", ""
}

func TestAStringNamedLikeAnEdgeIsAnEdgeOrNotEdge(t *testing.T) {
	t.Parallel()
	byDir := map[string]map[string]any{}
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{"testdata", ".git", "node_modules", "dist"}, d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		if byDir[dir] == nil {
			byDir[dir] = map[string]any{}
		}
		byDir[dir][path] = nil
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range slices.Sorted(maps.Keys(byDir)) {
		found, err := unmarkedIDFields(byDir[dir])
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range found {
			t.Error(b)
		}
	}
}

// The gate resolves the chain with go/types: whatever the order of its methods, the alias of the import of z0, a dot import, a name held
// in a constant or built by a concatenation, the case of the suffix and every string builder; a chain cut over lines is one chain. Each
// row is a probe of the review of G5-C (a chain that fooled the first gate), and a call of another package is not z0's.
func TestTheNotEdgeGateFindsAChainWithoutNotEdge(t *testing.T) {
	t.Parallel()
	src := map[string]any{
		"a.go": `package x

import (
	"github.com/agentum-cloud/z0"
	zz "github.com/agentum-cloud/z0"
	other "example.com/other"
)

const idName = "g_id"
const base = "h"

func f() {
	_ = z0.String("a_id").MaxLen(36).Optional()
	_ = z0.String("b_id").NotEdge().Comment("x")
	_ = z0.String("c_id").
		MaxLen(36).
		Filter()
	_ = z0.String("name").Optional()
	_ = other.String("e_id")
	_ = z0.String("f_id").Comment("x").MaxLen(1).NotEdge().Optional()
	_ = zz.String("i_id")
	_ = z0.String(idName)
	_ = z0.String(base + "_id")
	_ = z0.Text("j_id")
	_ = z0.Email("k_id")
	_ = z0.String("User_ID")
	_ = zz.Text("l_id").NotEdge().Comment("x")
	_ = z0.Int("n_id")
	_ = z0.String(other.Name())
	fv := z0.String
	_ = fv("fv_id")
	_ = (z0.String)("paren_id")
	_ = (z0.String("q_id")).Comment("x").NotEdge()
	_ = helper("wrap_id").Optional()
	_ = helper("wrapok_id").NotEdge()
	_ = helper("plain")
}

func helper(n string) *z0.FieldBuilder { return z0.String(n) }`,
		"b.go": `package x

import . "github.com/agentum-cloud/z0"

func g() {
	_ = String("d_id")
	_ = String("m_id").NotEdge()
}`,
	}
	got, err := unmarkedIDFields(src)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`String("a_id")`, `String("c_id")`, `String("d_id")`, `String("g_id")`, `String("h_id")`, `String("i_id")`, `Text("j_id")`, `Email("k_id")`, `String("User_ID")`, `fv("fv_id")`, `String("paren_id")`, `helper("wrap_id")`}
	if len(got) != len(want) {
		t.Fatalf("found %v, want %v", got, want)
	}
	for _, w := range want {
		if !slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, " "+w+" ") }) {
			t.Errorf("the gate missed %s: found %v", w, got)
		}
	}
}
