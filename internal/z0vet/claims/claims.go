// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package claims reports a verifier's Principal that reaches $request.token without passing the admission (18.3 M1: a verifier's token that
// claimed token_kind run was judged as an engine run's; the admission now drops the claims only the engine sets). In the root package of the
// module, three rules, each with its table of "<file>: <function>" (a method is "<file>: <type>.<method>"):
//
//   - a call of a value of the type Verifier is made only in the functions of verifierCalls, and those are called only from the functions
//     of admission (a verifier's answer is read by the admission alone);
//   - a model.Token that holds Claims (what $request.token and the decision read) is built, or has its Claims set, only in the functions of
//     tokenMakers, and a Principal's Claims are set (p.Claims = ..., p.Claims[k] = ..., a call that may add to them as maps.Copy(p.Claims,
//     extra) does: one whose first parameter is a map, but a builtin or a function of maps that reads or removes) only in the functions of
//     admission and of claimSetters (the engine's own: a strip, the principal read back from its token, a run's call);
//   - every Principal given to a function of tokenMakers is a variable that the call of a function of admission assigned, in the same
//     function, and nothing else (a field other than Claims set after it, p.Kind = ..., keeps it admitted), or a parameter of a function of
//     engineMade (the principals the engine makes: As, a run's call, a handler's Do), which no verifier answer reaches.
//
// A line of a table that matches nothing is reported at the package clause. Test files are not read. What it does not see: a function
// passed as a value (a method value of the admission or of a token maker), and what the admission does with the claims (its strip is held by
// TestVerifierRunClaimsDropped).
package claims

import (
	"go/ast"
	"go/types"
	"path"
	"strings"

	"github.com/agentum-cloud/z0/internal/layerrule"
	"golang.org/x/tools/go/analysis"
)

// tables are the functions each rule names, with the reason of each.
type tables struct{ verifierCalls, admission, tokenMakers, engineMade, claimSetters map[string]string }

var root = tables{
	verifierCalls: map[string]string{"auth.go: authConfig.call": "runs the verifier on a goroutine of its own, for admit"},
	admission: map[string]string{
		"auth.go: authConfig.admit": "the admission: the verifier's answer checked against the audience, the run's claims dropped",
		"auth.go: authConfig.stdio": "Z0_TOKEN through admit, the agent's kind narrowed",
	},
	tokenMakers: map[string]string{"auth.go: authConfig.into": "the one place a principal becomes the actor and its token"},
	engineMade:  map[string]string{"allowed.go: asPrincipal": "the principals of As, Allowed, a run's call and a handler's Do: the engine's or a handler's, never a verifier's"},
	claimSetters: map[string]string{
		"allowed.go: withoutLogin": "a module's principal without the claims only a verifier may set: it only removes",
		"auth.go: principal":       "the Principal of an actor read back from its token, which into built from an admitted one",
		"auth.go: PrincipalFrom":   "a deep copy of the claims principal read back (18.7 DL1): it copies, never adds",
		"flow_host.go: runCall":    "the engine's own run principal (principalOf) with the key and node of its call: no verifier's answer reaches it",
	},
}

// Analyzer reports a verifier's Principal that reaches $request.token without the admission; its flag module is the root module.
var Analyzer = newAnalyzer(root)

func newAnalyzer(t tables) *analysis.Analyzer {
	a := &analysis.Analyzer{
		Name: "claims",
		Doc:  "report a call of a Verifier, a model.Token with Claims or a Principal given to the token's maker outside the admission (authConfig.admit)",
	}
	module := layerrule.Root
	a.Flags.StringVar(&module, "module", layerrule.Root, "the path of the root module, whose root package holds Verifier, Principal and admit")
	a.Run = func(pass *analysis.Pass) (any, error) {
		if pass.Pkg.Path() != module {
			return nil, nil
		}
		return nil, (&checker{pass: pass, module: module, t: t, used: map[string]bool{}}).run()
	}
	return a
}

type checker struct {
	pass   *analysis.Pass
	module string
	t      tables
	used   map[string]bool
	decl   map[*types.Func]string // the key of every function of the package
}

