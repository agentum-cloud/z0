// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// appOptions are the exported functions of the root package that return an Option: what an app gives to z0.Run, or WithPlugin, the one way
// for a module to give an app its resources, routes, settings and handler (18.58). WithSeed and WithMiddleware are fields of a plugin and
// stay exported for the app's own tables and wrapping.
var appOptions = map[string]bool{
	"WithPlugin": true, "WithSeed": true, "WithMiddleware": true, "WithAuth": true, "WithAnonymous": true, "WithPool": true,
	"WithBasePath": true, "WithSearchFold": true, "WithRequestIDHeader": true, "WithResourceScopes": true, "WithKeyEncryptionKey": true,
	"WithoutExplorer": true, "WithoutMCP": true, "WithIdleInTransactionTimeout": true,
}

// TestNoModuleOptionIsExported holds that the root exports no option a module could be given beside z0.WithPlugin: the twelve that a plugin
// carries (WithHandler, WithSettings ...) are unexported, so a module that is given to an app is one Plugin() and an app cannot
// wire half of one. A new exported option is added to appOptions on purpose, as the app's and not a module's.
func TestNoModuleOptionIsExported(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() || fn.Type.Results == nil {
				continue
			}
			for _, r := range fn.Type.Results.List {
				if id, ok := r.Type.(*ast.Ident); ok && id.Name == "Option" {
					seen++
					if !appOptions[fn.Name.Name] {
						t.Errorf("%s returns an Option and is exported: a module's option goes in z0.Plugin, an app's is added to appOptions", fn.Name.Name)
					}
				}
			}
		}
	}
	if seen < len(appOptions) {
		t.Errorf("found %d exported options, appOptions lists %d: the test reads nothing, or the list is stale", seen, len(appOptions))
	}
}
