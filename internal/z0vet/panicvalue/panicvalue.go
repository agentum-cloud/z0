// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package panicvalue reports a value that recover() returns reaching anything but its type. A panic value is what the code under the
// recover held when it failed: a bearer token (a verifier), a record of the app (a hook, a handler), a query. z0 puts it nowhere: not in
// a row of PostgreSQL (z0_outbox.last_error), not in a log line, not in an error that is logged or answered. The code records the type,
// fmt.Sprintf("%T", p), and a fixed message.
//
// The value is followed through the variables it is assigned to, a type assertion (p.(error), a type switch) and parentheses, in the
// file that holds the recover. It is allowed to be compared (p != nil), panicked again (panic(p)), given to errors.Is, errors.As and
// reflect.TypeOf, assigned to _ or to a variable of the function that holds the recover (never to a named result, a package variable or a
// variable of an enclosing function: the caller reads those after the recover, and may log them), and formatted with %T by fmt.Sprintf, fmt.Errorf, fmt.Printf, fmt.Fprintf, fmt.Appendf and the printf
// functions of log. Everything else is reported: any other call (a log, a sink, a method), a composite literal, a store into a field, a
// return. _test.go files are not read: a test may print what it recovered.
//
// What it does not see: a value that a reported call passes on (the call is the report: fix that function), a value reached through a
// pointer or a variable of another file, and a panic value the code gets another way than recover(). There are no exceptions: a site that
// must show the value is a design question, not a line here.
package panicvalue

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports the value of recover() reaching anything but its type.
var Analyzer = &analysis.Analyzer{
	Name: "panicvalue",
	Doc:  "report the value of recover() reaching a log, an error, a store or a call other than as its type (%T): it may hold a token or the app's data",
	Run:  run,
}

// formatFuncs are the printf functions whose format may carry %T for the value: package path, name (a method is "Type.Name"), and the index
// of the format among the arguments.
var formatFuncs = map[[2]string]int{
	{"fmt", "Sprintf"}: 0, {"fmt", "Errorf"}: 0, {"fmt", "Printf"}: 0, {"fmt", "Fprintf"}: 1, {"fmt", "Appendf"}: 1,
	{"log", "Printf"}: 0, {"log", "Fatalf"}: 0, {"log", "Panicf"}: 0,
	{"log", "Logger.Printf"}: 0, {"log", "Logger.Fatalf"}: 0, {"log", "Logger.Panicf"}: 0,
}

// quiet are the calls that read a value and keep or print nothing of it.
var quiet = map[[2]string]bool{{"errors", "Is"}: true, {"errors", "As"}: true, {"reflect", "TypeOf"}: true}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		if strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go") {
			continue
		}
		w := &walker{pass: pass, tainted: map[types.Object]bool{}}
		ast.Inspect(f, w.visit)
	}
	return nil, nil
}

type walker struct {
	pass    *analysis.Pass
	tainted map[types.Object]bool // the variables that hold a recovered value
	stack   []ast.Node
}

func (w *walker) visit(n ast.Node) bool {
	if n == nil {
		w.stack = w.stack[:len(w.stack)-1]
		return true
	}
	parents := w.stack
	w.stack = append(w.stack, n)
	switch n := n.(type) {
	case *ast.AssignStmt: // p := recover(), q := p, err, ok := p.(error)
		for i, r := range n.Rhs {
			if i < len(n.Lhs) && w.isTainted(r) {
				w.taint(n.Lhs[i])
			}
		}
	case *ast.ValueSpec: // var p = recover()
		for i, r := range n.Values {
			if i < len(n.Names) && w.isTainted(r) {
				w.taint(n.Names[i])
			}
		}
	case *ast.TypeSwitchStmt: // switch v := p.(type): the v of each clause
		var ta *ast.TypeAssertExpr
		switch a := n.Assign.(type) {
		case *ast.AssignStmt:
			ta, _ = a.Rhs[0].(*ast.TypeAssertExpr)
		case *ast.ExprStmt:
			ta, _ = a.X.(*ast.TypeAssertExpr)
		}
		if ta != nil && w.isTainted(ta.X) {
			for _, c := range n.Body.List {
				if obj := w.pass.TypesInfo.Implicits[c]; obj != nil {
					w.tainted[obj] = true
				}
			}
		}
	}
	// the outermost expression of a parenthesised one is the one that is judged
	if len(parents) == 0 {
		return true
	}
	if _, inParen := parents[len(parents)-1].(*ast.ParenExpr); inParen {
		return true
	}
	if e, ok := n.(ast.Expr); ok && w.isTainted(e) {
		w.use(e, parents[len(parents)-1])
	}
	return true
}

func (w *walker) taint(e ast.Expr) {
	if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
		if obj := w.pass.TypesInfo.ObjectOf(id); obj != nil {
			w.tainted[obj] = true
		}
	}
}

// isTainted says e is the value of a recover(): the call, a variable that holds it, a type assertion of it, or parentheses around one.
func (w *walker) isTainted(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return w.isTainted(e.X)
	case *ast.Ident:
		return w.tainted[w.pass.TypesInfo.Uses[e]]
	case *ast.TypeAssertExpr:
		return e.Type != nil && w.isTainted(e.X)
	case *ast.CallExpr:
		id, ok := e.Fun.(*ast.Ident)
		if !ok {
			return false
		}
		b, ok := w.pass.TypesInfo.Uses[id].(*types.Builtin)
		return ok && b.Name() == "recover"
	}
	return false
}

