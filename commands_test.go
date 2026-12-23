// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The table of docs/operating.md and the doc comment of Run name every command of the table of commands.go, so a command cannot be added in one
// place only.
func TestCommandListIsTheSameEverywhere(t *testing.T) {
	t.Parallel()
	operating, err := os.ReadFile("docs/operating.md")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "cli.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var doc string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "Run" {
			doc = fn.Doc.Text()
		}
	}
	for _, c := range commands {
		name := words(c.use)
		if !strings.Contains(string(operating), "| `"+c.use+"` |") {
			t.Errorf("docs/operating.md has no table row for `%s`", c.use)
		}
		if !strings.Contains(strings.Join(strings.Fields(doc), " "), strings.Join(name, " ")) {
			t.Errorf("the doc comment of Run does not name the command %q", strings.Join(name, " "))
		}
	}
}

// run and migrateCommand dispatch only what the table lists: a command whose row is gone is unknown (exit 2 and the usage), and a
// word that no row has never was one.
//
//testhygiene:serial writes commands, package state other tests share
func TestOnlyTheTableDispatches(t *testing.T) {
	for _, w := range [][]string{{"bogus"}, {"migrate"}, {"migrate", "bogus"}, {"hash"}, {}} {
		if known(w...) {
			t.Errorf("known(%q) is true", w)
		}
	}
	all := commands
	t.Cleanup(func() { commands = all })
	for i, c := range all {
		args := words(c.use)
		commands = append(slices.Clone(all[:i]), all[i+1:]...)
		if code, out, errs := do(t, envOf(), []Interface{Order{}}, args...); code != 2 || out != "" || !strings.Contains(errs, "usage:") {
			t.Errorf("without the row of %q: %d %q %q", c.use, code, out, errs)
		}
	}
}

// A row of the table with no dispatch is refused, not served: only serve is the fall-through. That holds for a migrate row as well.
//
//testhygiene:serial writes commands, package state other tests share
func TestARowWithoutDispatchIsRefused(t *testing.T) {
	all := commands
	t.Cleanup(func() { commands = all })
	commands = append(slices.Clone(all),
		struct{ use, does string }{"foo", "a row that run does not dispatch"},
		struct{ use, does string }{"migrate foo", "a row that migrate does not dispatch"})
	for _, args := range [][]string{{"foo"}, {"migrate", "foo"}} {
		env := envOf("Z0_DEV_DATABASE_URL", "postgres://scratch")
		if code, out, errs := do(t, env, []Interface{Order{}}, args...); code != 2 || out != "" || !strings.Contains(errs, "usage:") {
			t.Errorf("%v with no dispatch: %d %q %q", args, code, out, errs)
		}
	}
}
