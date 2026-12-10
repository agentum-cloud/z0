// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 15.7 S34: `<app> init --owner OWNER` puts the first decision tables of core's three resources in force for the owner, through the one seed
// path of the start, outside every rule, with one row of the operator log. It refuses an app whose three resources already have a table.

var initSchemas = []Interface{Alpha{}}

// initDB is a database with the tables of the DDL of initSchemas.
func initDB(t *testing.T) string {
	t.Helper()
	u := scratch(t)
	exec(t, u, seededDDL(t, initSchemas))
	return u
}

// initRun runs `init args` over the database u, with the app's own table (Alpha) as its seed.
func initRun(t *testing.T, u string, lookup func(context.Context, string) (string, bool, error), args ...string) (code int, out, errs string) {
	t.Helper()
	var opts []Option // do2 gives the app's own table (Alpha) as the seed; WithSeed concatenates, so it is not given twice
	if lookup != nil {
		opts = append(opts, WithOwnerLookup(lookup))
	}
	return do2(t, envOf("DATABASE_URL", u), initSchemas, opts, append([]string{"init"}, args...)...)
}

// countOf is the number the query answers.
func countOf(t *testing.T, u, query string, args ...any) (n int) {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if err := c.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// With no lookup (an app whose users come from an IdP) the owner is the id or the sub as given: it is the actor id of the three tables, and
// the app's own seed is in force beside them. No table is made for a resource nobody declared (session).
func TestInitOwnerSub(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	code, out, errs := initRun(t, u, nil, "--owner", "idp|alice-7")
	if code != 0 || !strings.Contains(out, "owner: idp|alice-7") || strings.Contains(out, "(created)") {
		t.Fatalf("init: %d %q %q", code, out, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE status = 'active'`); n != 9 {
		t.Errorf("active versions: %d, want 8 of core (3 decisions, 5 flows) and the app's own", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE status = 'active' AND "table"::text LIKE '%idp|alice-7%'`); n != 8 {
		t.Errorf("tables that name the owner: %d, want core's eight", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decisions WHERE resource = 'session'`); n != 0 {
		t.Errorf("a table of session: %d", n)
	}
}

// A lookup that makes the user says so: the answer carries the id it made, which is the owner.
func TestInitOwnerCreates(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	var got string
	code, out, errs := initRun(t, u, func(_ context.Context, arg string) (string, bool, error) {
		got = arg
		return "3f2c0000-0000-4000-8000-000000000001", true, nil
	}, "--owner", "alice@example.com")
	if code != 0 || got != "alice@example.com" || !strings.Contains(out, "owner: 3f2c0000-0000-4000-8000-000000000001 (created)") {
		t.Fatalf("init: %d, lookup of %q, %q %q", code, got, out, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE status = 'active' AND "table"::text LIKE '%3f2c0000-0000-4000-8000-000000000001%'`); n != 8 {
		t.Errorf("tables that name the owner: %d, want 8", n)
	}
}

// A lookup that refuses (identity: an unverified user) stops the command with nothing written.
func TestInitOwnerVerifiedOnly(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	code, out, errs := initRun(t, u, func(context.Context, string) (string, bool, error) {
		return "", false, errors.New("the address of the user is not verified")
	}, "--owner", "bob@example.com")
	if code != 1 || out != "" || !strings.Contains(errs, "not verified") {
		t.Fatalf("init: %d %q %q", code, out, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decisions`); n != 0 {
		t.Errorf("written: %d decisions", n)
	}
}

// The second init is refused before its lookup runs (a user is not made for a refused command), and writes nothing.
func TestInitTwiceRefused(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	if code, out, errs := initRun(t, u, nil, "--owner", "ann"); code != 0 {
		t.Fatalf("first init: %d %q %q", code, out, errs)
	}
	asked := false
	code, out, errs := initRun(t, u, func(context.Context, string) (string, bool, error) { asked = true; return "bob", true, nil }, "--owner", "bob")
	if code != 1 || out != "" || asked || !strings.Contains(errs, "in force") {
		t.Fatalf("second init: %d %q %q, lookup asked %v", code, out, errs, asked)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 9 {
		t.Errorf("versions %d (want 9)", n)
	}
}

// One table in force of any of the three is enough to refuse: the owner of the others is not changed behind its back.
func TestInitRefusedWhenAnyOfTheThreeHasATable(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	tbl, err := json.Marshal(tableOf("[" + allowRow + "]"))
	if err != nil {
		t.Fatal(err)
	}
	seed := WithSeed([]byte(`[{"name":"approvals","resource":"decision_approval","table":` + string(tbl) + `}]`))
	a := start(t, envOf("DATABASE_URL", u), initSchemas, seed) // the start puts the app's table in force, here one of core's three
	a.stop(t)
	var o, e syncBuffer
	if code := run(context.Background(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, initSchemas, seed); code != 1 || !strings.Contains(e.String(), "decision_approval") {
		t.Fatalf("init: %d %q %q", code, o.String(), e.String())
	}
}

// The start seeds the app's own tables when no decision ever was; an init after it puts core's three in force and leaves the app's alone
// (its table is not written again as a new version).
func TestInitAfterTheStartKeepsTheAppsTables(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := start(t, envOf("DATABASE_URL", u), initSchemas)
	a.stop(t)
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 1 {
		t.Fatalf("versions after the start: %d, want the app's one", n)
	}
	if code, out, errs := initRun(t, u, nil, "--owner", "ann"); code != 0 {
		t.Fatalf("init: %d %q %q", code, out, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 9 {
		t.Errorf("versions: %d, want the app's one and core's eight", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha'`); n != 1 {
		t.Errorf("versions of the app's own table: %d, want 1", n)
	}
}

// A wrong command line or setup is exit 2 and nothing is written: no owner, a blank one, an app with no decision tables.
func TestInitRefusesAWrongSetup(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	for name, c := range map[string]struct {
		args []string
		opts []Option
	}{
		"no owner":          {[]string{"init"}, allowAllSeed(initSchemas)},
		"a blank owner":     {[]string{"init", "--owner", "  "}, allowAllSeed(initSchemas)},
		"an owner twice":    {[]string{"init", "--owner", "a", "b"}, allowAllSeed(initSchemas)},
		"no decision table": {[]string{"init", "--owner", "ann"}, nil},
		"two lookups": {[]string{"init", "--owner", "ann"}, append(allowAllSeed(initSchemas),
			WithOwnerLookup(func(context.Context, string) (string, bool, error) { return "a", false, nil }),
			WithOwnerLookup(func(context.Context, string) (string, bool, error) { return "b", false, nil }))},
	} {
		var o, e syncBuffer
		if code := run(context.Background(), c.args, envOf("DATABASE_URL", u), nil, &o, &e, initSchemas, c.opts...); code != 2 {
			t.Errorf("%s: exit %d, want 2 (%q)", name, code, e.String())
		}
	}
	if n := countOf(t, u, `SELECT count(*) FROM decisions`); n != 0 {
		t.Errorf("written: %d decisions", n)
	}
}

// databaseOf names host:port/name and never the user or the password.
func TestTheDatabaseOfTheInitLineHasNoPassword(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"postgres://admin:s3cret@db.example:5432/shop?sslmode=disable": "db db.example:5432/shop",
		"postgresql://admin:s3cret@10.0.0.5/shop":                      "db 10.0.0.5/shop",
		"host=db user=admin password=s3cret dbname=shop":               "a database (its address is not a URL)",
	} {
		if got := databaseOf(in); got != want || strings.Contains(got, "s3cret") || strings.Contains(got, "admin") {
			t.Errorf("databaseOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// do2 is do with options.
func do2(t *testing.T, getenv func(string) string, schemas []Interface, opts []Option, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e syncBuffer
	code = run(context.Background(), args, getenv, nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...)
	return code, o.String(), e.String()
}
