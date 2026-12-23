// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// lawLine is the one form that cites a theorem of z0-laws: its module and its name, nothing else on the line.
	lawLine = regexp.MustCompile(`^// Law: [A-Z][A-Za-z0-9]*\.[A-Za-z_][A-Za-z0-9_']*$`)
	// lawOldForms are the citations a `// Law:` line replaces: a prefix, a file, a code of a list of decisions, a prose pointer.
	lawOldForms = regexp.MustCompile("Z0laws|\\.lean\\b|\\bLean [A-Z`]|the law L[0-9]|in the Lean law")
)

// TestLawLines: a comment of core (the root and internal/) and of the modules of contrib/, their tests and the examples aside, cites z0-laws
// in one form only, a line `// Law: Module.theorem`, at most one in a comment group. The name is not checked here (z0-laws is outside the
// gate): bin/laws checks it against a clone of z0-laws (docs/lean.md).
func TestLawLines(t *testing.T) {
	t.Parallel()
	var paths []string
	for _, g := range files(t) {
		if !g.test {
			paths = append(paths, g.path)
		}
	}
	core := len(paths)
	if err := filepath.WalkDir("../../contrib", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && skipDirs[d.Name()]:
			return filepath.SkipDir
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			paths = append(paths, filepath.ToSlash(path))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if core == 0 || len(paths) == core {
		t.Fatalf("%d files of core and %d of contrib: the test reads nothing", core, len(paths)-core)
	}
	for _, path := range paths {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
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
						t.Errorf("%s:%d: %q is not `// Law: Module.theorem`", path, pos.Line, c.Text)
					}
				} else if lawOldForms.MatchString(c.Text) {
					t.Errorf("%s:%d: an old form of a law citation, write a `// Law: Module.theorem` line: %q", path, pos.Line, c.Text)
				}
			}
			if laws > 1 {
				t.Errorf("%s:%d: %d `// Law:` lines in one comment, want at most one", path, fset.Position(grp.Pos()).Line, laws)
			}
		}
	}
}