func (c *checker) run() error {
	var files []*ast.File
	for _, f := range c.pass.Files {
		if !strings.HasSuffix(c.pass.Fset.File(f.Pos()).Name(), "_test.go") {
			files = append(files, f)
		}
	}
	verifier, _ := c.pass.Pkg.Scope().Lookup("Verifier").(*types.TypeName)
	principal, _ := c.pass.Pkg.Scope().Lookup("Principal").(*types.TypeName)
	if len(files) == 0 || verifier == nil || principal == nil {
		return nil
	}
	c.decl = map[*types.Func]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				if obj, ok := c.pass.TypesInfo.Defs[fn.Name].(*types.Func); ok {
					name := fn.Name.Name
					if r := obj.Type().(*types.Signature).Recv(); r != nil {
						name = named(r.Type()).Obj().Name() + "." + name
					}
					c.decl[obj] = path.Base(c.pass.Fset.File(f.Pos()).Name()) + ": " + name
				}
			}
		}
	}
	for _, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				c.function(fn, verifier.Type(), principal.Type())
			}
		}
	}
	for _, tb := range []map[string]string{c.t.verifierCalls, c.t.admission, c.t.tokenMakers, c.t.engineMade, c.t.claimSetters} {
		for key := range tb {
			if !c.used[key] {
				c.pass.Reportf(files[0].Package, "the line %q matches nothing: delete it from the tables of internal/z0vet/claims", key)
			}
		}
	}
	return nil
}

func (c *checker) mark(tb map[string]string, key string) bool {
	_, ok := tb[key]
	if ok {
		c.used[key] = true
	}
	return ok
}

func (c *checker) function(fn *ast.FuncDecl, verifier, principal types.Type) {
	where := c.decl[c.pass.TypesInfo.Defs[fn.Name].(*types.Func)]
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if c.writesInto(x) { // maps.Copy(p.Claims, extra) sets them as p.Claims[k] = v does (W6-GATES D-2)
				c.setClaims(x.Args[0], where, principal)
			}
			if t := c.pass.TypesInfo.TypeOf(x.Fun); t != nil && types.Identical(t, verifier) {
				if !c.mark(c.t.verifierCalls, where) {
					c.pass.Reportf(x.Pos(), "calls a Verifier in %s: a verifier's answer is read by the admission alone (authConfig.admit drops the claims only the engine sets); call admit, or name %q in verifierCalls of internal/z0vet/claims with its reason", where, where)
				}
				return true
			}
			callee := c.callee(x)
			if _, ok := c.t.verifierCalls[callee]; ok && !c.mark(c.t.admission, where) {
				c.pass.Reportf(x.Pos(), "calls %s, which runs the verifier, from %s: only the admission reads a verifier's answer; call admit", callee, where)
			}
			if c.mark(c.t.tokenMakers, callee) {
				for _, a := range x.Args {
					if t := c.pass.TypesInfo.TypeOf(a); t != nil && types.Identical(t, principal) {
						c.admitted(fn, a, where)
					}
				}
			}
		case *ast.CompositeLit:
			if c.token(c.pass.TypesInfo.TypeOf(x)) && holds(x, "Claims") && !c.mark(c.t.tokenMakers, where) {
				c.pass.Reportf(x.Pos(), "builds a model.Token with Claims in %s: $request.token is built from an admitted principal in one place (auth.go into); call it, or name %q in tokenMakers of internal/z0vet/claims with its reason", where, where)
			}
		case *ast.AssignStmt:
			for _, l := range x.Lhs {
				if ix, ok := ast.Unparen(l).(*ast.IndexExpr); ok { // p.Claims[k] = v sets them too
					l = ix.X
				}
				c.setClaims(l, where, principal)
			}
		}
		return true
	})
}

// setClaims reports l, the Claims of a Principal or a model.Token that fn (where) sets, outside the functions that may.
func (c *checker) setClaims(l ast.Expr, where string, principal types.Type) {
	s, _ := ast.Unparen(l).(*ast.SelectorExpr)
	sel := c.pass.TypesInfo.Selections[s]
	if s == nil || sel == nil || sel.Kind() != types.FieldVal || sel.Obj().Name() != "Claims" {
		return
	}
	switch n := named(sel.Recv()); {
	case n != nil && types.Identical(n, principal) && !c.mark(c.t.admission, where) && !c.mark(c.t.claimSetters, where):
		c.pass.Reportf(l.Pos(), "sets Principal.Claims in %s: a principal's claims are set by the admission (authConfig.admit) and the engine alone, or a verifier's claims pass it unchecked (18.3 M1); name %q in claimSetters of internal/z0vet/claims with its reason", where, where)
	case c.token(sel.Recv()) && !c.mark(c.t.tokenMakers, where):
		c.pass.Reportf(l.Pos(), "sets model.Token.Claims in %s: $request.token is built from an admitted principal in one place (auth.go into); call it, or name %q in tokenMakers of internal/z0vet/claims with its reason", where, where)
	}
}

