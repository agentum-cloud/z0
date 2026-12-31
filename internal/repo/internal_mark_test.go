// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"slices"
	"strings"
	"testing"
)

// TestOnlyHandlerAPISetsTheInternalMark: Request.Handler is not empty only for a request made through the api of a handler or by a module as
// itself (there is no Request.Internal: the mark is the name), so an Actor's Handler (the mark) is set to anything but the literal "" or what the context carries already (InternalFrom) in two
// functions of the module only: AsHandler of module.go (whose handle only the app's WithHandler returns; handlerAPI defaults to it)
// and judge of internal/engine (allowed and AllowedOn), which copies the mark of z0's own question (allowedAs: MayCreate; z0.Allowed clears a caller's).
func TestOnlyHandlerAPISetsTheInternalMark(t *testing.T) {
	t.Parallel()
	// keeps says the value of a Handler is no new mark: "" clears it, InternalFrom(ctx) carries the one ctx has.
	keeps := func(v ast.Expr) bool {
		switch v := v.(type) {
		case *ast.BasicLit:
			return v.Value == `""`
		case *ast.CallExpr:
			s, ok := v.Fun.(*ast.SelectorExpr)
			return ok && s.Sel.Name == "InternalFrom"
		}
		return false
	}
	var sites []string
	for _, g := range files(t) {
		if g.test || strings.Contains(g.path, "/storetest/") { // storetest sets a Message's Handler, no mark
			continue
		}
		for _, d := range g.f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			site := g.path + ":" + fn.Name.Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit: // model.Actor{Handler: ...}
					var name string
					switch ty := n.Type.(type) {
					case *ast.SelectorExpr:
						name = ty.Sel.Name
					case *ast.Ident:
						name = ty.Name
					}
					if name != "Actor" {
						return true
					}
					for _, e := range n.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Handler" && !keeps(kv.Value) {
								sites = append(sites, site)
							}
						}
					}
				case *ast.AssignStmt: // a.Handler = ...
					for i, l := range n.Lhs {
						if s, ok := l.(*ast.SelectorExpr); ok && s.Sel.Name == "Handler" && i < len(n.Rhs) && !keeps(n.Rhs[i]) {
							sites = append(sites, site)
						}
					}
				}
				return true
			})
		}
	}
	slices.Sort(sites)
	// Attribution belongs to BEGIN and the event. Do must leave the authority alone.
	// EraseDue (twice) judges each member of a retention erase as the handler that owns its resource, a name the pass took from its own marks
	// permission (twice) tries a rule for whoever the body of an evaluate says: the engine judges that request and writes nothing
	if want := []string{"../../internal/decision/evaluate.go:permission", "../../internal/decision/evaluate.go:permission", "../../internal/engine/allowed.go:judge", "../../internal/engine/erase_set.go:EraseDue", "../../internal/engine/erase_set.go:judgeMembers", "../../module.go:AsHandler"}; !slices.Equal(sites, want) {
		t.Errorf("a mark is set in %v, want %v", sites, want)
	}
}
