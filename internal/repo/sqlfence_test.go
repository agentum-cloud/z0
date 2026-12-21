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

// The fence of soft deletes. A kept edge is not read again by the write that keeps it: its target is live by the invariant alone, which check B
// holds (the engine's OpDelete refuses the delete of a record a live record names). So no raw write of deleted_at may end a record an edge can
// name: in any source of the repository (a string of Go, folded with the string constants of its package; a .sql file; a migration) an UPDATE
// that sets deleted_at names a table of softDeleteTables, or is core's store itself (softDeleteHomes).
//
// What identity soft-deletes, and why each is safe: by its own SQL, token (Private: no edge names it) and sessions (session_settle, once the
// family has no live token: identity.SQL refuses at start any edge to session but its own token's); through the engine's OpDelete as its
// handler, so through check B, api_key, session (the hourly prune), login_identity, passkey, oauth_grant and oauth_client (the provider's
// prune and RevokeGrant), and its other Private tables by the cascade of a parent's delete.
var (
	softDeleteHomes = []string{
		"internal/postgres/rows.go", // core's store: the engine's own writes (OpDelete after check B; the cascade into a Private child, which no edge names)
	}
	softDeleteTables = map[string]string{
		"token":    "identity's token is Private: the start refuses an edge to it",
		"sessions": "identity's session_settle ends a session whose family has no live token; identity.SQL refuses at start an edge to session (its token's own aside)",
	}
	updateSet   = regexp.MustCompile(`(?is)\bupdate\s+(?:only\s+)?("?[\w.?]+"?)(?:\s+(?:as\s+)?\w+)?\s+set\s`)
	setsDeleted = regexp.MustCompile(`(?i)"?\bdeleted_at"?\s*=`)
	setEnd      = regexp.MustCompile(`(?i)\bwhere\b|;|\breturning\b`)
)

// softDeletes are the tables the UPDATEs of text set deleted_at on, "?" for a table the text does not name (one built at run time).
func softDeletes(text string) []string {
	var out []string
	for _, m := range updateSet.FindAllStringSubmatchIndex(text, -1) {
		set := text[m[1]:]
		if e := setEnd.FindStringIndex(set); e != nil {
			set = set[:e[0]]
		}
		if setsDeleted.MatchString(set) {
			table := strings.Trim(text[m[2]:m[3]], `"`)
			out = append(out, strings.TrimPrefix(table, "public."))
		}
	}
	return out
}

// foldedSources are the texts of the Go files of one package that can reach the database, by file: each string expression, its literals and
// the package's constants joined (`UPDATE token SET ` + endStamp), any other operand read as "?".
func foldedSources(paths []string) (map[string][]string, error) {
	files := map[string]*ast.File{}
	for _, p := range paths {
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files[p] = f
	}
	consts := map[string]ast.Expr{}
	for _, f := range files {
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.CONST {
				for _, s := range g.Specs {
					v := s.(*ast.ValueSpec)
					for i, n := range v.Names {
						if i < len(v.Values) {
							consts[n.Name] = v.Values[i]
						}
					}
				}
			}
		}
	}
	var fold func(e ast.Expr, depth int) string
	fold = func(e ast.Expr, depth int) string {
		switch x := e.(type) {
		case *ast.BasicLit:
			if s, err := strconv.Unquote(x.Value); err == nil && x.Kind == token.STRING {
				return s
			}
		case *ast.Ident:
			if c, ok := consts[x.Name]; ok && depth < 8 {
				return fold(c, depth+1)
			}
		case *ast.ParenExpr:
			return fold(x.X, depth)
		case *ast.BinaryExpr:
			if x.Op == token.ADD {
				return fold(x.X, depth) + fold(x.Y, depth)
			}
		}
		return "?"
	}
	out := map[string][]string{}
	for p, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BinaryExpr:
				if x.Op == token.ADD {
					out[p] = append(out[p], fold(x, 0))
					return false
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					out[p] = append(out[p], fold(x, 0))
				}
			}
			return true
		})
	}
	return out, nil
}

func TestNoRawSoftDeleteOfARecordAnEdgeMayName(t *testing.T) {
	t.Parallel()
	root := "../.."
	var bad []string
	check := func(rel string, texts []string) {
		for _, text := range texts {
			for _, table := range softDeletes(text) {
				if _, ok := softDeleteTables[table]; !ok && !slices.Contains(softDeleteHomes, rel) {
					bad = append(bad, rel+": sets deleted_at on "+table+": a record an edge may name is deleted through OpDelete, which check B guards")
				}
			}
		}
	}
	goFiles := map[string][]string{} // by directory: a package's constants fold into its strings
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "_archive" || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+"/"))
		switch {
		case strings.HasSuffix(name, ".sql"):
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			check(rel, []string{string(src)})
		case strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"):
			goFiles[filepath.Dir(p)] = append(goFiles[filepath.Dir(p)], p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, paths := range goFiles {
		byFile, err := foldedSources(paths)
		if err != nil {
			t.Fatal(err)
		}
		for p, texts := range byFile {
			check(filepath.ToSlash(strings.TrimPrefix(p, root+"/")), texts)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Error("\n" + strings.Join(bad, "\n"))
	}
}

// The fence of soft deletes folds a package's constants into its strings, reads a .sql file whole, and names the table each UPDATE ends.
func TestTheSoftDeleteFenceFoldsConstants(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		want []string
	}{
		{"UPDATE public.sessions SET deleted_at = now(), version = version + 1 WHERE id = $1", []string{"sessions"}},
		{`UPDATE "orders" o SET "deleted_at" = $2 WHERE id = $1`, []string{"orders"}},
		{"UPDATE ? SET version = version + 1, deleted_at = $2 WHERE x = $1", []string{"?"}},
		{"UPDATE orders SET note = $1 WHERE deleted_at = $2", nil},
		{"UPDATE orders SET deleted_at = NULL WHERE id = $1; UPDATE parts SET name = 'x'", []string{"orders"}},
		{"SELECT 1 FROM orders WHERE deleted_at IS NULL", nil},
	} {
		if got := softDeletes(c.text); !slices.Equal(got, c.want) {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")
	if err := os.WriteFile(a, []byte("package a\n\nconst stamp = `deleted_at = now()`\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("package a\n\n// UPDATE orders SET deleted_at = now() in prose\nfunc f(t string) string { return `UPDATE orders SET ` + stamp + ` WHERE id = $1` + t }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	byFile, err := foldedSources([]string{b, a})
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for _, text := range byFile[b] {
		tables = append(tables, softDeletes(text)...)
	}
	if !slices.Equal(tables, []string{"orders"}) || len(byFile[a]) != 1 || softDeletes(byFile[a][0]) != nil {
		t.Errorf("a soft delete built from a constant of another file: %v, want [orders] once (and none from the comment)", tables)
	}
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