// readsOrRemoves are the functions of package maps that take a map first and add nothing to it.
var readsOrRemoves = map[string]bool{"All": true, "Clone": true, "DeleteFunc": true, "Equal": true, "EqualFunc": true, "Keys": true, "Values": true}

// writesInto says call may add to the map it is given first: a function whose first parameter is a map (maps.Copy, maps.Insert, a helper of
// the app), not a builtin (delete and clear only remove, len reads) and not a function of maps that reads or removes. A parameter of type any
// (json.Marshal, fmt) is a reader.
func (c *checker) writesInto(call *ast.CallExpr) bool {
	sig, _ := c.pass.TypesInfo.TypeOf(call.Fun).(*types.Signature)
	if len(call.Args) == 0 || sig == nil || sig.Params().Len() == 0 {
		return false
	}
	if _, ok := sig.Params().At(0).Type().Underlying().(*types.Map); !ok {
		return false
	}
	var id *ast.Ident
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	}
	if id == nil { // a func value, an explicit instantiation: may write
		return true
	}
	switch o := c.pass.TypesInfo.Uses[id].(type) {
	case *types.Builtin:
		return false
	case *types.Func:
		return o.Pkg() == nil || o.Pkg().Path() != "maps" || !readsOrRemoves[o.Name()]
	}
	return true
}

// token says t is model.Token of this module (or a pointer to it).
func (c *checker) token(t types.Type) bool {
	n := named(t)
	return n != nil && n.Obj().Name() == "Token" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == c.module+"/internal/model"
}

// named is the named type of t or of what t points to, nil for any other.
func named(t types.Type) *types.Named {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, _ := types.Unalias(t).(*types.Named)
	return n
}

// admitted reports the Principal a, given to a token maker in fn, unless the admission assigned it there or fn is the engine's and a its parameter.
func (c *checker) admitted(fn *ast.FuncDecl, a ast.Expr, where string) {
	id, ok := ast.Unparen(a).(*ast.Ident)
	var v *types.Var
	if ok {
		v, _ = c.pass.TypesInfo.ObjectOf(id).(*types.Var)
	}
	if v != nil && c.param(fn, v) && c.mark(c.t.engineMade, where) {
		return
	}
	defs, good := 0, v != nil
	if v != nil {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, l := range as.Lhs {
				if lid, ok := l.(*ast.Ident); ok && c.pass.TypesInfo.ObjectOf(lid) == v {
					defs++
					call, ok := as.Rhs[0].(*ast.CallExpr)
					good = good && len(as.Rhs) == 1 && ok && c.mark(c.t.admission, c.callee(call))
				}
			}
			return true
		})
	}
	if defs == 0 || !good {
		c.pass.Reportf(a.Pos(), "gives the token's maker a Principal in %s that the admission did not assign: a verifier's claims would reach $request.token unchecked (18.3 M1); take it from admit (or stdio), or name %q in engineMade of internal/z0vet/claims when the engine makes it", where, where)
	}
}

func (c *checker) param(fn *ast.FuncDecl, v *types.Var) bool {
	for _, f := range fn.Type.Params.List {
		for _, n := range f.Names {
			if c.pass.TypesInfo.Defs[n] == v {
				return true
			}
		}
	}
	return false
}

// callee is the key of the function of this package that call calls, "" for any other.
func (c *checker) callee(call *ast.CallExpr) string {
	var id *ast.Ident
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return ""
	}
	fn, _ := c.pass.TypesInfo.Uses[id].(*types.Func)
	if fn == nil {
		return ""
	}
	return c.decl[fn.Origin()]
}

func holds(lit *ast.CompositeLit, field string) bool {
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok && k.Name == field {
				return true
			}
		}
	}
	return false
}
