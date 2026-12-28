// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package pgtest_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }

// failCatcher is a testing.TB that keeps the message of Fatalf (and does not stop the test).
type failCatcher struct {
	testing.TB
	msg string
}

func (*failCatcher) Helper() {}

func (c *failCatcher) Fatalf(format string, args ...any) { c.msg = fmt.Sprintf(format, args...) }

// With no PostgreSQL answering a test fails (never skips), and the message hides the password of every form of DSN.
func TestNoPostgresFailsAndHidesThePassword(t *testing.T) {
	t.Parallel()
	for dsn, want := range map[string]string{
		"host=h user=z0 password=secret dbname=d":                    "host=h user=z0 password=xxxxx dbname=d",
		"host=h password = secret dbname=d":                          "host=h password = xxxxx dbname=d",
		"host=h PASSWORD=secret dbname=d":                            "host=h PASSWORD=xxxxx dbname=d",
		`host=h password='a b' dbname=d`:                             "host=h password=xxxxx dbname=d",
		`host=h password='se\'cret x' dbname=d`:                      "host=h password=xxxxx dbname=d",
		"postgres://u:secret@h/d?sslmode=disable":                    "postgres://u:xxxxx@h/d?sslmode=disable",
		"postgres://u@h/d?password=secret&sslmode=disable":           "postgres://u@h/d?password=xxxxx&sslmode=disable",
		"postgres://u@h/d?sslmode=disable&password=secret":           "postgres://u@h/d?sslmode=disable&password=xxxxx",
		"host=h user=z0 dbname=d":                                    "host=h user=z0 dbname=d",
		"host=h password=secret sslrootcert=file:///etc/ca/root.pem": "host=h password=xxxxx sslrootcert=file:///etc/ca/root.pem",
	} {
		c := &failCatcher{TB: t}
		pgtest.NoPostgres(c, dsn, errors.New("refused"))
		if !strings.HasPrefix(c.msg, "no PostgreSQL at "+want+": refused\n") {
			t.Errorf("%s\n logged %s\nwanted %s", dsn, c.msg, want)
		}
	}
}

// connect opens a connection to u, closed when the test ends.
func connect(t *testing.T, u string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// get scans the one row of q into dest.
func get(t *testing.T, c *pgx.Conn, q string, dest ...any) {
	t.Helper()
	if err := c.QueryRow(context.Background(), q).Scan(dest...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// Parallel FromDDL calls of tests that called Own, for one new list, build its template once and each get a copy of their own, dropped
// with the test; a template dropped meanwhile is built again.
func TestOwnCopiesOneTemplateAndRebuildsADroppedOne(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	ddl := []string{"CREATE TABLE t (n bigint)", fmt.Sprintf("INSERT INTO t VALUES (%d)", time.Now().UnixNano())} // a list no earlier run built
	var names sync.Map
	oneRow := func(t *testing.T) {
		var n int64
		var name string
		get(t, connect(t, pgtest.FromDDL(t, ddl...)), "SELECT count(*), current_database() FROM t", &n, &name)
		if _, again := names.LoadOrStore(name, true); n != 1 || again {
			t.Errorf("%d rows in %s, lent before %v", n, name, again)
		}
	}
	admin := connect(t, pgtest.DSN())
	tpl := pgtest.TemplateName(ddl)
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+tpl+" WITH (FORCE)") })
	t.Run("copies", func(t *testing.T) {
		for i := range 8 {
			t.Run(strconv.Itoa(i), func(t *testing.T) { t.Parallel(); oneRow(t) })
		}
	})
	var tmps, left int
	names.Range(func(name, _ any) bool {
		var n int
		_ = admin.QueryRow(t.Context(), "SELECT count(*) FROM pg_database WHERE datname = $1", name).Scan(&n)
		left += n
		return true
	})
	if err := admin.QueryRow(t.Context(), "SELECT count(*) FROM pg_database WHERE datname LIKE $1", tpl+`\_%`).Scan(&tmps); err != nil || tmps != 0 || left != 0 {
		t.Errorf("%d temporary databases left, %d copies, %v", tmps, left, err)
	}
	if _, err := admin.Exec(t.Context(), "DROP DATABASE "+tpl+" WITH (FORCE)"); err != nil { // fails if no template was made
		t.Fatal(err)
	}
	oneRow(t)
}

