// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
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
	{"contrib/identity", []string{"serializable", "serializableWithin", "once", "retryable", "conflict", "lostConn"}, ""}, // serializableWithin holds the loop: the start-up write gives it a longer budget
}

// load reads the named functions of the non-test files of c.dir by name, and fills c.budget with the value of its retryBudget.
func (c *retryCopy) load(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("../..", c.dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := map[string]string{}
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
					src[d.Name.Name] = text(d)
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
	return src
}

func join(src map[string]string) string {
	var all []string
	for _, k := range slices.Sorted(maps.Keys(src)) {
		all = append(all, src[k])
	}
	return strings.Join(all, "\n")
}

var (
	retryPause = regexp.MustCompile(`rand\.IntN\(1<<min\(\w+, (\d+)\)\)\+1\) \* time\.(\w+)`)
	retryCase  = regexp.MustCompile(`case ("[0-9A-Z]{5}"(?:, "[0-9A-Z]{5}")*):`) // a clause of the switch on pe.Code
	retryCode  = regexp.MustCompile(`"[0-9A-Z]{5}"`)
)

// codes are the SQLSTATE literals of one class, sorted.
func codes(s string) string {
	c := retryCode.FindAllString(s, -1)
	slices.Sort(c)
	return strings.Join(c, " ")
}

// body is a function from its opening brace: the same text in both copies, whatever the names around it.
func body(s string) string { return s[strings.Index(s, "{"):] }

// Each class is compared on its own, so a code that moves from one class to the other fails: the serialization failure and the
// deadlock (run again, with a pause, within the budget) and the unique and exclusion violation (run again once).
func TestTheTwoRetryLoopsHoldTheSameConstants(t *testing.T) {
	pg, id := &retryCopies[0], &retryCopies[1]
	ps, is := pg.load(t), id.load(t)
	for _, c := range retryCopies {
		if c.budget == "" {
			t.Fatalf("%s: no retryBudget", c.dir)
		}
	}
	cases := retryCase.FindAllStringSubmatch(ps["run"], -1)
	if len(cases) != 2 {
		t.Fatalf("%s: run has %d case clauses on a SQLSTATE, want 2 (the serialization class and the unique class)", pg.dir, len(cases))
	}
	for _, c := range []struct{ class, pg, id string }{
		{"serialization failure and deadlock", codes(cases[0][1]), codes(is["retryable"])},
		{"unique and exclusion violation", codes(cases[1][1]), codes(is["conflict"])},
	} {
		if c.pg == "" || c.pg != c.id {
			t.Errorf("%s, %s: %q; %s: %q", c.class, pg.dir, c.pg, id.dir, c.id)
		}
	}
	if body(ps["lostConn"]) != body(is["lostConn"]) {
		t.Errorf("lostConn differs:\n%s: %s\n%s: %s", pg.dir, ps["lostConn"], id.dir, is["lostConn"])
	}
	if pp, ip := retryPause.FindString(ps["run"]), retryPause.FindString(join(is)); pp == "" || pp != ip {
		t.Errorf("the pause: %s %q, %s %q", pg.dir, pp, id.dir, ip)
	}
	if pg.budget != id.budget {
		t.Errorf("the retry budget: %s %s, %s %s", pg.dir, pg.budget, id.dir, id.budget)
	}
	// The one run again after a unique or exclusion violation: a counter below 2 in the core, a flag in the module.
	if !strings.Contains(ps["run"], "unique < 2") {
		t.Errorf("%s: the single retry after 23505 and 23P01 is not `unique < 2`", pg.dir)
	}
	if !strings.Contains(join(is), "conflicted || !conflict(err)") {
		t.Errorf("%s: the single retry after 23505 and 23P01 is not the one flag `conflicted`", id.dir)
	}
	if want := "2 * time.Second"; pg.budget != want {
		t.Errorf("the retry budget is %s, the tests and docs say %s", pg.budget, want)
	}
}
