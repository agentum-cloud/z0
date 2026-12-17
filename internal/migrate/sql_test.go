// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// modSQL is a plugin's one SQL file: a function and the trigger on orders (the fixture's table) that calls it; body is the function's body.
func modSQL(body string) migrate.Raw {
	return migrate.Raw{Name: "mod", Text: `-- the rules of mod
CREATE OR REPLACE FUNCTION mod_stamp() RETURNS trigger LANGUAGE plpgsql AS $$` + body + `$$;

CREATE OR REPLACE TRIGGER orders_mod BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_stamp();
`}
}

const (
	modBody  = " BEGIN RETURN NEW; END "
	modBody2 = " BEGIN IF NEW IS NULL THEN RETURN NULL; END IF; RETURN NEW; END "
)

// Plugin.SQL (ruling 3 of 18.8-P1b, a and c): Diff writes a plugin's file into the migration after the tables, under its mark (the plugin and the
// digest of the text), and once: a second Diff writes nothing and Check passes; a changed file makes Check fail and the next Diff writes the new
// text alone. The files make a database SQLDrift finds nothing in; a trigger dropped or disabled, and a function whose body was edited, are each
// a difference that names it, blocking and unwaivable.
func TestAPluginsSQLIsWrittenOnceAndItsDriftNamed(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	ctx := context.Background()
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL, SQL: []migrate.Raw{modSQL(modBody)}}
	file, err := migrate.Diff(ctx, cfg, fixture, "a_orders")
	if err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	mark := "-- Z0:sql mod " + cfg.SQL[0].Digest()
	if i, j := strings.Index(string(text), `CREATE TABLE "orders"`), strings.Index(string(text), mark); i < 0 || j < i || !strings.Contains(string(text), "CREATE OR REPLACE TRIGGER orders_mod") {
		t.Fatalf("the file does not hold the tables, then the plugin's text under its mark:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, fixture); err != nil {
		t.Errorf("Check after Diff: %v", err)
	}
	if again, err := migrate.Diff(ctx, cfg, fixture, "b_again"); err != nil || again != "" {
		t.Errorf("a second Diff wrote %q, %v", again, err)
	}
	cfg.SQL = []migrate.Raw{modSQL(modBody2)}
	if err := migrate.Check(ctx, cfg, fixture); err == nil {
		t.Error("Check passed with the plugin's file changed")
	}
	file, err = migrate.Diff(ctx, cfg, fixture, "c_mod")
	if err != nil || file == "" {
		t.Fatalf("the Diff of a changed file: %q %v", file, err)
	}
	if text, _ = os.ReadFile(filepath.Join(cfg.Dir, file)); strings.Contains(string(text), "CREATE TABLE") || !strings.Contains(string(text), "-- Z0:sql mod "+cfg.SQL[0].Digest()) {
		t.Errorf("the second file is not the new text alone:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, fixture); err != nil {
		t.Errorf("Check after the second Diff: %v", err)
	}
	db, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := db.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	drift := func() string {
		t.Helper()
		ds, err := migrate.SQLDrift(ctx, db, cfg.SQL)
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, d := range ds {
			if !d.Kind.Blocking() || !d.Kind.Unwaivable() {
				t.Errorf("%s is waivable", d.Text)
			}
			s = append(s, d.Text)
		}
		return strings.Join(s, "; ")
	}
	if d := drift(); d != "" {
		t.Fatalf("the files' database differs: %s", d)
	}
	for _, c := range []struct{ edit, undo, want string }{
		{`DROP TRIGGER orders_mod ON orders`, `CREATE TRIGGER orders_mod BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_stamp()`, "the trigger orders_mod on public.orders of the plugin mod is missing"},
		{`ALTER TABLE orders DISABLE TRIGGER orders_mod`, `ALTER TABLE orders ENABLE TRIGGER orders_mod`, "the trigger orders_mod on public.orders of the plugin mod is disabled"},
		{`CREATE OR REPLACE FUNCTION mod_stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`,
			`CREATE OR REPLACE FUNCTION mod_stamp() RETURNS trigger LANGUAGE plpgsql AS $$` + modBody2 + `$$`, "the function mod_stamp is not the one the plugin mod declares"},
	} {
		if _, err := db.ExecContext(ctx, c.edit); err != nil {
			t.Fatal(err)
		}
		if d := drift(); !strings.Contains(d, c.want) {
			t.Errorf("after %q: %q, want %q", c.edit, d, c.want)
		}
		if _, err := db.ExecContext(ctx, c.undo); err != nil {
			t.Fatal(err)
		}
	}
	if d := drift(); d != "" {
		t.Errorf("after the undo: %s", d)
	}
}

// A plugin's file is read for its functions and triggers: a function in dollar quotes, named once, and a trigger with its table and its function;
// prose in a comment is no statement. A body not in dollar quotes, a function made twice and a file that makes neither are refused.
func TestParseSQLReadsFunctionsAndTriggers(t *testing.T) {
	t.Parallel()
	objs, err := migrate.ParseSQL(modSQL(modBody).Text + "-- CREATE TRIGGER in prose is no statement\n")
	if err != nil || len(objs) != 2 || objs[0].Name != "mod_stamp" || objs[0].Body != modBody || !objs[1].Trigger || objs[1].Name != "orders_mod" ||
		objs[1].Table != "public.orders" || objs[1].Calls != "mod_stamp" {
		t.Fatalf("%+v %v", objs, err)
	}
	for text, want := range map[string]string{
		`CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1';`:                                                                          "dollar quotes",
		`CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$; CREATE FUNCTION f(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$;`: "made twice",
		`SELECT 1;`: "no function and no trigger",
	} {
		if _, err := migrate.ParseSQL(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}
