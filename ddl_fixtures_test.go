// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// ddlFixtures are the schema files the tests build their databases from: every .sql file under a testdata directory of the repository, of
// any module, that creates one of core's tables, so each holds them as `ddl` prints them (D177: they were edited by hand, a column at a time,
// when core's tables changed; 18.54 and W6-OV found five more a list by name had missed). The goldens are not among them: each is the whole
// output of `ddl` or of `migrate`, held byte for byte by its own test. A file of an older release on purpose (the outbox fixtures of
// internal/postgres) creates no table in `ddl`'s form; the identity example's migrations are no testdata and are held by its own drift test.
func ddlFixtures(t *testing.T) []string {
	t.Helper()
	goldens := map[string]bool{"testdata/order.sql": true, "testdata/entry.sql": true, "testdata/post_topic.sql": true, "testdata/order_app.sql": true,
		"internal/migrate/testdata/edges.sql": true}
	var files []string
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p != "." && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")):
			return filepath.SkipDir
		case d.IsDir() || filepath.Ext(p) != ".sql" || goldens[filepath.ToSlash(p)] || !slices.Contains(strings.Split(filepath.ToSlash(filepath.Dir(p)), "/"), "testdata"):
			return nil
		}
		b, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(b), `CREATE TABLE "z0_`) {
			files = append(files, p)
		}
		return err
	})
	if err != nil || len(files) < 15 { // the fifteen of 2026-12-22: six contribs' schema.sql, oidc's, ui's menu, four of apptest, three of the examples
		t.Fatalf("the schema fixtures: %v %v", files, err)
	}
	return files
}

// statements splits a DDL into its statements (a blank line ends one), the comment lines dropped.
func statements(ddl string) []string {
	var out []string
	for _, s := range strings.Split(ddl, "\n\n") {
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimRight(l, " \t"); l != "" && !strings.HasPrefix(l, "--") {
				lines = append(lines, l)
			}
		}
		if len(lines) > 0 {
			out = append(out, strings.Join(lines, "\n"))
		}
	}
	return out
}

var (
	createTable = regexp.MustCompile(`^CREATE TABLE "([a-z0-9_]+)"`)
	// subject is the table a statement is about: the one it creates or alters, or indexes
	subject = regexp.MustCompile(`^(?:CREATE TABLE|ALTER TABLE|CREATE (?:UNIQUE )?INDEX "[^"]+" ON) "([a-z0-9_]+)"`)
)

// names says the statement s is about one of tables: it creates, alters or indexes one, is a view or function that reads one, or a trigger on
// one and its function (the revision of the outbox, model.OutboxRevision).
func names(s string, tables []string) bool {
	if m := subject.FindStringSubmatch(s); m != nil {
		return slices.Contains(tables, m[1])
	}
	return slices.ContainsFunc(tables, func(tb string) bool {
		return strings.Contains(s, "FROM "+tb+";") || strings.Contains(s, "FROM "+tb+" ") || strings.Contains(s, " ON "+tb+" ") || strings.Contains(s, "FUNCTION "+tb+"_")
	})
}

// coreDDL is core's part of every DDL: the statements an app of Order and an app of Claim print alike, and the file tables a File field adds.
func coreDDL(t *testing.T) (core []string, tables []string) {
	t.Helper()
	var outs [2][]string
	for i, s := range []Interface{Order{}, Claim{}} {
		code, out, e := ddlOf([]Interface{s})
		if code != 0 {
			t.Fatalf("ddl: %d %s", code, e)
		}
		outs[i] = statements(out)
	}
	for _, s := range outs[1] {
		if slices.Contains(outs[0], s) || names(s, fileTables) {
			core = append(core, s)
			if m := createTable.FindStringSubmatch(s); m != nil {
				tables = append(tables, m[1])
			}
		}
	}
	if len(tables) < 10 {
		t.Fatalf("core's DDL has %d tables: %v", len(tables), tables)
	}
	return core, tables
}

// fileTables are the tables a File field adds to core's.
var fileTables = []string{"z0_files", "z0_file_chunks"}

// D177, RT89 #12: core's tables in each schema file of the tests are what `ddl` prints now, statement for statement: none is missing, none
// differs, none is left over. go test -run TestTheSchemaFixturesHaveCoresDDL -update rewrites core's part of each file from the DDL.
func TestTheSchemaFixturesHaveCoresDDL(t *testing.T) {
	t.Parallel()
	core, tables := coreDDL(t)
	for _, f := range ddlFixtures(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		have := statements(string(b))
		withFiles := slices.ContainsFunc(have, func(s string) bool { return strings.HasPrefix(s, `CREATE TABLE "z0_files"`) })
		var want []string
		for _, s := range core {
			if withFiles || !names(s, fileTables) {
				want = append(want, s)
			}
		}
		if *update {
			var out []string
			done := false
			for _, s := range have {
				if !names(s, tables) {
					out = append(out, s)
				} else if !done {
					out, done = append(out, want...), true
				}
			}
			if !done {
				out = append(out, want...)
			}
			var head []string // the file's own comments, kept
			for _, l := range strings.Split(string(b), "\n") {
				if l != "" && !strings.HasPrefix(l, "--") {
					break
				}
				head = append(head, l)
			}
			if err := os.WriteFile(f, []byte(strings.TrimRight(strings.Join(head, "\n"), "\n")+"\n\n"+strings.Join(out, "\n\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		for _, s := range want {
			if !slices.Contains(have, s) {
				first, _, _ := strings.Cut(s, "\n")
				t.Errorf("%s: core's statement is missing or differs: %s", f, first)
			}
		}
		for _, s := range have {
			if names(s, tables) && !slices.Contains(want, s) {
				first, _, _ := strings.Cut(s, "\n")
				t.Errorf("%s: a statement of core's tables that ddl does not print: %s", f, first)
			}
		}
	}
}
