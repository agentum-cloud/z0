// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package shape is three rules about where code may reach for something, each of which a test that read the source of the tree used to keep:
//
//   - scope: internal/rest, internal/mcp and internal/explorer, and the packages below them, reach records through the engine, where the
//     scope of the policy is applied; a use of Get or List of model.Tx there (through the type, an interface or a struct that holds it, a
//     method value or a method expression) would skip it. Reflection and a helper of a package that is not guarded are not seen.
//   - clock: no package reads time.Now (a call, a value, a package variable, an alias or a dot import) but at the places of clockAllowed.
//     A request takes its instant once, from model.AtFrom; a loop or a deadline takes the clock of the app. A package whose non-test files
//     import "testing" (a shared suite, a harness) is not read.
//   - retry: the SQLSTATE of a serialization failure or a deadlock ("40001", "40P01", as a literal or a named constant) is written in
//     internal/postgres only, which runs a write again; a module and every other package run it by z0.Serializable.
//
// Test files are not read. An exception is one line of the table of its rule, "<directory>/<file>: <function>" with its reason ("(package)"
// for a package variable); one that matches nothing is reported at the package clause, so the table cannot keep a line that no code needs.
package shape

import (
	"go/ast"
	"go/constant"
	"go/types"
	"path"
	"strings"

	"github.com/agentum-cloud/z0/internal/layerrule"
	"golang.org/x/tools/go/analysis"
)

// clockAllowed lists the reads of the clock, with the reason of each.
var clockAllowed = map[string]string{
	"internal/model/system.go: WithAt":    "the one place that takes the instant of a request, once, in the handler",
	"internal/model/system.go: AtFrom":    "the fallback for code that runs outside a request, which carries no instant",
	"internal/rest/upload.go: upload":     "the deadlines of the connection of an upload: a duration of the socket, bound to no record",
	"internal/rest/upload.go: Read":       "the read deadline of the connection, moved before every read of an upload",
	"internal/postgres/store.go: Run":     "the budget and the pause of the retry loop: a duration of the runner, bound to no record",
	"internal/outbox/outbox.go: New":      "the default clock of a runner (the field Now, which a test sets); the Store never reads one",
	"internal/migrate/down.go: writeDown": "the name of an undo file, stamped with the operator's time: a command, no request",
	"internal/mcp/server.go: do":          "the latency of a call to the upstream, measured by the proxy: a duration",
	"app.go: purgeKeys":                   "a background loop of the app: it has no request, so no instant to take",
	"app.go: sweepFiles":                  "a background loop of the app: it has no request, so no instant to take",
	"cli.go: limits":                      "the write deadline of the connection: a duration of the socket, bound to no record",
	"flow_driver.go: (package)":           "flowNow, the clock of the waits of the flow driver: it has no request, and a test moves it",
	// At is never zero on a request path (the engine puts model.AtFrom into every request, the start probe passes its own instant): these two
	// are the fallback for a zero At that only tests reach. Refusing it takes 28 sites of internal/decision/apptest that build a request with no At.
	"internal/decision/compile.go: Gather": "TODO(z0vet-2): refuse a zero At (errNoInstant) once the tests of apptest set it",
	"internal/decision/eval.go: Eval":      "TODO(z0vet-2): refuse a zero At (errNoInstant) once the tests of apptest set it",
	"startprobe.go: openResources":         "the probe at start has no request: one instant for the whole probe",

	// A module of contrib/ builds on the public face, which does not give it the instant of a request (model.AtFrom is internal): the three
	// below are the wall clock in a handler. Open question for the owner: export the instant of the request, then delete them.
	"contrib/identity/keys.go: mint":        "the end of a key with no end is set from the wall clock in the handler; the public face has no instant of the request",
	"contrib/identity/keys.go: checkMint":   "expires_at is checked against the wall clock in the handler; the public face has no instant of the request",
	"contrib/identity/users.go: createUser": "email_verified_at is stamped with the wall clock in the handler; the public face has no instant of the request",
	"contrib/identity/oidc/oidc.go: New":    "the default clock of the verifier (the field now, which a test sets): a token is checked against the real time",
}

// retryAllowed lists the places other than internal/postgres that hold a SQLSTATE of a retry.
var retryAllowed = map[string]string{
	"internal/z0vet/shape/shape.go: retryCodes": "this analyzer's own list of the codes it looks for",
}

// scoped are the directories (and everything below them) whose code must not read with the transaction.
var scoped = []string{"internal/rest", "internal/mcp", "internal/explorer"}

// Analyzer reports the three rules above; its flag module is the module the layout belongs to (the scope rule and the place of
// internal/postgres are its own), the other modules of the tree are read by the clock and the retry rules.
var Analyzer = newAnalyzer(clockAllowed, retryAllowed)

func newAnalyzer(clock, retry map[string]string) *analysis.Analyzer {
	a := &analysis.Analyzer{
		Name: "shape",
		Doc:  "report a read of a record without the scope of the policy, a time.Now outside the table, and a retry SQLSTATE outside internal/postgres",
	}
	module := layerrule.Root
	a.Flags.StringVar(&module, "module", layerrule.Root, "the path of the root module, whose layout the rules are about")
	a.Run = func(pass *analysis.Pass) (any, error) {
		return nil, (&checker{pass: pass, module: module, clock: clock, retry: retry}).run()
	}
	return a
}

