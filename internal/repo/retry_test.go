// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The rule that runs a write again at SERIALIZABLE is written twice, because contrib/identity does not import internal/: in
// internal/postgres (Store.run) and in contrib/identity (Module.serializable). The loops differ in shape; the constants must not.
// retryCopy is what one copy holds of them: the source of the functions that carry the rule, and the time budget.
type retryCopy struct {
	dir    string
	funcs  []string // the functions that hold the retry rule, the SQLSTATE classes and the lost-COMMIT test
	budget string
}

var retryCopies = []retryCopy{
	{"internal/postgres", []string{"run", "lostConn"}, ""},
	{"contrib/identity", []string{"serializable", "once", "retryable", "conflict", "lostConn"}, ""},
}

// load reads the named functions of the non-test files of c.dir, joined, and fills c.budget with the value of its retryBudget.
func (c *retryCopy) load(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("../..", c.dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var src []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, b, 0)
		if err != nil {
			t.Fatal(err)
		}
		text := func(n ast.Node) string { return string(b[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset]) }
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if slices.Contains(c.funcs, d.Name.Name) {
					src = append(src, text(d))
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if v, ok := s.(*ast.ValueSpec); ok && len(v.Names) == 1 && v.Names[0].Name == "retryBudget" && len(v.Values) == 1 {
						c.budget = text(v.Values[0])
					}
				}
			}
		}
	}
	return strings.Join(src, "\n")
}

var (
	retryPause   = regexp.MustCompile(`rand\.IntN\(1<<min\(\w+, (\d+)\)\)\+1\) \* time\.(\w+)`)
	retryLiteral = regexp.MustCompile(`"[0-9A-Z]{2,5}"`) // the SQLSTATEs, their class "08" and the severity "FATAL"
)

func TestTheTwoRetryLoopsHoldTheSameConstants(t *testing.T) {
	var budgets, pauses, literals []string
	for i := range retryCopies {
		c := &retryCopies[i]
		src := c.load(t)
		if c.budget == "" {
			t.Fatalf("%s: no retryBudget", c.dir)
		}
		pause := retryPause.FindString(src)
		lits := retryLiteral.FindAllString(src, -1)
		slices.Sort(lits)
		if pause == "" || len(lits) < 7 {
			t.Fatalf("%s: the pause (%q) or the SQLSTATE literals (%q) are not where the test looks", c.dir, pause, lits)
		}
		budgets, pauses, literals = append(budgets, c.budget), append(pauses, pause), append(literals, strings.Join(lits, " "))
	}
	if budgets[0] != budgets[1] || pauses[0] != pauses[1] || literals[0] != literals[1] {
		t.Errorf("the two retry loops differ:\nbudget  %q\npause   %q\nSQLSTATE %q", budgets, pauses, literals)
	}
	// The one run again after a unique or exclusion violation: a counter below 2 in the core, a flag in the module.
	pg, id := retryCopies[0], retryCopies[1]
	if src := pg.load(t); !strings.Contains(src, "unique < 2") {
		t.Errorf("%s: the single retry after 23505 and 23P01 is not `unique < 2`", pg.dir)
	}
	if src := id.load(t); !strings.Contains(src, "conflicted || !conflict(err)") {
		t.Errorf("%s: the single retry after 23505 and 23P01 is not the one flag `conflicted`", id.dir)
	}
	if want := "2 * time.Second"; budgets[0] != want {
		t.Errorf("the retry budget is %s, the tests and docs say %s", budgets[0], want)
	}
}
