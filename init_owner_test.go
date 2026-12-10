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

// 15.7 S34, turned by 18.2b: `<app> init --owner OWNER` is the owner declaration of the start with the one owner OWNER: core's tables in
// force for it, outside every rule, once per set.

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

// 18.2b (D3, Q13): init is the declaration of the start: the same owner a second time writes nothing, says so and exits 0.
func TestInitTheSameOwnerTwiceWritesNothing(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	if code, out, errs := initRun(t, u, nil, "--owner", "ann"); code != 0 || !strings.Contains(out, "ann declared") {
		t.Fatalf("first init: %d %q %q", code, out, errs)
	}
	code, out, errs := initRun(t, u, nil, "--owner", "ann")
	if code != 0 || !strings.Contains(out, "ann already declared") {
		t.Fatalf("second init: %d %q %q", code, out, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != 9 {
		t.Errorf("versions %d (want 9)", n)
	}
}

// 18.2b (D8): an init after a table of the three is in force is a hand-over, as a start with a new set is: core's tables name the owner,
// except the one the app's own table rules (here decision_approval: the developer's table wins, put back in force from the app's seed).
func TestInitAfterATableIsInForceHandsOver(t *testing.T) {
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
	if code := run(context.Background(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, initSchemas, seed); code != 0 || !strings.Contains(o.String(), "ann declared") {
		t.Fatalf("init: %d %q %q", code, o.String(), e.String())
	}
	if n := namesOf(t, u, "ann"); n != 7 { // turned (18.2b phase 1c): the developer's table of decision_approval wins over core's, so seven name ann
		t.Errorf("tables naming ann: %d, want core's seven (the app's table of decision_approval stays)", n)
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
