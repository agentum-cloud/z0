// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The fence of the database's own rules. A function or a trigger of the database is a rule no Hook sees and no engine write passes by, so it
// lives in one place per module: the module's one SQL file (z0.Plugin.SQL), which the start compares with the database (its functions'
// bodies, its triggers enabled), and contrib/audit's trail, made of the app's schemas. Core's own revision trigger of the outbox is the third.
// A CREATE FUNCTION or CREATE TRIGGER in any other source of the repository (a string of Go, a .sql file) fails here: tests and their
// testdata build fixtures, and a migration directory holds what `migrate diff` copied from the module's file.
var sqlHomes = []string{
	"contrib/identity/identity.sql",           // the module's one SQL file: identity.SQL()
	"examples/erp/z0/app/finance/finance.sql", // the ERP example's finance module: finance.Plugin()
	"examples/erp/z0/app/ops/ops.sql",         // the ERP example's ops module: ops.Plugin()
	"contrib/audit/sql.go",                    // the trail's trigger and function, made of the app's schemas (audit.SQL)
	"internal/model/outbox.go",                // core's own: the revision of an outbox row
}

// createRule is a statement that makes a function or a trigger.
var createRule = regexp.MustCompile(`(?i)\bcreate\s+(?:or\s+replace\s+)?(?:constraint\s+)?(?:function|trigger)\s`)

// ruleSources are the texts of a source file that can reach the database: every string literal of a Go file (its comments are prose), the
// whole of a .sql file.
func ruleSources(path string, src []byte) ([]string, error) {
	if strings.HasSuffix(path, ".sql") {
		return []string{string(src)}, nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
			if s, err := strconv.Unquote(l.Value); err == nil {
				out = append(out, s)
			}
		}
		return true
	})
	return out, nil
}

// fenced says the texts of a source make a function or a trigger.
func fenced(texts []string) bool {
	return slices.ContainsFunc(texts, createRule.MatchString)
}

func TestNoFunctionOrTriggerOutsideAModulesSQLFile(t *testing.T) {
	t.Parallel()
	root := "../.."
	var bad, homes []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "_archive" || name == "testdata" || name == "migrations" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		source := strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".sql")
		if !source {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		texts, err := ruleSources(p, src)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+"/"))
		switch {
		case slices.Contains(sqlHomes, rel):
			homes = append(homes, rel)
		case fenced(texts):
			bad = append(bad, rel+": makes a function or a trigger; a module's rule goes in its one SQL file (z0.Plugin.SQL)")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range sqlHomes {
		if !slices.Contains(homes, h) {
			bad = append(bad, "sqlHomes names "+h+", which is no file of the repository: drop the entry")
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Error("\n" + strings.Join(bad, "\n"))
	}
}

// moduleSQLMark is the mark `migrate diff` writes before identity's SQL file in a migration: the hex SHA-256 of the text (internal/migrate, sqlMark).
var moduleSQLMark = regexp.MustCompile(`(?m)^-- Z0:sql identity ([0-9a-f]{64})$`)

// The migrations of examples/identity hold identity's SQL file of today, byte for byte after its mark (the last mark of identity in them, as a
// database made of them holds it): the text of a module without the provider (cut before its part, as identity.SQL cuts it) or with it. A change
// of identity.sql that the example's migrations do not carry fails here, in bin/check --preflight, with no PostgreSQL.
func TestTheExampleMigrationsHoldTheModulesSQL(t *testing.T) {
	t.Parallel()
	whole, err := os.ReadFile("../../contrib/identity/identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../../examples/identity/z0/migrations/*.sql")
	sort.Strings(files)
	var last, holder string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range moduleSQLMark.FindAllStringSubmatch(string(b), -1) {
			last, holder = m[1], string(b)
		}
	}
	if last == "" {
		t.Fatal("no migration of examples/identity holds identity's SQL file (run `go run . migrate diff` there)")
	}
	cut, _, _ := strings.Cut(string(whole), "-- The provider's rules")
	for _, text := range []string{string(whole), cut} {
		if d := sha256.Sum256([]byte(text)); hex.EncodeToString(d[:]) == last {
			if !strings.Contains(holder, strings.TrimSuffix(strings.TrimSpace(text), ";")) {
				t.Error("the migration that carries the mark of identity's SQL file does not hold its text")
			}
			return
		}
	}
	t.Errorf("the last mark of identity's SQL file in examples/identity/z0/migrations is %s, not the digest of identity.sql of today (run `go run . migrate diff` there)", last)
}

// The fence reads the strings of Go and never its comments, and a .sql file whole: a CREATE TRIGGER in a string is caught, one in prose is not.
func TestTheFenceReadsStringsAndSQL(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		path, src string
		want      bool
	}{
		{"a.go", "package a\n\nconst q = `CREATE OR REPLACE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`\n", true},
		{"a.go", "package a\n\nvar q = \"create trigger t before insert on x for each row execute function f()\"\n", true},
		{"a.go", "package a\n\n// CREATE TRIGGER in prose is no statement\nconst q = `SELECT 1`\n", false},
		{"a.sql", "CREATE CONSTRAINT TRIGGER d AFTER INSERT ON x FOR EACH ROW EXECUTE FUNCTION f();", true},
		{"a.sql", "SELECT 1;", false},
	} {
		texts, err := ruleSources(c.path, []byte(c.src))
		if err != nil {
			t.Fatal(err)
		}
		if got := fenced(texts); got != c.want {
			t.Errorf("%s %q: fenced %v, want %v", c.path, c.src, got, c.want)
		}
	}
}