// use judges the place of the tainted expression e, from its parent.
func (w *walker) use(e ast.Expr, parent ast.Node) {
	switch p := parent.(type) {
	case *ast.TypeAssertExpr, *ast.ValueSpec, *ast.ExprStmt, *ast.TypeSwitchStmt:
		return // judged where its result goes
	case *ast.AssignStmt:
		for j, r := range p.Rhs {
			if r != e {
				continue
			}
			if id, ok := p.Lhs[min(j, len(p.Lhs)-1)].(*ast.Ident); !ok {
				w.report(e, "is stored in an assignment to something other than a variable")
			} else if w.outlives(id) {
				w.report(e, "is stored in "+id.Name+", which outlives the function that recovered it")
			}
			return // a variable: it is tainted too (or blank)
		}
		return // on the left: a write, not a use
	case *ast.BinaryExpr:
		if p.Op == token.EQL || p.Op == token.NEQ {
			return
		}
		w.report(e, "reaches an operator")
	case *ast.CallExpr:
		if !w.callOK(e, p) {
			w.report(e, "reaches "+calleeName(w.pass, p))
		}
	case *ast.SelectorExpr:
		w.report(e, "reaches "+p.Sel.Name)
	case *ast.ReturnStmt:
		w.report(e, "is returned")
	case *ast.CompositeLit, *ast.KeyValueExpr:
		w.report(e, "is stored in a composite literal")
	default:
		w.report(e, "reaches a place that is not its type")
	}
}

// outlives says the variable id is declared outside the body of the innermost function around it: a package variable, a named result, a
// variable of the enclosing function. The caller reads it after the function that recovered has ended, and may log it.
func (w *walker) outlives(id *ast.Ident) bool {
	v, ok := w.pass.TypesInfo.ObjectOf(id).(*types.Var)
	if !ok {
		return false // blank
	}
	if v.Parent() == w.pass.Pkg.Scope() {
		return true
	}
	for i := len(w.stack) - 1; i >= 0; i-- {
		var body *ast.BlockStmt
		switch f := w.stack[i].(type) {
		case *ast.FuncLit:
			body = f.Body
		case *ast.FuncDecl:
			body = f.Body
		default:
			continue
		}
		return body == nil || v.Pos() < body.Lbrace || v.Pos() > body.Rbrace
	}
	return false
}

// callOK says the call p may take the tainted e as an argument: panic(e), errors.Is, reflect.TypeOf, or a printf whose verb for e is %T. A
// printf with another verb is reported here, with the reason, and counts as ok so that it is not reported twice.
func (w *walker) callOK(e ast.Expr, p *ast.CallExpr) bool {
	arg := -1
	for j, a := range p.Args {
		if a == e {
			arg = j
		}
	}
	if arg < 0 {
		return true // the callee itself, not a value passed on
	}
	var fn *types.Func
	switch f := ast.Unparen(p.Fun).(type) {
	case *ast.Ident:
		if b, ok := w.pass.TypesInfo.Uses[f].(*types.Builtin); ok {
			return b.Name() == "panic"
		}
		fn, _ = w.pass.TypesInfo.Uses[f].(*types.Func)
	case *ast.SelectorExpr:
		fn, _ = w.pass.TypesInfo.Uses[f.Sel].(*types.Func)
	}
	key, ok := funcKey(fn)
	if !ok {
		return false
	}
	if quiet[key] {
		return true
	}
	fi, ok := formatFuncs[key]
	if !ok || arg <= fi {
		return false // not a printf, or the format itself, or the writer of Fprintf
	}
	if verb, why := w.verbOf(p, fi, arg-fi-1); verb != 'T' {
		w.report(e, why)
	}
	return true
}

// verbOf is the verb of the format of p (the argument fi) that formats the n-th argument after it, or why it is not known.
func (w *walker) verbOf(p *ast.CallExpr, fi, n int) (verb byte, why string) {
	tv := w.pass.TypesInfo.Types[p.Args[fi]]
	if tv.Value == nil || tv.Value.Kind() != constant.String {
		return 0, "is formatted with a format that is not a constant"
	}
	f := constant.StringVal(tv.Value)
	next := 0
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		i++
		for i < len(f) && strings.IndexByte("+-# 0123456789.*[", f[i]) >= 0 {
			switch f[i] {
			case '[':
				return 0, "is formatted with an explicit index"
			case '*':
				next++
			}
			i++
		}
		if i >= len(f) {
			break
		}
		if f[i] == '%' {
			continue
		}
		if next == n {
			return f[i], "is formatted with %" + string(f[i])
		}
		next++
	}
	return 0, "is formatted by no verb of the format"
}

func (w *walker) report(e ast.Expr, what string) {
	w.pass.Reportf(e.Pos(), `the value of recover() %s: it may hold a token or the app's data; record its type, fmt.Sprintf("%%T", p), and a fixed message`, what)
}

// funcKey is the package path and name of fn ("Type.Name" for a method).
func funcKey(fn *types.Func) ([2]string, bool) {
	if fn == nil || fn.Pkg() == nil {
		return [2]string{}, false
	}
	name := fn.Name()
	if recv := fn.Type().(*types.Signature).Recv(); recv != nil {
		t := recv.Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		n, ok := t.(*types.Named)
		if !ok {
			return [2]string{}, false
		}
		name = n.Obj().Name() + "." + name
	}
	return [2]string{fn.Pkg().Path(), name}, true
}

// calleeName names the function p calls for a message: pkg.Func, or the name as written.
func calleeName(pass *analysis.Pass, p *ast.CallExpr) string {
	switch f := ast.Unparen(p.Fun).(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			if _, isPkg := pass.TypesInfo.Uses[id].(*types.PkgName); isPkg {
				return id.Name + "." + f.Sel.Name
			}
		}
		return f.Sel.Name
	}
	return "a call"
}
