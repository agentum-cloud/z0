// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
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
		// 18.8-P1b M1: a trigger that exists, is enabled in name and calls its function, but no longer fires on an ordinary insert
		{`ALTER TABLE orders ENABLE REPLICA TRIGGER orders_mod`, `ALTER TABLE orders ENABLE TRIGGER orders_mod`, "the trigger orders_mod on public.orders of the plugin mod is disabled"},
		{`ALTER TABLE orders ENABLE ALWAYS TRIGGER orders_mod`, `ALTER TABLE orders ENABLE TRIGGER orders_mod`, ""}, // fires in every session: still the rule
		{`CREATE OR REPLACE TRIGGER orders_mod AFTER DELETE ON public.orders FOR EACH STATEMENT EXECUTE FUNCTION mod_stamp()`,
			`CREATE OR REPLACE TRIGGER orders_mod BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_stamp()`, "the trigger orders_mod on public.orders is not the one the plugin mod declares"},
		{`CREATE OR REPLACE TRIGGER orders_mod BEFORE INSERT OR UPDATE ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_stamp()`,
			`CREATE OR REPLACE TRIGGER orders_mod BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_stamp()`, "the trigger orders_mod on public.orders is not the one the plugin mod declares"},
		{`CREATE OR REPLACE TRIGGER orders_mod BEFORE INSERT ON public.orders FOR EACH ROW WHEN (false) EXECUTE FUNCTION mod_stamp()`,
			`CREATE OR REPLACE TRIGGER orders_mod BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_stamp()`, "the trigger orders_mod on public.orders is not the one the plugin mod declares"},
		// 18.8-P1b L1: a function whose body is the file's but whose attributes are not
		{`ALTER FUNCTION mod_stamp() SECURITY DEFINER`, `ALTER FUNCTION mod_stamp() SECURITY INVOKER`, "the function mod_stamp is not the one the plugin mod declares: its volatility"},
		{`ALTER FUNCTION mod_stamp() SET search_path = pg_catalog`, `ALTER FUNCTION mod_stamp() RESET search_path`, "the function mod_stamp is not the one the plugin mod declares: its volatility"},
		{`ALTER FUNCTION mod_stamp() IMMUTABLE`, `ALTER FUNCTION mod_stamp() VOLATILE`, "the function mod_stamp is not the one the plugin mod declares: its volatility"},
	} {
		if _, err := db.ExecContext(ctx, c.edit); err != nil {
			t.Fatal(err)
		}
		if d := drift(); !strings.Contains(d, c.want) || c.want == "" && d != "" {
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

// 18.8-P1b L1: a function and a trigger the plugin's file no longer makes are dropped by the Diff that writes the new file, the trigger first
// and before the new text, and nothing the file still makes is: the files then make a database with neither, which SQLDrift finds equal.
func TestDiffDropsWhatAPluginsFileNoLongerMakes(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	ctx := context.Background()
	gone := modSQL(modBody)
	gone.Text += `CREATE OR REPLACE FUNCTION mod_gone() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
CREATE OR REPLACE TRIGGER orders_gone AFTER DELETE ON public.orders FOR EACH ROW EXECUTE FUNCTION mod_gone();
`
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL, SQL: []migrate.Raw{gone}}
	if _, err := migrate.Diff(ctx, cfg, fixture, "a_orders"); err != nil {
		t.Fatal(err)
	}
	cfg.SQL = []migrate.Raw{modSQL(modBody)}
	file, err := migrate.Diff(ctx, cfg, fixture, "b_cut")
	if err != nil || file == "" {
		t.Fatalf("the Diff of the cut file: %q %v", file, err)
	}
	b, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	text := string(b)
	trig, fn, mark := strings.Index(text, "DROP TRIGGER IF EXISTS orders_gone ON public.orders;"), strings.Index(text, "DROP FUNCTION IF EXISTS mod_gone;"), strings.Index(text, "-- Z0:sql mod ")
	if trig < 0 || fn < trig || mark < fn || strings.Count(text, "DROP ") != 2 {
		t.Errorf("the file does not drop the trigger, then the function, then write the new text, and drop nothing else:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, fixture); err != nil {
		t.Errorf("Check after the Diff: %v", err)
	}
	if again, err := migrate.Diff(ctx, cfg, fixture, "c_again"); err != nil || again != "" {
		t.Errorf("a second Diff wrote %q, %v", again, err)
	}
	db, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := db.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM pg_proc WHERE proname = 'mod_gone') + (SELECT count(*) FROM pg_trigger WHERE tgname = 'orders_gone')`).Scan(&left); err != nil || left != 0 {
		t.Errorf("the files leave %d of mod_gone and orders_gone (%v), want none", left, err)
	}
	if ds, err := migrate.SQLDrift(ctx, db, cfg.SQL); err != nil || len(ds) != 0 {
		t.Errorf("the files' database differs from the cut file: %v %v", ds, err)
	}
}

// Review e19-13d M2 (P4): a function that moves from plugin x's file to plugin y's in one release, y listed first, is not dropped by x's
// drops after y's text made it: the files then make a database that holds it and SQLDrift finds equal.
func TestDiffKeepsWhatAnotherPluginsFileMakes(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	ctx := context.Background()
	fn := func(name string) string {
		return "CREATE OR REPLACE FUNCTION " + name + "() RETURNS integer LANGUAGE sql AS $$ SELECT 1 $$;\n"
	}
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL,
		SQL: []migrate.Raw{{Name: "y", Text: fn("y_f")}, {Name: "x", Text: fn("x_f") + fn("shared_f")}}}
	if _, err := migrate.Diff(ctx, cfg, fixture, "a_orders"); err != nil {
		t.Fatal(err)
	}
	cfg.SQL = []migrate.Raw{{Name: "y", Text: fn("y_f") + fn("shared_f")}, {Name: "x", Text: fn("x_f")}}
	file, err := migrate.Diff(ctx, cfg, fixture, "b_moved")
	if err != nil || file == "" {
		t.Fatalf("the Diff of the move: %q %v", file, err)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg.Dir, file)); strings.Contains(string(b), "DROP ") {
		t.Errorf("the move drops a function another plugin's file makes:\n%s", b)
	}
	db, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := db.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if ds, err := migrate.SQLDrift(ctx, db, cfg.SQL); err != nil || len(ds) != 0 {
		t.Errorf("the files' database differs from the files: %v %v", ds, err)
	}
}

// modxSQL is a plugin whose function is in a schema of its own: the schema is the plugin's, so an object of it the file does not make is stale.
const modxSQL = `CREATE SCHEMA IF NOT EXISTS modx;
CREATE OR REPLACE FUNCTION modx.stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
CREATE OR REPLACE TRIGGER orders_modx BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION modx.stamp();
`

// modxDB is a scratch database with the table orders and modxSQL applied once.
func modxDB(t *testing.T) *sql.DB {
	t.Helper()
	db, _ := scratch(t)
	for _, q := range []string{`CREATE TABLE orders (id int, note text)`, `CREATE TABLE other (id int)`, modxSQL} {
		if _, err := db.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// Apply twice: a plugin's file is idempotent (CREATE OR REPLACE): applied again it changes no function and no trigger, and the
// database still matches it.
func TestAPluginsFileAppliesTwiceWithNoChange(t *testing.T) {
	t.Parallel()
	db := modxDB(t)
	ctx := context.Background()
	state := func() string {
		var s string
		if err := db.QueryRowContext(ctx, `SELECT (SELECT string_agg(pg_get_triggerdef(oid), ';' ORDER BY tgname) FROM pg_trigger WHERE NOT tgisinternal)
			|| (SELECT string_agg(pg_get_functiondef(oid), ';' ORDER BY proname) FROM pg_proc WHERE pronamespace = 'modx'::regnamespace)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := state()
	if _, err := db.ExecContext(ctx, modxSQL); err != nil {
		t.Fatalf("the file applied twice: %v", err)
	}
	if after := state(); after != before || !strings.Contains(before, "orders_modx") || !strings.Contains(before, "modx.stamp") {
		t.Errorf("the second application changed the database:\n%s\nthen\n%s", before, after)
	}
	if ds, err := migrate.SQLDrift(ctx, db, []migrate.Raw{{Name: "modx", Text: modxSQL}}); err != nil || len(ds) != 0 {
		t.Errorf("after two applications: %v %v", ds, err)
	}
}

// 18.8-P1b L1: a trigger the file does not make that calls a function the file makes is an older file's rule, or one added by hand, that still
// runs: it is named, as the same name on another table is. A trigger that calls a function the file does not make is not (the cut file of an app
// without an optional part leaves that part's objects in a database made by the whole file).
func TestAPluginsStaleObjectsAreNamed(t *testing.T) {
	t.Parallel()
	db := modxDB(t)
	ctx := context.Background()
	raws := []migrate.Raw{{Name: "modx", Text: modxSQL}}
	for _, c := range []struct{ edit, want string }{
		{`CREATE TRIGGER orders_old AFTER DELETE ON orders FOR EACH ROW EXECUTE FUNCTION modx.stamp()`, "the trigger orders_old on orders calls a function of the plugin modx"},
		{`CREATE TRIGGER orders_modx AFTER DELETE ON other FOR EACH ROW EXECUTE FUNCTION modx.stamp()`, "the trigger orders_modx on other calls a function of the plugin modx"}, // the file's name, on another table
	} {
		if _, err := db.ExecContext(ctx, c.edit); err != nil {
			t.Fatal(err)
		}
		ds, err := migrate.SQLDrift(ctx, db, raws)
		if err != nil || len(ds) != 1 || !strings.Contains(ds[0].Text, c.want) || !ds[0].Kind.Blocking() || !ds[0].Kind.Unwaivable() {
			t.Fatalf("after %q: %v %v, want one blocking difference %q", c.edit, ds, err, c.want)
		}
		if _, err := db.ExecContext(ctx, `DROP TRIGGER IF EXISTS orders_old ON orders; DROP TRIGGER IF EXISTS orders_modx ON other`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `CREATE FUNCTION modx.gone() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
		CREATE TRIGGER orders_gone AFTER DELETE ON orders FOR EACH ROW EXECUTE FUNCTION modx.gone()`); err != nil {
		t.Fatal(err)
	}
	if ds, err := migrate.SQLDrift(ctx, db, raws); err != nil || len(ds) != 0 { // a function and a trigger of the schema that the file never names: not looked at
		t.Errorf("a trigger of a function the file does not make: %v %v", ds, err)
	}
}

// privateFixture is a Private resource: its table holds the CHECK of each Pattern and Enum and the defaults of its fields (privateRules), since no
// write of the engine validates its rows.
var privateFixture = []model.Resource{{Name: "tally", Plural: "tally", Private: true, Fields: []model.Field{
	{Name: "digest", Type: model.String, MaxLength: 64, Pattern: "[0-9a-f]{64}"},
	{Name: "kind", Type: model.String, MaxLength: 20, Enum: []string{"a", "b"}, Default: "a"},
}}}

// 18.8-P1b L2: a CHECK or a default of a Private table that the database lacks blocks the start (a dump restored without them accepts a digest of
// bytes again); the same absence on another table is only a warning.
func TestAMissingCheckOrDefaultOfAPrivateTableBlocksTheStart(t *testing.T) {
	t.Parallel()
	db, _ := scratch(t)
	ctx := context.Background()
	ddl, err := migrate.DDL(privateFixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatalf("%v\n%s", err, ddl)
	}
	drift := func(rs []model.Resource) []migrate.Difference {
		ds, err := migrate.Drift(ctx, db, rs)
		if err != nil {
			t.Fatal(err)
		}
		return ds
	}
	if ds := drift(privateFixture); len(ds) != 0 {
		t.Fatalf("the table the DDL made differs: %v", ds)
	}
	for _, c := range []struct{ edit, undo, want string }{
		{`ALTER TABLE tally DROP CONSTRAINT tally_digest_check`, `ALTER TABLE tally ADD CONSTRAINT tally_digest_check CHECK (digest ~ '^(?:[0-9a-f]{64})$'::text)`, `check "tally_digest_check" of table "tally" is missing`},
		{`ALTER TABLE tally DROP CONSTRAINT tally_kind_check`, `ALTER TABLE tally ADD CONSTRAINT tally_kind_check CHECK (kind = ANY (ARRAY['a'::text, 'b'::text]))`, `check "tally_kind_check" of table "tally" is missing`},
		{`ALTER TABLE tally ALTER COLUMN kind DROP DEFAULT`, `ALTER TABLE tally ALTER COLUMN kind SET DEFAULT 'a'::text`, `column "kind" of table "tally" differs: its default`},
		{`ALTER TABLE tally ALTER COLUMN id DROP DEFAULT`, `ALTER TABLE tally ALTER COLUMN id SET DEFAULT gen_random_uuid()`, `column "id" of table "tally" differs: its default`},
	} {
		if _, err := db.ExecContext(ctx, c.edit); err != nil {
			t.Fatal(err)
		}
		ds := drift(privateFixture)
		if len(ds) != 1 || !strings.Contains(ds[0].Text, c.want) || ds[0].Kind != migrate.PrivateRuleDiffers || !ds[0].Kind.Blocking() {
			t.Errorf("after %q: %v, want one blocking difference %q", c.edit, ds, c.want)
		}
		// the same table declared as an ordinary resource has no CHECK and no default to miss: nothing differs but the extras, which only warn
		for _, d := range drift(withoutPrivate(privateFixture)) {
			if d.Kind.Blocking() {
				t.Errorf("after %q the table of an ordinary resource blocks: %v", c.edit, d)
			}
		}
		if _, err := db.ExecContext(ctx, c.undo); err != nil {
			t.Fatal(err)
		}
	}
	if ds := drift(privateFixture); len(ds) != 0 {
		t.Errorf("after the undo: %v", ds)
	}
}

// A role whose search_path reaches a function now() of its own before pg_catalog (a test that lags the clock does) is no drift: the stored default
// is bound to pg_catalog's now(), whatever text the session prints it with. A default that really is another one still blocks, under that search_path.
func TestADefaultIsReadUnderTheSearchPathOfPublicNotTheSessions(t *testing.T) {
	t.Parallel()
	db, u := scratch(t)
	ctx := context.Background()
	ddl, err := migrate.DDL(privateFixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl+`;
		CREATE SCHEMA lag;
		CREATE FUNCTION lag.now() RETURNS timestamptz LANGUAGE sql STABLE AS $$ SELECT pg_catalog.now() - interval '5 seconds' $$`); err != nil {
		t.Fatalf("%v\n%s", err, ddl)
	}
	cfg, err := pgx.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = `"$user", public, lag, pg_catalog`
	lagged := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = lagged.Close() })
	ds, err := migrate.Drift(ctx, lagged, privateFixture)
	if err != nil || len(ds) != 0 {
		t.Fatalf("the table the DDL made differs under a search_path with a now() of its own: %v, %v", ds, err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE tally ALTER COLUMN created_at SET DEFAULT now() + interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	ds, err = migrate.Drift(ctx, lagged, privateFixture)
	if err != nil || len(ds) != 1 || ds[0].Kind != migrate.PrivateRuleDiffers || !ds[0].Kind.Blocking() {
		t.Errorf("a changed default under that search_path: %v, %v, want one blocking difference", ds, err)
	}
}

func withoutPrivate(rs []model.Resource) []model.Resource {
	out := slices.Clone(rs)
	for i := range out {
		out[i].Private = false
	}
	return out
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