type checker struct {
	pass         *analysis.Pass
	module       string
	clock, retry map[string]string
	files        []*ast.File // the non-test files
	rel          string      // the directory of the package below the root module, "." for the root package
	used         map[string]bool
}

func (c *checker) run() error {
	p := c.pass.Pkg.Path()
	if (p != c.module && !strings.HasPrefix(p, c.module+"/")) || strings.HasSuffix(p, ".test") {
		return nil
	}
	for _, f := range c.pass.Files {
		if !strings.HasSuffix(c.pass.Fset.File(f.Pos()).Name(), "_test.go") {
			c.files = append(c.files, f)
		}
	}
	if len(c.files) == 0 { // only tests: nothing is built
		return nil
	}
	c.rel, c.used = layerrule.Rel(c.module, p), map[string]bool{}
	for _, s := range scoped {
		if c.rel == s || strings.HasPrefix(c.rel, s+"/") {
			c.scope()
		}
	}
	if !c.importsTesting() {
		c.sites(c.clock, "clock", c.isNow, `reads the clock (time.Now): a request takes its instant from model.AtFrom(ctx), a loop or a deadline the clock of the app; if it must read the wall clock, list "%s" in clockAllowed of internal/z0vet/shape with its reason`)
	}
	if c.rel != "internal/postgres" {
		c.retryCodes()
	}
	for _, t := range []struct {
		rule  string
		table map[string]string
	}{{"clock", c.clock}, {"retry", c.retry}} {
		for key := range t.table {
			if i := strings.Index(key, ": "); i > 0 && path.Dir(key[:i]) == c.rel && !c.used[t.rule+" "+key] {
				c.pass.Reportf(c.files[0].Package, "the %s exception %q matches nothing: delete it from the table of internal/z0vet/shape", t.rule, key)
			}
		}
	}
	return nil
}

func (c *checker) importsTesting() bool {
	for _, f := range c.files {
		for _, s := range f.Imports {
			if s.Path.Value == `"testing"` {
				return true
			}
		}
	}
	return false
}

// sites walks every declaration of the package and reports each node that match says is a site, unless the table lists "<file>: <function>".
func (c *checker) sites(table map[string]string, rule string, match func(ast.Node) bool, format string) {
	for _, f := range c.files {
		file := path.Base(c.pass.Fset.File(f.Pos()).Name())
		if c.rel != "." {
			file = c.rel + "/" + file
		}
		for _, d := range f.Decls {
			where := "(package)"
			if fn, ok := d.(*ast.FuncDecl); ok {
				where = fn.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if n == nil || !match(n) {
					return true
				}
				key := file + ": " + where
				if _, ok := table[key]; ok {
					c.used[rule+" "+key] = true
				} else {
					c.pass.Reportf(n.Pos(), format, key)
				}
				return false
			})
		}
	}
}

// isNow says n names time.Now: a call, a value, an alias or a dot import all resolve to the function.
func (c *checker) isNow(n ast.Node) bool {
	id, ok := n.(*ast.Ident)
	if !ok {
		return false
	}
	fn, ok := c.pass.TypesInfo.Uses[id].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == "time" && fn.Name() == "Now" && fn.Type().(*types.Signature).Recv() == nil
}

// retryCodes reports a constant string that is a SQLSTATE of a retry: the literal, or any use of a constant that holds it.
func (c *checker) retryCodes() {
	c.sites(c.retry, "retry", func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return false
		}
		tv := c.pass.TypesInfo.Types[e]
		if tv.Value == nil || tv.Value.Kind() != constant.String {
			return false
		}
		s := constant.StringVal(tv.Value)
		return s == "40001" || s == "40P01"
	}, `holds the SQLSTATE of a retry: only internal/postgres runs a write again; run it by z0.Serializable (or list "%s" in retryAllowed of internal/z0vet/shape with its reason)`)
}

// scope reports a selection of Get or List that is model.Tx's own: the same name and signature.
func (c *checker) scope() {
	tx := c.txType()
	if tx == nil {
		return
	}
	for _, f := range c.files {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			s := c.pass.TypesInfo.Selections[sel]
			if s == nil {
				return true
			}
			fn, _ := s.Obj().(*types.Func)
			if fn == nil || (fn.Name() != "Get" && fn.Name() != "List") {
				return true
			}
			own, _, _ := types.LookupFieldOrMethod(tx, false, nil, fn.Name())
			if own != nil && types.Identical(fn.Type(), own.Type()) {
				c.pass.Reportf(sel.Sel.Pos(), "%s reads a record without the scope of the policy (go through internal/engine)", fn.Name())
			}
			return true
		})
	}
}

// txType finds model.Tx among the imports of the package, however far; nil when the package cannot reach it (it cannot hold a Tx then).
func (c *checker) txType() types.Type {
	want, seen := c.module+"/internal/model", map[*types.Package]bool{}
	var find func(ps []*types.Package) *types.Package
	find = func(ps []*types.Package) *types.Package {
		for _, p := range ps {
			if seen[p] {
				continue
			}
			seen[p] = true
			if p.Path() == want {
				return p
			}
			if m := find(p.Imports()); m != nil {
				return m
			}
		}
		return nil
	}
	m := find(c.pass.Pkg.Imports())
	if m == nil {
		return nil
	}
	if o := m.Scope().Lookup("Tx"); o != nil {
		return o.Type()
	}
	return nil
}