// A database FromDDL lends comes back as the template made it: the same database (no CREATE and no DROP per test), the template's rows
// restored without running a trigger, the others gone, every sequence where the template left it, the planner statistics of an ANALYZE
// gone, the connection the test left ended, its advisory lock released, and the role's three timeouts set.
func TestFromDDLLendsTheSameDatabaseReset(t *testing.T) {
	t.Parallel()
	ddl := []string{fmt.Sprintf(`CREATE TABLE t (id bigserial PRIMARY KEY, n bigint);
		CREATE TABLE u (t bigint REFERENCES t ON DELETE CASCADE);
		CREATE TABLE log (x int);
		CREATE SEQUENCE s;
		INSERT INTO t (n) VALUES (%d);
		SELECT nextval('s');
		CREATE FUNCTION logged() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO log VALUES (1); RETURN NEW; END$$;
		CREATE TRIGGER logged AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION logged()`, time.Now().UnixNano())}
	var first uint32
	var left *pgx.Conn
	t.Run("dirty", func(t *testing.T) {
		u := pgtest.FromDDL(t, ddl...)
		var err error
		if left, err = pgx.Connect(context.Background(), u); err != nil { // never closed: the pool ends it
			t.Fatal(err)
		}
		get(t, left, "SELECT oid FROM pg_database WHERE datname = current_database()", &first)
		for _, timeout := range []string{"statement_timeout", "lock_timeout", "idle_in_transaction_session_timeout"} {
			var v string
			if get(t, left, "SELECT current_setting('"+timeout+"')", &v); v != "30s" {
				t.Errorf("%s %q", timeout, v)
			}
		}
		for _, q := range []string{"INSERT INTO t (n) VALUES (2)", "INSERT INTO u SELECT id FROM t", "SELECT nextval('s')", "SELECT pg_advisory_lock(7)", "CREATE TEMP TABLE tmp (x int)", "ANALYZE t"} {
			if _, err := left.Exec(context.Background(), q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	})
	if err := left.Ping(context.Background()); err == nil {
		t.Error("the connection the test left is still open")
	}
	t.Run("clean", func(t *testing.T) {
		c := connect(t, pgtest.FromDDL(t, ddl...))
		var again uint32
		var rows, refs, logs, s, id, stats int64
		var locked bool
		get(t, c, "SELECT oid FROM pg_database WHERE datname = current_database()", &again)
		get(t, c, "SELECT (SELECT count(*) FROM t), (SELECT count(*) FROM u), (SELECT count(*) FROM log), nextval('s'), nextval('t_id_seq'), pg_try_advisory_lock(7), "+
			"(SELECT count(*) FROM pg_stats WHERE schemaname = 'public')", &rows, &refs, &logs, &s, &id, &locked, &stats)
		if again != first || rows != 1 || refs != 0 || logs != 0 || s != 2 || id != 2 || !locked || stats != 0 {
			t.Errorf("database %d then %d; %d rows of t, %d of u, %d of log; next s %d, next id %d; lock free %v; %d planner statistics left",
				first, again, rows, refs, logs, s, id, locked, stats)
		}
	})
}

// A migration of `migrate diff` with CREATE INDEX CONCURRENTLY, among other statements, makes what it says: the index is there, is valid and refuses, and the rows
// that a statement before it wrote are there once.
func TestFromDDLTakesAConcurrentIndex(t *testing.T) {
	t.Parallel()
	first := fmt.Sprintf("CREATE TABLE t (code text, n bigint); INSERT INTO t VALUES ('a', %d)", time.Now().UnixNano())
	c := connect(t, pgtest.FromDDL(t, first, `-- atlas:txmode none

ALTER TABLE "t" ADD COLUMN "note" text NULL;
INSERT INTO t VALUES ('b');
CREATE UNIQUE INDEX CONCURRENTLY "t_code_key" ON "t" ("code");
create index
concurrently t_note ON t (note);
DROP INDEX CONCURRENTLY t_note;
`))
	var rows, indexes int
	get(t, c, "SELECT (SELECT count(*) FROM t), (SELECT count(*) FROM pg_index WHERE indrelid = 't'::regclass AND indisvalid AND indisunique)", &rows, &indexes)
	if rows != 2 || indexes != 1 {
		t.Errorf("%d rows and %d valid unique indexes, want 2 and 1", rows, indexes)
	}
	if _, err := c.Exec(t.Context(), "INSERT INTO t VALUES ('a')"); err == nil {
		t.Error("the unique index refuses nothing")
	}
}

// cleanups is a testing.TB that keeps the cleanups and the Errorf messages, to run the end of a test inside another.
type cleanups struct {
	testing.TB
	fns  []func()
	errs []string
}

func (*cleanups) Helper()             {}
func (c *cleanups) Cleanup(f func())  { c.fns = append(c.fns, f) }
func (c *cleanups) Fatal(args ...any) { c.errs = append(c.errs, fmt.Sprint(args...)) }
func (c *cleanups) Errorf(format string, args ...any) {
	c.errs = append(c.errs, fmt.Sprintf(format, args...))
}

func (c *cleanups) end() {
	for i := len(c.fns) - 1; i >= 0; i-- {
		c.fns[i]()
	}
}

// A test that changes the schema or the settings of a database FromDDL lent fails and names Own; the database is dropped, and the next
// one lent has none of the change.
func TestFromDDLRefusesADatabaseTheTestChanged(t *testing.T) {
	t.Parallel()
	ddl := []string{fmt.Sprintf(`CREATE TABLE t (n bigint, s text); INSERT INTO t VALUES (%d); CREATE INDEX ti ON t (n); CREATE SEQUENCE q;
		CREATE RULE r AS ON UPDATE TO t DO ALSO NOTIFY a; CREATE FOREIGN DATA WRAPPER w; CREATE FUNCTION h(x int) RETURNS int LANGUAGE sql AS 'SELECT x';
		CREATE FUNCTION g() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; END;
		CREATE AGGREGATE agg(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0'); CREATE OPERATOR FAMILY fam USING hash;
		CREATE TEXT SEARCH DICTIONARY dict (TEMPLATE = simple); CREATE TEXT SEARCH CONFIGURATION conf (COPY = simple);
		CREATE CONVERSION conv FOR 'UTF8' TO 'LATIN1' FROM utf8_to_iso8859_1;
		CREATE OPERATOR CLASS opc FOR TYPE int4 USING hash AS OPERATOR 1 =, FUNCTION 1 hashint4(int4)`, time.Now().UnixNano())}
	t.Run("changes", func(t *testing.T) {
		for i, change := range []string{
			"CREATE TABLE extra (x int)",
			"ALTER TABLE t ADD COLUMN m int",
			"CREATE INDEX ON t (n)",
			"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1'",
			"COMMENT ON TABLE t IS 'x'",
			"DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET work_mem = ''8MB''', current_database()); END $$",
			"CREATE OR REPLACE FUNCTION g() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 2; END", // prosrc is empty: the body is the SQL one
			"ALTER FUNCTION g() SECURITY DEFINER",
			"ALTER TABLE t FORCE ROW LEVEL SECURITY",
			"ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC",
			// a function's definition and owner
			"DROP FUNCTION g(); CREATE FUNCTION g() RETURNS SETOF int LANGUAGE sql BEGIN ATOMIC SELECT 1; END",
			"CREATE OR REPLACE FUNCTION h(x int DEFAULT 1) RETURNS int LANGUAGE sql AS 'SELECT x'",
			"ALTER FUNCTION g() COST 5",
			"ALTER FUNCTION g() PARALLEL SAFE",
			"ALTER FUNCTION g() LEAKPROOF",
			"ALTER FUNCTION g() OWNER TO pg_database_owner",
			// a table's owner, a column's grant and attributes, an index, a sequence, a rule
			"ALTER TABLE t OWNER TO pg_database_owner",
			"GRANT SELECT (n) ON t TO PUBLIC",
			"ALTER TABLE t ALTER COLUMN n SET STATISTICS 5",
			"ALTER TABLE t ALTER COLUMN s SET COMPRESSION pglz",
			"ALTER TABLE t ALTER COLUMN n SET (n_distinct = 5)",
			"ALTER TABLE t CLUSTER ON ti",
			"ALTER SEQUENCE q CACHE 10",
			"ALTER SEQUENCE q OWNED BY t.n",
			"CREATE OR REPLACE RULE r AS ON UPDATE TO t DO ALSO NOTIFY b",
			"ALTER TABLE t DISABLE RULE r",
			// objects outside a schema's relations, functions and types, and the database's comment
			"CREATE CAST (t AS int) WITH INOUT",
			"CREATE OPERATOR === (LEFTARG = int, RIGHTARG = int, FUNCTION = int4eq)",
			"CREATE COLLATION c FROM \"C\"",
			"CREATE TEXT SEARCH CONFIGURATION ts (COPY = simple)",
			"CREATE FOREIGN DATA WRAPPER w2",
			"CREATE SERVER v FOREIGN DATA WRAPPER w",
			"CREATE ACCESS METHOD m TYPE TABLE HANDLER heap_tableam_handler",
			"DO $$ BEGIN EXECUTE format('COMMENT ON DATABASE %I IS ''x''', current_database()); END $$",
			// an aggregate's transition function (its function line has no definition), and the rarer kinds
			"CREATE OR REPLACE AGGREGATE agg(int) (SFUNC = int4mi, STYPE = int, INITCOND = '0')",
			"CREATE TEXT SEARCH DICTIONARY d (TEMPLATE = simple)",
			"CREATE CONVERSION cv FOR 'UTF8' TO 'LATIN1' FROM utf8_to_iso8859_1",
			"CREATE OPERATOR CLASS oc FOR TYPE int4 USING hash FAMILY fam AS OPERATOR 1 =, FUNCTION 1 hashint4(int4)",
			"CREATE OPERATOR FAMILY fam2 USING hash",
			// the other settings of an aggregate, and an ALTER of the rarer kinds
			"CREATE OR REPLACE AGGREGATE agg(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0', COMBINEFUNC = int4pl)",
			"CREATE OR REPLACE AGGREGATE agg(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0', PARALLEL = SAFE)",
			"CREATE OR REPLACE AGGREGATE agg(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0', SORTOP = >)",
			"CREATE OR REPLACE AGGREGATE agg(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0', MSFUNC = int4pl, MINVFUNC = int4mi, MSTYPE = int)",
			"ALTER TEXT SEARCH DICTIONARY dict (STOPWORDS = english)",
			"ALTER TEXT SEARCH CONFIGURATION conf DROP MAPPING FOR word",
			"ALTER CONVERSION conv RENAME TO conv2",
			"ALTER OPERATOR CLASS opc USING hash RENAME TO opc2",
			"ALTER OPERATOR FAMILY fam USING hash ADD FUNCTION 1 (int4) hashint4(int4)",
			"ALTER OPERATOR FAMILY fam USING hash ADD OPERATOR 1 = (int4, int4)",
			"ALTER FOREIGN DATA WRAPPER w OPTIONS (ADD a 'b')",
		} {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel() // the dropped databases share their checkpoints
				c := &cleanups{TB: t}
				conn, err := pgx.Connect(context.Background(), pgtest.FromDDL(c, ddl...))
				if err != nil {
					t.Fatal(err)
				}
				_, err = conn.Exec(context.Background(), change)
				_ = conn.Close(context.Background())
				if err != nil {
					c.end()
					t.Fatalf("%s: %v", change, err)
				}
				if c.end(); len(c.errs) != 1 || !strings.Contains(c.errs[0], "pgtest.Own(t)") {
					t.Errorf("%s: %q", change, c.errs)
				}
			})
		}
	})
	var extra, m, functions int64
	get(t, connect(t, pgtest.FromDDL(t, ddl...)), `SELECT count(to_regclass('extra')), count(*) FILTER (WHERE attname = 'm'), (SELECT count(*) FROM pg_proc WHERE proname = 'f')
		FROM pg_attribute WHERE attrelid = 't'::regclass`, &extra, &m, &functions)
	if extra+m+functions != 0 {
		t.Errorf("the next database lent has the table extra %d, the column m %d, the function f %d", extra, m, functions)
	}
}

