// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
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
	return fromDDL(t, seededDDL(t, initSchemas))
}

// initRun runs `init args` over the database u, with the app's own table (Alpha) as its seed, and resolve as the resolve of a lookup whose
// key is the owner in lower case (none when nil).
func initRun(t *testing.T, u string, resolve func(Tx, string) (string, error), args ...string) (code int, out, errs string) {
	t.Helper()
	var opts []Option // do2 gives the app's own table (Alpha) as the seed; WithSeed concatenates, so it is not given twice
	if resolve != nil {
		opts = append(opts, lookupOf(resolve)...)
	}
	return do2(t, envOf("DATABASE_URL", u), initSchemas, opts, append([]string{"init"}, args...)...)
}

// lookupOf is a WithOwnerLookup of a handler of its own: the key is the owner in lower case, the resolve is resolve.
func lookupOf(resolve func(Tx, string) (string, error)) []Option {
	h, reg := plugHandler(Handler{Name: "owners"})
	return []Option{reg, plugOwnerLookup(h, func(s string) (string, error) { return strings.ToLower(s), nil }, resolve)}
}

// coreTables is how many permission tables core puts in force for the owners at a start: the entries of its seed document, but those of the
// resources in without (a resource the app of a test does not have). It is the one source of every count of core's tables in the tests (a new
// core resource with a table changes the document and no test).
func coreTables(t *testing.T, without ...string) int {
	t.Helper()
	b, err := os.ReadFile("internal/decision/seeds/decisions.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct{ Resource string }
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !slices.Contains(without, e.Resource) {
			n++
		}
	}
	return n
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
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id IN (SELECT active_version_id FROM decisions)`); n != coreTables(t)+1 {
		t.Errorf("active versions: %d, want core's %d and the app's own", n, coreTables(t))
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id IN (SELECT active_version_id FROM decisions) AND "table"::text LIKE '%idp|alice-7%'`); n != coreTables(t) {
		t.Errorf("tables that name the owner: %d, want core's %d", n, coreTables(t))
	}
	if n := countOf(t, u, `SELECT count(*) FROM decisions WHERE resource = 'session'`); n != 0 {
		t.Errorf("a table of session: %d", n)
	}
}

// 18.2b phase 2: with a lookup the set is the key of the owner (what init prints and z0_owner stores), and the tables name the id its
// resolve answers in the declaration's transaction.
func TestInitOwnerCreates(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	var got string
	code, out, errs := initRun(t, u, func(_ Tx, key string) (string, error) {
		got = key
		return "3f2c0000-0000-4000-8000-000000000001", nil
	}, "--owner", "Alice@Example.com")
	if code != 0 || got != "alice@example.com" || !strings.Contains(out, "owner: alice@example.com declared") {
		t.Fatalf("init: %d, resolve of %q, %q %q", code, got, out, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id IN (SELECT active_version_id FROM decisions) AND "table"::text LIKE '%3f2c0000-0000-4000-8000-000000000001%'`); n != coreTables(t) {
		t.Errorf("tables that name the owner: %d, want core's %d", n, coreTables(t))
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner WHERE owners = '["alice@example.com"]'`); n != 1 {
		t.Errorf("the set stored by its key: %d rows", n)
	}
}

// A resolve that refuses (identity: a pre-hijacked address) stops the command with nothing written, the owner row included.
func TestInitOwnerRefusedByTheResolve(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	code, out, errs := initRun(t, u, func(Tx, string) (string, error) {
		return "", errors.New("the address of the user is not verified")
	}, "--owner", "bob@example.com")
	if code != 1 || out != "" || !strings.Contains(errs, "not verified") || countOf(t, u, `SELECT count(*) FROM z0_owner`) != 0 {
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
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != coreTables(t)+1 {
		t.Errorf("versions %d (want core's %d and the app's one)", n, coreTables(t))
	}
}

// 18.2b (D8): an init after a table of the three is in force is a hand-over, as a start with a new set is: core's tables name the owner,
// except the one the app's own table rules (here flow: the developer's table wins, put back in force from the app's seed).
func TestInitAfterATableIsInForceHandsOver(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	tbl, err := json.Marshal(tableOf("[" + allowRow + "]"))
	if err != nil {
		t.Fatal(err)
	}
	seed := WithSeed([]byte(`[{"name":"approvals","resource":"flow","table":` + string(tbl) + `}]`))
	a := start(t, envOf("DATABASE_URL", u), initSchemas, seed) // the start puts the app's table in force, here one of core's
	a.stop(t)
	var o, e syncBuffer
	if code := run(context.Background(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, initSchemas, seed); code != 0 || !strings.Contains(o.String(), "ann declared") {
		t.Fatalf("init: %d %q %q", code, o.String(), e.String())
	}
	if n := namesOf(t, u, "ann"); n != coreTables(t)-1 { // the developer's table of flow wins over core's, so all but it name ann
		t.Errorf("tables naming ann: %d, want core's %d but the one of flow (the app's table of flow stays)", n, coreTables(t))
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
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != coreTables(t)+1 {
		t.Errorf("versions: %d, want the app's one and core's %d", n, coreTables(t))
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha'`); n != 1 {
		t.Errorf("versions of the app's own table: %d, want 1", n)
	}
}

// A wrong command line or setup is exit 2 and nothing is written: no owner, a blank one, an owner twice, two lookups.
func TestInitRefusesAWrongSetup(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	for name, c := range map[string]struct {
		args []string
		opts []Option
	}{
		"no owner":       {[]string{"init"}, allowAllSeed(initSchemas)},
		"a blank owner":  {[]string{"init", "--owner", "  "}, allowAllSeed(initSchemas)},
		"an owner twice": {[]string{"init", "--owner", "a", "b"}, allowAllSeed(initSchemas)},
		"two lookups": {[]string{"init", "--owner", "ann"}, slices.Concat(allowAllSeed(initSchemas),
			lookupOf(func(Tx, string) (string, error) { return "a", nil }), lookupOf(func(Tx, string) (string, error) { return "b", nil }))},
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
