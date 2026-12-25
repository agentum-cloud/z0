// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"testing"
)

var (
	// lawLine is the one form that cites a theorem of z0-laws: its module and its name, nothing else on the line.
	lawLine = regexp.MustCompile(`^// Law: [A-Z][A-Za-z0-9]*\.[A-Za-z_][A-Za-z0-9_']*$`)
	// lawOldForms are the citations a `// Law:` line replaces: a prefix, a file, a round-table code, a prose pointer.
	lawOldForms = regexp.MustCompile("Z0laws|\\.lean\\b|\\bLean [A-Z`]|the law L[0-9]|in the Lean law")
)

// TestLawLines: a comment of core (the root and internal/, not contrib or examples) cites z0-laws in one form only, a line
// `// Law: Module.theorem`, at most one in a comment group. The name is not checked here (z0-laws is outside the gate): a review reads it
// against the Lean module.
func TestLawLines(t *testing.T) {
	t.Parallel()
	for _, g := range files(t) {
		if g.test {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, g.path, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		for _, grp := range f.Comments {
			laws := 0
			for _, c := range grp.List {
				pos := fset.Position(c.Pos())
				if strings.HasPrefix(c.Text, "// Law") {
					laws++
					if !lawLine.MatchString(c.Text) {
						t.Errorf("%s:%d: %q is not `// Law: Module.theorem`", g.path, pos.Line, c.Text)
					}
				} else if lawOldForms.MatchString(c.Text) {
					t.Errorf("%s:%d: an old form of a law citation, write a `// Law: Module.theorem` line: %q", g.path, pos.Line, c.Text)
				}
			}
			if laws > 1 {
				t.Errorf("%s:%d: %d `// Law:` lines in one comment, want at most one", g.path, fset.Position(grp.Pos()).Line, laws)
			}
		}
	}
}