// FromDDL refuses, naming it and Own, a DDL whose objects a reset cannot give back: a materialized view (a REFRESH of the test would
// survive the TRUNCATE) and a trigger enabled ALWAYS or REPLICA (it fires during the reset's COPY). Own lends such a DDL.
func TestFromDDLRefusesATemplateItCannotReset(t *testing.T) {
	t.Parallel()
	const table = "CREATE TABLE t (n int); CREATE TABLE log (x int); INSERT INTO t VALUES (1); " +
		"CREATE FUNCTION logged() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO log VALUES (1); RETURN NEW; END$$; " +
		"CREATE TRIGGER logged AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION logged()"
	for ddl, want := range map[string]string{
		table + "; CREATE MATERIALIZED VIEW mv AS SELECT count(*) AS c FROM t": "the materialized view mv",
		table + "; ALTER TABLE t ENABLE ALWAYS TRIGGER logged":                 "the trigger logged on t enabled ALWAYS",
		table + "; ALTER TABLE t ENABLE REPLICA TRIGGER logged":                "the trigger logged on t enabled REPLICA",
	} {
		c := &cleanups{TB: t}
		pgtest.FromDDL(c, ddl)
		if c.end(); len(c.errs) != 1 || !strings.Contains(c.errs[0], want) || !strings.Contains(c.errs[0], "pgtest.Own(t)") {
			t.Errorf("%s: %q", want, c.errs)
		}
	}
	t.Run("own", func(t *testing.T) {
		pgtest.Own(t)
		var c int64
		get(t, connect(t, pgtest.FromDDL(t, table+"; CREATE MATERIALIZED VIEW mv AS SELECT count(*) AS c FROM t")), "SELECT c FROM mv", &c)
		if c != 1 {
			t.Errorf("mv.c %d", c)
		}
	})
}

// TestTheServerOfTheTestsIsTheOneOfTheVariable: Z0_TEST_PG names the PostgreSQL of the tests of an app; unset, it is the one of the gate.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheServerOfTheTestsIsTheOneOfTheVariable(t *testing.T) {
	t.Setenv("Z0_TEST_PG", "postgres://u@db.example/tests") //testhygiene:ok the variable is what a user of pgtest sets
	if got := pgtest.DSN(); got != "postgres://u@db.example/tests" {
		t.Errorf("with Z0_TEST_PG the tests run on %q", got)
	}
	t.Setenv("Z0_TEST_PG", "") //testhygiene:ok the variable is what a user of pgtest sets
	if u, err := url.Parse(pgtest.DSN()); err != nil || u.Host != "127.0.0.1:5464" {
		t.Errorf("without it they run on %v (%v)", u, err)
	}
}
