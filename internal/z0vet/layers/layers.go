// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package layers is the layer rule of the module as a vet analyzer: a package imports only a package of a lower layer, only the root
// imports a store or the migrations, and every package of the module is in the table. The table and the check are
// internal/layerrule, the same that the test of the tree (internal/repo TestLayers) reads; this analyzer adds the position of the import.
// It also keeps a module of contrib/ to the public face of the root module: the root package, storagetest and its own packages;
// its tests may also import another module of contrib/, as an app that lists both does, and its code one that contribMayUse names.
package layers

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/layerrule"
	"golang.org/x/tools/go/analysis"
)

// Analyzer reports an import that breaks the layer rule, at the import.
var Analyzer = &analysis.Analyzer{
	Name: "layers",
	Doc:  "report an import that goes up or sideways in the layer table of the module (internal/layerrule), or a package missing from it",
	Run:  run,
}

// module is the module the rule is about; a pass over any other module reports nothing. A flag so that the tests can name their own.
var module = layerrule.Root

func init() {
	Analyzer.Flags.StringVar(&module, "module", layerrule.Root, "the path of the module whose layer table is checked")
}

// contribMayUse are the modules of contrib/ whose code another one may import, by name. Every other pair stays apart, so that an application takes one
// without the rest.
var contribMayUse = map[string]string{
	"identity": "mail", // MailText gives the words of the messages it writes for contrib/mail, in the types of mail.SMTP
}

// contribImports reports, in a package of a module of contrib/ (and in its tests), an import of a package of the root module other than the
// root package, storagetest, internal/platform, pgtest and internal/platform/platformtest from a test file, and the module's own: a module of contrib/
// builds on the public face and on the one door by which it gives the first rules of its own resources (Go's internal rule goes by the path, so such a
// module may import the rest of internal/ and build; only this notices).
func contribImports(pass *analysis.Pass, path string) {
	own := module + "/" + strings.Join(strings.SplitN(strings.TrimPrefix(path, module+"/"), "/", 3)[:2], "/") // module/contrib/<name>
	if pass.Module != nil && pass.Module.Path != "" {
		own = pass.Module.Path
	}
	for _, f := range pass.Files {
		test := strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go")
		for _, spec := range f.Imports {
			p := importPath(spec)
			sibling := test && strings.HasPrefix(p, module+"/contrib/") // a test assembles an app with another module (Go refuses its internal/)
			if used, ok := contribMayUse[strings.TrimPrefix(own, module+"/contrib/")]; ok {
				sibling = sibling || p == module+"/contrib/"+used
			}
			scratch := test && (p == module+"/pgtest" || p == module+"/internal/platform/platformtest") // a test makes its scratch database, and its rules
			if strings.HasPrefix(p, module+"/") && p != module+"/storagetest" && p != module+"/internal/platform" && p != own && !strings.HasPrefix(p, own+"/") && !sibling && !scratch {
				pass.Reportf(spec.Pos(), "%s: a module of contrib/ imports only the root package, %s/storagetest and %[2]s/internal/platform of z0, and %[2]s/pgtest and %[2]s/internal/platform/platformtest from a test", p, module)
			}
		}
	}
}

func run(pass *analysis.Pass) (any, error) {
	if p := strings.TrimSuffix(pass.Pkg.Path(), "_test"); strings.HasPrefix(p, module+"/contrib/") && !strings.HasSuffix(p, ".test") {
		contribImports(pass, p)
		return nil, nil
	}
	if pass.Module != nil && pass.Module.Path != "" && pass.Module.Path != module {
		return nil, nil
	}
	path, inTest := pass.Pkg.Path(), strings.HasSuffix(pass.Pkg.Name(), "_test")
	if inTest {
		path = strings.TrimSuffix(path, "_test") // an external test package belongs to the directory of its package
	}
	if (path != module && !strings.HasPrefix(path, module+"/")) || strings.HasSuffix(path, ".test") { // .test: the main package the go command generates for a package's tests
		return nil, nil
	}
	var imps []layerrule.Import
	var at []token.Pos
	for _, f := range pass.Files {
		test := strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go")
		for _, spec := range f.Imports {
			if p := importPath(spec); p == module || strings.HasPrefix(p, module+"/") {
				imps = append(imps, layerrule.Import{To: layerrule.Rel(module, p), Test: test})
				at = append(at, spec.Pos())
			}
		}
	}
	for _, pr := range layerrule.Check(layerrule.Rel(module, path), imps) {
		switch {
		case pr.Import >= 0:
			pass.Report(analysis.Diagnostic{Pos: at[pr.Import], Message: pr.Msg})
		case !inTest: // the package itself is not in the table: said once, by the pass over its own files
			pass.Report(analysis.Diagnostic{Pos: pass.Files[0].Package, Message: pr.Msg})
		}
	}
	return nil, nil
}

func importPath(spec *ast.ImportSpec) string {
	p, _ := strconv.Unquote(spec.Path.Value)
	return p
}
