// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"slices"
	"testing"
)

// TestOnlyHandlerAPISetsTheInternalMark: Request.Internal is true only for a request made through the api of a handler or by a module as
// itself, so model.WithInternal(ctx, name) (any second argument but the literal "") is called in two functions of the module, handlerAPI of
// app.go and AsHandler of module.go (whose handle only the app's WithHandler returns).
func TestOnlyHandlerAPISetsTheInternalMark(t *testing.T) {
	var sites []string
	for _, g := range files(t) {
		if g.test {
			continue
		}
		for _, d := range g.f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || len(c.Args) != 2 {
					return true
				}
				if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "WithInternal" {
					if lit, ok := c.Args[1].(*ast.BasicLit); !ok || lit.Value != `""` {
						sites = append(sites, g.path+":"+fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	if want := []string{"../../app.go:handlerAPI", "../../module.go:AsHandler"}; !slices.Equal(sites, want) {
		t.Errorf("WithInternal other than false is called in %v, want %v", sites, want)
	}
}
