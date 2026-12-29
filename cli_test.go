// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- commands ----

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

// ---- exitcodes ----

// TestTheExitCodes holds every row of the exit-code rule of docs/schema.md: 0 done; 1 it failed on contact (the database, the
// files), a declaration error, or found something (migrate lint, migrate check); 2 it was refused before contact, because the command line or the
// environment is wrong (an unknown command or flag, a bad variable, two in conflict).
func TestTheExitCodes(t *testing.T) {
	t.Parallel()
	mem := []string{"DATABASE_URL", scratch(t)} // a database no command here opens: each ends before the store, or prints
	with := func(kv ...string) []string { return append(append([]string{}, mem...), kv...) }
	for _, c := range []struct {
		what string
		env  []string
		args []string
		code int
	}{
		{"ddl", mem, []string{"ddl"}, 0},
		{"unknown command", mem, []string{"bogus"}, 2},
		{"a Z0_DEV_DATABASE_URL that is no URL", append([]string{"Z0_DEV_DATABASE_URL", "%"}, mem...), []string{"migrate", "check"}, 2},
		{"unknown flag of serve", mem, []string{"serve", "-bogus"}, 2},
		{"a word after mcp", mem, []string{"mcp", "extra"}, 2},
		{"migrate without a subcommand", mem, []string{"migrate"}, 2},
		{"migrate lint with an unknown flag", mem, []string{"migrate", "lint", "-bogus"}, 2},
		{"migrate lint of fewer than no migrations", []string{"Z0_DEV_DATABASE_URL", "postgres://scratch"}, []string{"migrate", "lint", "-n", "-1"}, 2},
		{"migrate lint of a number that is none", mem, []string{"migrate", "lint", "-n", "two"}, 2},
		{"no store for check", nil, []string{"check"}, 2},
		{"check with an unknown flag", mem, []string{"check", "-bogus"}, 2},
		{"check of a database that does not answer", []string{"DATABASE_URL", "postgres://z0:z0@127.0.0.1:1/none?connect_timeout=1"}, []string{"check"}, 2},
		{"migrate hash with an unknown flag", mem, []string{"migrate", "hash", "-bogus"}, 2},
		{"migrate hash of a directory that is not there", mem, []string{"migrate", "hash", "-dir", "/nonexistent/z0"}, 1},
		{"migrate without the scratch database", mem, []string{"migrate", "check"}, 2},
		{"migrate down without a name", mem, []string{"migrate", "down"}, 2},
		{"migrate down without the scratch database", mem, []string{"migrate", "down", "x"}, 2},
		{"migrate down with an unknown flag", mem, []string{"migrate", "down", "-bogus", "x"}, 2},
		{"no store", nil, nil, 2},
		{"no store for mcp", nil, []string{"mcp"}, 2},
		{"a DATABASE_URL that is no URL", []string{"DATABASE_URL", "%"}, nil, 2},
		{"PORT=abc", with("PORT", "abc"), nil, 2},
		{"PORT=70000", with("PORT", "70000"), nil, 2},
		{"Z0_TRUSTED_ORIGINS that is no origin", with("Z0_TRUSTED_ORIGINS", "https://app.example.com/path"), nil, 2},
		{"Z0_TRUSTED_ORIGINS without a scheme", with("Z0_TRUSTED_ORIGINS", "app.example.com"), nil, 2},
		{"Z0_LISTEN without a port", with("Z0_LISTEN", "localhost"), nil, 2},
		{"Z0_SCHEMA_CHECK=foo with a scratch database", with("Z0_SCHEMA_CHECK", "foo"), nil, 2},
		{"Z0_SCHEMA_CHECK=foo with a database", []string{"DATABASE_URL", "postgres://x", "Z0_SCHEMA_CHECK", "foo"}, nil, 2},
		{"a database that does not answer", []string{"DATABASE_URL", "postgres://z0:z0@127.0.0.1:1/none?connect_timeout=1"}, nil, 1},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			code, _, errs := do(t, envOf(c.env...), []Interface{Order{}}, c.args...)
			if code != c.code || (c.code != 0 && errs == "") {
				t.Errorf("exit %d, want %d: %q", code, c.code, errs)
			}
			if env := c.args == nil || c.args[0] == "mcp" && len(c.args) == 1; c.code == 2 && env && strings.Count(strings.TrimPrefix(errs, coreNote), "\n") != 1 { // after core's closed note
				t.Errorf("a wrong environment is one line on stderr: %q", errs)
			}
		})
	}
}

// help, -h and --help are no mistake: the usage on stdout, exit 0; an unknown command is exit 2 with the usage on stderr.
func TestHelpIsExitZeroOnStdout(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}, {"serve", "-h"}, {"ddl", "--help"}, {"migrate", "-h"}, {"migrate", "lint", "-h"}} {
		code, out, errs := do(t, envOf(), []Interface{Order{}}, args...)
		if code != 0 || !strings.HasPrefix(out, "usage: <app> ") || errs != "" {
			t.Errorf("%v: exit %d, stdout %.40q, stderr %q", args, code, out, errs)
		}
	}
	code, out, errs := do(t, envOf(), []Interface{Order{}}, "bogus")
	if code != 2 || out != "" || !strings.Contains(errs, "usage: <app> ") {
		t.Errorf("an unknown command: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

// A declaration error is exit 1 in every command that reads the declarations, migrate included: it is no mistake of the command line.
func TestADeclarationErrorIsExitOneInEveryCommand(t *testing.T) {
	t.Parallel()
	env := envOf("DATABASE_URL", scratch(t), "Z0_DEV_DATABASE_URL", "postgres://z0:z0@127.0.0.1:1/none?connect_timeout=1")
	for _, args := range [][]string{nil, {"ddl"}, {"migrate", "check"}, {"migrate", "lint"}, {"migrate", "diff", "x"}} {
		if code, _, errs := do(t, env, []Interface{nilField{}}, args...); code != 1 || !strings.Contains(errs, `"nil_field"`) {
			t.Errorf("%v: exit %d, stderr %q", args, code, errs)
		}
	}
}

// ---- idle_timeout ----

// Every transaction z0 begins carries idle_in_transaction_session_timeout, local to it: 5 s, or what WithIdleInTransactionTimeout says. It
// reaches the transaction of a Do (the store's) and of a module's Serializable (read from the app of the context).
func TestWithIdleInTransactionTimeoutReachesEveryTransaction(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		opt  []Option
		want float64
	}{"the default": {nil, 5}, "an app's own": {[]Option{WithIdleInTransactionTimeout(2 * time.Second)}, 2}, "zero is the default": {[]Option{WithIdleInTransactionTimeout(0)}, 5}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			schemas := []Interface{Order{}}
			opts := allowAllSeed(schemas)
			cfg, err := pgxpool.ParseConfig(pgDB(t, schemas, opts...))
			if err != nil {
				t.Fatal(err)
			}
			pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			after(t, pool.Close)
			app, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), io.Discard, newConfig(append(append(opts, c.opt...), WithPool(pool))))
			if err != nil {
				t.Fatal(err)
			}
			after(t, app.Close)
			ctx := app.carry(context.Background())
			const q = `SELECT extract(epoch FROM current_setting('idle_in_transaction_session_timeout')::interval)::float8`
			var inSerializable, inDo float64
			if err := serializable(ctx, pool, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&inSerializable) }); err != nil {
				t.Fatal(err)
			}
			if err := Do(ctx, As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error { return tx.raw.QueryRow(ctx, q).Scan(&inDo) }); err != nil {
				t.Fatal(err)
			}
			if inSerializable != c.want || inDo != c.want {
				t.Errorf("idle bound in Serializable %vs and in Do %vs, want %vs", inSerializable, inDo, c.want)
			}
		})
	}
}

// ---- init_owner ----

// `<app> init --owner OWNER` is the owner declaration of the start with the one owner OWNER: core's tables in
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
	var opts []Option // do2 gives the app's own table (Alpha) as the seed; Rules concatenates, so it is not given twice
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
	if n := namesOf(t, u, "idp|alice-7"); n != coreTables(t) {
		t.Errorf("tables that let the owner in: %d, want core's %d", n, coreTables(t))
	}
	if n := countOf(t, u, `SELECT count(*) FROM decisions WHERE resource = 'session'`); n != 0 {
		t.Errorf("a table of session: %d", n)
	}
}

// With a lookup the set is the key of the owner (what init prints and z0_owner stores), and the tables let in the id its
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
	if n := namesOf(t, u, "3f2c0000-0000-4000-8000-000000000001"); n != coreTables(t) {
		t.Errorf("tables that let the owner in: %d, want core's %d", n, coreTables(t))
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
	if n := countOf(t, u, `SELECT (SELECT count(*) FROM decisions) + (SELECT count(*) FROM z0_owner)`); n != 0 {
		t.Errorf("written: %d decisions and owners", n)
	}
}

// init is the declaration of the start: the same owner a second time writes nothing, says so and exits 0.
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

// An init after a table of the three is in force is a hand-over, as a start with a new set is: core's tables name the owner,
// except the one the app's own table rules (here flow: the developer's table wins, put back in force from the app's seed).
func TestInitAfterATableIsInForceHandsOver(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	tbl, err := json.Marshal(tableOf("[" + allowRow + "]"))
	if err != nil {
		t.Fatal(err)
	}
	seed := FixtureTables([]byte(`[{"name":"approvals","resource":"flow","table":` + string(tbl) + `}]`))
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
	first, _, err := resourceOf(initSchemas[0])
	if err != nil {
		t.Fatal(err)
	}
	_, needy := plugHandler(Handler{Name: "writer", Needs: []Need{{first.Name, OpCreate}}})
	for name, c := range map[string]struct {
		args []string
		opts []Option
	}{
		"no owner":                    {[]string{"init"}, allowAllSeed(initSchemas)},
		"a blank owner":               {[]string{"init", "--owner", "  "}, allowAllSeed(initSchemas)},
		"an owner twice":              {[]string{"init", "--owner", "a", "b"}, allowAllSeed(initSchemas)},
		"a table that does not check": {[]string{"init", "--owner", "ann"}, seedTables(table{initSchemas[0], `[{"key":"k","when":{"field":"nothing","eq":1},"then":{"effect":"allow"}}]`})},
		"a Need of no table":          {[]string{"init", "--owner", "ann"}, []Option{needy}},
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

// ---- login_methods ----

// Plugin.LoginMethods gives the judge the methods a $request.amr cell may name: the union over the modules that declare, and a name that is not one
// word of at most 255 bytes is a setup error.
func TestWithLoginMethods(t *testing.T) {
	t.Parallel()
	var c config
	plugLoginMethods("pwd", "otp")(&c)
	plugLoginMethods("mfa")(&c)
	if c.decisionsErr != nil {
		t.Fatal(c.decisionsErr)
	}
	got := dec.New(nil, nil, c.decisions).App().LoginMethods
	if slices.Sort(got); !slices.Equal(got, []string{"mfa", "otp", "pwd"}) {
		t.Errorf("the judge's methods: %v", got)
	}
	for name, bad := range map[string]string{"empty": "", "two words": "mfa otp", "a tab": "mfa\t", "long": strings.Repeat("a", 256)} {
		var c config
		plugLoginMethods(bad)(&c)
		if err := c.check(nil); err == nil || !strings.Contains(err.Error(), "Plugin.LoginMethods") {
			t.Errorf("%s: %v", name, err)
		}
		if len(c.decisions.LoginMethods) != 0 {
			t.Errorf("%s: kept %v", name, c.decisions.LoginMethods)
		}
	}
}

// ---- migrate_down ----

// TestMigrateDownWritesTheWayBack runs the command over the directory two diffs made: the undo of the second (a table back) is written;
// the undo of both drops tables, so it is exit 1 and writes nothing until -allow-destructive.
func TestMigrateDownWritesTheWayBack(t *testing.T) {
	t.Parallel()
	dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	g := envOf("Z0_DEV_DATABASE_URL", dev)
	if code, _, errs := do(t, g, []Interface{Order{}, Product{}}, "migrate", "diff", "-dir", dir, "a_create"); code != 0 {
		t.Fatalf("diff: %d %s", code, errs)
	}
	one := []Interface{Order{}}
	if code, _, errs := do(t, g, one, "migrate", "diff", "-dir", dir, "b_drop"); code != 0 {
		t.Fatalf("diff drop: %d %s", code, errs)
	}
	code, out, errs := do(t, g, one, "migrate", "down", "-dir", dir, "back")
	if code != 0 || !strings.HasSuffix(strings.TrimSpace(out), "_back.down.sql") || !strings.Contains(readSQL(t, filepath.Join(dir, "down"))[filepath.Base(strings.TrimSpace(out))], "CREATE TABLE") {
		t.Fatalf("down: %d %q %s", code, out, errs)
	}
	code, out, errs = do(t, g, one, "migrate", "down", "-dir", dir, "-n", "2", "both")
	if code != 1 || out != "" || !strings.Contains(errs, "DS102") {
		t.Errorf("down of both: %d %q %s", code, out, errs)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "down", "*_both.down.sql")); len(files) != 0 {
		t.Errorf("a refused undo wrote %v", files)
	}
	code, out, errs = do(t, g, one, "migrate", "down", "-dir", dir, "-n", "2", "-allow-destructive", "both")
	if code != 0 {
		t.Fatalf("down of both, allowed: %d %q %s", code, out, errs)
	}
	b, err := os.ReadFile(strings.TrimSpace(out))
	if err != nil || !strings.Contains(string(b), "-- DESTRUCTIVE: DS102") {
		t.Errorf("the file: %v\n%s", err, b)
	}
	// every app has the flow handler, so the first file holds the view of the outbox: the undo drops it before the table it reads
	if v, tbl := strings.Index(string(b), "DROP VIEW IF EXISTS outbox_messages"), strings.Index(string(b), `DROP TABLE "z0_outbox"`); v < 0 || tbl < v {
		t.Errorf("the undo of the first file does not drop the view before the outbox:\n%s", b)
	}
	for _, n := range []string{"0", "-1", "3"} { // a real directory, so the exit 2 is the -n
		if code, _, errs := do(t, g, one, "migrate", "down", "-dir", dir, "-n", n, "x"); code != 2 {
			t.Errorf("-n %s: %d %s", n, code, errs)
		}
	}
	if code, _, errs := do(t, g, one, "migrate", "check", "-dir", dir); code != 0 {
		t.Errorf("check after down: %d %s", code, errs)
	}
}

// ---- migrate_flags ----

// TestTheMigrateDirIsZ0MigrationsFromTheWorkingDirectory fixes the meaning of -dir alone: its default is z0/migrations, taken
// from the working directory, and the four migrate subcommands take it and no other command does.
//
//testhygiene:serial t.Chdir: the working directory is the process's
func TestTheMigrateDirIsZ0MigrationsFromTheWorkingDirectory(t *testing.T) {
	schemas := []Interface{Order{}}
	if code, _, errs := do(t, envOf(), schemas, "nope"); code != 2 || !strings.Contains(errs, "-dir (default z0/migrations)") {
		t.Errorf("the usage: %d %q", code, errs)
	}
	work := func(name string) string { // a working directory with a z0/migrations of one file
		root := t.TempDir()
		dir := filepath.Join(root, "z0", "migrations")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "20260101000000_"+name+".sql"), []byte("SELECT 1;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	a, b := work("a"), work("b")
	t.Chdir(a)
	if code, out, errs := do(t, envOf(), schemas, "migrate", "hash"); code != 0 || strings.TrimSpace(out) != "atlas.sum: written" {
		t.Fatalf("hash with no -dir: %d %q %s", code, out, errs)
	}
	sum := filepath.Join("z0", "migrations", "atlas.sum")
	if _, err := os.Stat(sum); err != nil {
		t.Errorf("the default directory is not z0/migrations of the working directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b, sum)); err == nil {
		t.Error("hash wrote in another working directory")
	}
	t.Chdir(b) // relative to the working directory, not to where the process began
	if code, _, errs := do(t, envOf(), schemas, "migrate", "hash"); code != 0 {
		t.Fatalf("hash in another directory: %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(b, sum)); err != nil {
		t.Errorf("hash did not write in the working directory: %v", err)
	}
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := do(t, envOf(), schemas, "migrate", "hash", "-dir", other); code != 0 {
		t.Fatalf("hash -dir: %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(other, "atlas.sum")); err != nil {
		t.Errorf("-dir was not used: %v", err)
	}

	// the four subcommands parse -dir (the refusal that follows is the missing scratch database, not a usage error); no other command does
	for _, args := range [][]string{{"migrate", "diff", "-dir", other, "x"}, {"migrate", "lint", "-dir", other}, {"migrate", "check", "-dir", other}} {
		if code, _, errs := do(t, envOf(), schemas, args...); code != 2 || strings.Contains(errs, "usage:") || !strings.Contains(errs, "Z0_DEV_DATABASE_URL") {
			t.Errorf("%v: %d %q, want the refusal of the missing scratch database", args, code, errs)
		}
	}
	for _, args := range [][]string{{"serve", "-dir", other}, {"ddl", "-dir", other}, {"mcp", "-dir", other}} {
		if code, _, errs := do(t, envOf(), schemas, args...); code != 2 || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: %d %q, want a usage error: only migrate takes -dir", args, code, errs)
		}
	}
}

// TestTheScratchDatabaseIsZ0DevDatabaseURLAlone: migrate diff, lint and check read Z0_DEV_DATABASE_URL and no other variable
// (never DATABASE_URL: they wipe the database); without it they exit 2 with a message that names it. hash needs none.
func TestTheScratchDatabaseIsZ0DevDatabaseURLAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := envOf("DATABASE_URL", "postgres://prod.invalid/app", "Z0_TEST_PG", "postgres://prod.invalid/app")
	for _, args := range [][]string{{"migrate", "diff", "-dir", dir, "x"}, {"migrate", "lint", "-dir", dir}, {"migrate", "check", "-dir", dir}} {
		code, out, errs := do(t, env, []Interface{Order{}}, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "Z0_DEV_DATABASE_URL is not set") || !strings.Contains(errs, "never DATABASE_URL") {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
	if code, _, errs := do(t, env, []Interface{Order{}}, "migrate", "hash", "-dir", dir); code != 0 {
		t.Errorf("hash needs no database: %d %s", code, errs)
	}
}

// ---- run ----

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// scratch is pgtest.Scratch: a database of its own, dropped with the test; it returns its URL.
func scratch(t testing.TB) string { return pgtest.Scratch(t, "") }

// fromDDL is pgtest.FromDDL: a database of the pool with what the statements ddl make, reset when the test ends (a test that changes
// the schema calls pgtest.Own first).
func fromDDL(t testing.TB, ddl ...string) string { return pgtest.FromDDL(t, ddl...) }

// scratchWith is scratch with options of CREATE DATABASE.
func scratchWith(t *testing.T, options string) string { return pgtest.Scratch(t, options) }

func exec(t testing.TB, dbURL string, stmts ...string) {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	for _, s := range stmts {
		if _, err := c.Exec(ctx, s); err != nil {
			t.Fatalf("%.60s: %v", s, err)
		}
	}
}

func envOf(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

// do runs a command that ends by itself.
func do(t *testing.T, getenv func(string) string, schemas []Interface, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var seed []Option
	if len(args) == 0 || args[0] == "serve" || args[0] == "mcp" { // a command that serves has the tables of its resources; ddl and migrate print the schema alone
		seed = allowAllSeed(schemas)
	}
	code = run(ctx, args, getenv, nil, &o, &e, schemas, seed...)
	return code, o.String(), e.String()
}

// app is a running serve.
type app struct {
	base   string
	stderr *syncBuffer
	cancel context.CancelFunc
	done   chan int
}

func start(t *testing.T, getenv func(string) string, schemas []Interface, opts ...Option) *app {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{stderr: &e, cancel: cancel, done: make(chan int, 1)}
	g := func(k string) string {
		if k == "PORT" {
			return "0"
		}
		return getenv(k)
	}
	go func() { a.done <- run(ctx, nil, g, nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...) }()
	t.Cleanup(func() { cancel() })
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s := o.String(); strings.Contains(s, "serving on") {
			a.base = "http://127.0.0.1:" + s[strings.LastIndex(s, ":")+1:]
			a.base = strings.TrimSpace(a.base)
			return a
		}
		select {
		case code := <-a.done:
			t.Fatalf("serve ended with %d: %s", code, e.String())
		default:
		}
	}
	t.Fatalf("serve did not start: %s", e.String())
	return nil
}

func (a *app) stop(t *testing.T) int {
	t.Helper()
	a.cancel()
	select {
	case code := <-a.done:
		return code
	case <-time.After(pgtest.Patience):
		t.Fatal("serve did not end")
		return -1
	}
}

func (a *app) post(t *testing.T, path, body string) int {
	t.Helper()
	r, err := http.Post(a.base+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	return r.StatusCode
}

// applied is a scratch database with the tables of the DDL that ddl printed.
func applied(t *testing.T) string {
	t.Helper()
	return fromDDL(t, seededDDL(t, []Interface{Order{}}))
}

func TestServeRefusesAnEmptyDatabaseAndSaysWhatToDo(t *testing.T) {
	t.Parallel()
	code, out, errs := do(t, envOf("DATABASE_URL", scratch(t)), []Interface{Order{}})
	if code != 1 || out != "" {
		t.Fatalf("%d %q", code, out)
	}
	for _, want := range []string{`table "orders" is missing`, "ddl", "migrate diff"} {
		if !strings.Contains(errs, want) {
			t.Errorf("no %q in\n%s", want, errs)
		}
	}
}

func TestServeOnTheTablesOfTheDDL(t *testing.T) {
	t.Parallel()
	a := start(t, envOf("DATABASE_URL", applied(t)), []Interface{Order{}})
	if c := a.post(t, "/orders", `{"number":"A1"}`); c != 201 {
		t.Errorf("POST: %d", c)
	}
	r, err := http.Get(a.base + "/orders")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(string(b), `"A1"`) {
		t.Errorf("GET: %d %s", r.StatusCode, b)
	}
	if c := a.stop(t); c != 0 {
		t.Errorf("exit %d: %s", c, a.stderr)
	}
}

func TestAnExtraColumnWarnsAndServes(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes the schema, as each of the drift tests below
	u := applied(t)
	exec(t, u, `ALTER TABLE orders ADD COLUMN extra int`, `DROP INDEX orders_paid_created_at_id_idx`)
	a := start(t, envOf("DATABASE_URL", u), []Interface{Order{}})
	for _, want := range []string{"warning", `column "extra"`, `index "orders_paid_created_at_id_idx"`} {
		if !strings.Contains(a.stderr.String(), want) {
			t.Errorf("no %q in\n%s", want, a.stderr)
		}
	}
	if c := a.post(t, "/orders", `{"number":"A1"}`); c != 201 {
		t.Errorf("POST: %d", c)
	}
}

func TestAChangedTypeBlocksUnlessTheCheckIsWarn(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := applied(t)
	exec(t, u, `ALTER TABLE orders ALTER COLUMN total TYPE text`)
	code, _, errs := do(t, envOf("DATABASE_URL", u), []Interface{Order{}})
	if code != 1 || !strings.Contains(errs, `column "total" of table "orders" differs: the type is text`) || !strings.Contains(errs, "migrate diff") {
		t.Fatalf("%d %s", code, errs)
	}
	a := start(t, envOf("DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"), []Interface{Order{}})
	if !strings.Contains(a.stderr.String(), "warning: column \"total\"") {
		t.Errorf("the difference is not a warning:\n%s", a.stderr)
	}
}

func TestDriftBlocks(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	for _, c := range []struct {
		name string
		sql  []string
		want string
	}{
		{"a removed field whose column refuses null", []string{`ALTER TABLE orders ADD COLUMN gone text NOT NULL DEFAULT ''`, `ALTER TABLE orders ALTER COLUMN gone DROP DEFAULT`}, `column "gone" of table "orders" is not declared and is NOT NULL without a default`},
		{"a required field with a null in it", []string{`ALTER TABLE orders ALTER COLUMN number DROP NOT NULL`, `INSERT INTO orders (id, version, created_at, updated_at) VALUES (gen_random_uuid(), 1, now(), now())`}, `column "number" of table "orders" holds nulls`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			u := applied(t)
			exec(t, u, c.sql...)
			code, _, errs := do(t, envOf("DATABASE_URL", u), []Interface{Order{}})
			if code != 1 || !strings.Contains(errs, c.want) {
				t.Fatalf("%d %s", code, errs)
			}
			a := start(t, envOf("DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"), []Interface{Order{}})
			if !strings.Contains(a.stderr.String(), "warning: ") {
				t.Errorf("not a warning:\n%s", a.stderr)
			}
		})
	}
}

// A NOT NULL column that fills itself is not a reason to stop: every create works.
func TestAColumnThatFillsItselfWarnsOnly(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	for _, c := range []struct{ name, sql string }{
		{"identity", `ADD COLUMN seq bigint GENERATED ALWAYS AS IDENTITY`},
		{"serial", `ADD COLUMN ser bigserial`},
		{"generated", `ADD COLUMN gen text GENERATED ALWAYS AS (id::text) STORED NOT NULL`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			u := applied(t)
			exec(t, u, `ALTER TABLE orders `+c.sql)
			a := start(t, envOf("DATABASE_URL", u), []Interface{Order{}})
			if errs := a.stderr.String(); !strings.Contains(errs, "warning: ") || !strings.Contains(errs, "is not declared") || strings.Contains(errs, "NOT NULL without a default") {
				t.Errorf("not a warning only:\n%s", errs)
			}
		})
	}
}

type Sku struct{ Schema }

func (Sku) Fields() []Field { return []Field{String("code").MaxLen(50).Unique()} }

// A missing unique index blocks the start even with Z0_SCHEMA_CHECK=warn.
func TestAMissingUniqueIndexBlocksEvenWhenTheCheckIsWarn(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	_, ddl, _ := do(t, envOf(), []Interface{Sku{}}, "ddl")
	exec(t, u, ddl)
	exec(t, u, `DROP INDEX skus_code_key`)
	for _, env := range [][]string{{"DATABASE_URL", u}, {"DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"}} {
		code, _, errs := do(t, envOf(env...), []Interface{Sku{}})
		if code != 1 || !strings.Contains(errs, `unique index "skus_code_key" of table "skus" is missing`) {
			t.Errorf("%v: %d %s", env, code, errs)
		}
	}
}

// A unique index is found by its columns and its predicate: a renamed one starts the app, a not partial one blocks even with warn.
func TestARenamedUniqueIndexStartsTheAppAndANotPartialOneBlocks(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, []Interface{Sku{}}), `ALTER INDEX skus_code_key RENAME TO skus_code_unique`)
	a := start(t, envOf("DATABASE_URL", u), []Interface{Sku{}})
	if errs := a.stderr.String(); strings.Contains(errs, "skus_code") {
		t.Errorf("a renamed index is a difference:\n%s", errs)
	}
	exec(t, u, `DROP INDEX skus_code_unique`, `CREATE UNIQUE INDEX skus_code_unique ON skus (code)`)
	for _, env := range [][]string{{"DATABASE_URL", u}, {"DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"}} {
		code, _, errs := do(t, envOf(env...), []Interface{Sku{}})
		if code != 1 || !strings.Contains(errs, `unique index "skus_code_key" of table "skus" is missing`) {
			t.Errorf("%v: %d %s", env, code, errs)
		}
	}
}

// The store writes its SQL with no schema, so the start check must read the table the store will use: a table of the same name
// in a schema earlier in the search_path, or no "public" in it, is refused, with warn too, and the schema is named.
func TestASearchPathThatHidesATableIsRefused(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, []Interface{Sku{}}), `CREATE SCHEMA decoy`, `CREATE TABLE decoy.skus (LIKE public.skus INCLUDING ALL)`, `CREATE SCHEMA elsewhere`)
	with := func(path string) string {
		return u + map[bool]string{true: "&", false: "?"}[strings.Contains(u, "?")] + "search_path=" + path
	}
	if a := start(t, envOf("DATABASE_URL", with("public,decoy")), []Interface{Sku{}}); strings.Contains(a.stderr.String(), "search_path") {
		t.Errorf("public first is the rule:\n%s", a.stderr)
	}
	for path, want := range map[string]string{
		"decoy,public": `table "skus" resolves to the schema "decoy"`,
		"elsewhere":    `table "skus" is not on the search_path`,
	} {
		for _, env := range [][]string{{"DATABASE_URL", with(path)}, {"DATABASE_URL", with(path), "Z0_SCHEMA_CHECK", "warn"}} {
			code, _, errs := do(t, envOf(append(env, "Z0_LISTEN", "127.0.0.1:0")...), []Interface{Sku{}}) // a free port: no other reason to exit 1
			if code != 1 || !strings.Contains(errs, "the database does not match the declarations") || !strings.Contains(errs, want) {
				t.Errorf("%s %v: %d %s", path, env, code, errs)
			}
		}
	}
}

func TestADatabaseThatIsNotUTF8IsRefusedUnlessTheCheckIsWarn(t *testing.T) {
	t.Parallel()
	u := scratchWith(t, "WITH ENCODING 'LATIN1' TEMPLATE template0 LC_COLLATE 'C' LC_CTYPE 'C'")
	code, _, errs := do(t, envOf("DATABASE_URL", u), []Interface{Order{}})
	if code != 1 || !strings.Contains(errs, "the database encoding is LATIN1, z0 needs UTF8") || strings.Contains(errs, "z0: warning: the database encoding") {
		t.Fatalf("%d %s", code, errs)
	}
	// the tables are missing too, so the start still fails later; what matters is that the encoding is a warning
	_, _, errs = do(t, envOf("DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"), []Interface{Order{}})
	if !strings.Contains(errs, "z0: warning: the database encoding is LATIN1") || strings.Contains(errs, "does not match the declarations") {
		t.Errorf("not a warning:\n%s", errs)
	}
}

func TestDDLPrintsTheDDLAndNothingElse(t *testing.T) {
	t.Parallel()
	code, out, errs := do(t, envOf(), []Interface{Order{}}, "ddl")
	// the app's DDL is its resources' (testdata/order.sql, TestDDLGolden) with core's outbox and owner tables among them
	const golden = "testdata/order_app.sql"
	if *update && code == 0 {
		if err := os.WriteFile(golden, []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || out != string(want) || errs != "" {
		t.Errorf("%d, stderr %q, stdout equal to the golden: %t", code, errs, out == string(want))
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"nope"}, {"serve", "extra"}, {"serve", "-bogus"}, {"ddl", "x"}, {"migrate"}, {"migrate", "up"}, {"migrate", "diff"}, {"migrate", "check", "x"}, {"migrate", "lint", "-bogus"}, {"migrate", "hash", "-bogus"}, {"migrate", "hash", "x"}} {
		code, out, errs := do(t, envOf(), []Interface{Order{}}, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
}

type Product struct{ Schema }

func (Product) Fields() []Field { return []Field{String("sku").MaxLen(100).Unique()} }

// The names sort the files that one second would give the same version.
func TestMigrateDiffThenCheckThenLint(t *testing.T) {
	t.Parallel()
	dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	g := envOf("Z0_DEV_DATABASE_URL", dev)
	both := []Interface{Order{}, Product{}}
	if code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir); code != 1 {
		t.Errorf("check before any migration: %d %s", code, errs)
	}
	code, out, errs := do(t, g, both, "migrate", "diff", "-dir", dir, "a_create")
	if code != 0 || !strings.Contains(out, "a_create.sql") {
		t.Fatalf("diff: %d %q %s", code, out, errs)
	}
	if _, err := os.Stat(strings.TrimSpace(out)); err != nil {
		t.Errorf("the file it names: %v", err)
	}
	if code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir); code != 0 {
		t.Errorf("check after diff: %d %s", code, errs)
	}
	if code, out, _ := do(t, g, both, "migrate", "diff", "-dir", dir, "again"); code != 0 || strings.TrimSpace(out) != "no changes" {
		t.Errorf("diff again: %d %q", code, out)
	}
	if code, out, _ := do(t, g, both, "migrate", "lint", "-dir", dir); code != 0 || out != "z0: lint does not read a DO block or a function body.\n" {
		t.Errorf("lint of the first file: %d %q", code, out)
	}
	// the declarations lose a resource: check fails, and the migration that drops its table is destructive
	one := []Interface{Order{}}
	if code, _, _ := do(t, g, one, "migrate", "check", "-dir", dir); code != 1 {
		t.Errorf("check after a change of the declarations: %d", code)
	}
	if code, _, errs := do(t, g, one, "migrate", "diff", "-dir", dir, "b_drop"); code != 0 {
		t.Fatalf("diff drop: %d %s", code, errs)
	}
	code, out, errs = do(t, g, one, "migrate", "lint", "-dir", dir)
	if code != 1 || !strings.Contains(out, "b_drop.sql:") || !strings.Contains(out, "DS102") {
		t.Errorf("lint of a destructive file: %d %q %s", code, out, errs)
	}
	// a file that writes a rule beside it, applied long ago: both name it and end with the way out, lint says that it looked at nothing else, and the way out is one
	hand := filepath.Join(dir, "99990101000000_rename.sql")
	const statement = "UPDATE decisions SET resource = 'new' WHERE resource = 'old';\n"
	for text, want := range map[string]int{"-- renamed\n" + statement: 1, "-- renamed\n": 0} {
		if err := os.WriteFile(hand, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, _, errs := do(t, g, one, "migrate", "hash", "-dir", dir); code != 0 {
			t.Fatalf("hash: %d %s", code, errs)
		}
		code, _, errs := do(t, g, one, "migrate", "check", "-dir", dir)
		if code != want || strings.Contains(errs, "take the statements out of it and run `migrate hash`") != (want == 1) {
			t.Errorf("check of %q: %d %s", text, code, errs)
		}
		code, out, errs = do(t, g, one, "migrate", "lint", "-dir", dir)
		if code != 1 || strings.Contains(out, "DS102") == (want == 1) || strings.Contains(out, "99990101000000_rename.sql:2 Z0101 UPDATE on decisions") != (want == 1) ||
			strings.Contains(errs, "take the statements out of it and run `migrate hash`") != (want == 1) || strings.Contains(errs, "Nothing else was looked at") != (want == 1) {
			t.Errorf("lint of %q: %d %q %q", text, code, out, errs)
		}
	}
}

// migrate lint -n N judges the last N migrations and says nothing of what was applied before them; without -n it judges all.
func TestMigrateLintOfTheLastMigrations(t *testing.T) {
	t.Parallel()
	dir, g := filepath.Join(t.TempDir(), "migrations"), envOf("Z0_DEV_DATABASE_URL", scratch(t))
	for _, m := range []struct {
		name    string
		schemas []Interface
	}{{"a_create", []Interface{Order{}, Product{}}}, {"b_drop", []Interface{Order{}}}, {"c_again", []Interface{Order{}, Product{}}}} {
		if code, _, errs := do(t, g, m.schemas, "migrate", "diff", "-dir", dir, m.name); code != 0 {
			t.Fatalf("diff %s: %d %s", m.name, code, errs)
		}
	}
	for n, want := range map[string]int{"": 1, "0": 0, "1": 0, "2": 1, "3": 1, "9": 1} {
		args := []string{"migrate", "lint", "-dir", dir}
		if n != "" {
			args = append(args, "-n", n)
		}
		code, out, errs := do(t, g, []Interface{Order{}, Product{}}, args...)
		if code != want || strings.Contains(out, "b_drop.sql:") != (want == 1) || errs != "" {
			t.Errorf("lint -n %q: exit %d, want %d: %q %q", n, code, want, out, errs)
		}
	}
}

// A hand-written file (what Atlas cannot write: an extension, a trigger, a policy) fails check until hash blesses the directory;
// hash writes atlas.sum alone, and diff after it writes only what the declarations still lack.
// readSQL maps the name of each .sql file of dir to its content.
func readSQL(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no .sql file in %s (%v)", dir, err)
	}
	m := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m[filepath.Base(f)] = string(b)
	}
	return m
}

func TestMigrateHashBlessesAHandWrittenFile(t *testing.T) {
	t.Parallel()
	dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	g := envOf("Z0_DEV_DATABASE_URL", dev)
	both := []Interface{Order{}, Product{}}
	if code, _, errs := do(t, g, both, "migrate", "diff", "-dir", dir, "a_create"); code != 0 {
		t.Fatalf("diff: %d %s", code, errs)
	}
	hand := "-- an extension and a policy of the team\nCREATE EXTENSION IF NOT EXISTS pg_trgm;\nALTER TABLE orders ENABLE ROW LEVEL SECURITY;\n"
	p := filepath.Join(dir, "99990101000000_hand.sql")
	if err := os.WriteFile(p, []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir)
	if code != 1 || !strings.Contains(errs, "checksum") {
		t.Fatalf("check with a hand file: %d %s", code, errs)
	}
	sqlBefore := readSQL(t, dir)
	code, out, errs := do(t, g, both, "migrate", "hash", "-dir", dir)
	if code != 0 || strings.TrimSpace(out) != "atlas.sum: written" {
		t.Fatalf("hash: %d %q %s", code, out, errs)
	}
	if got := readSQL(t, dir); !maps.Equal(got, sqlBefore) || got[filepath.Base(p)] != hand {
		t.Errorf("hash changed a SQL file:\n%q\nwas\n%q", got, sqlBefore)
	}
	if code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir); code != 0 {
		t.Errorf("check after hash: %d %s", code, errs)
	}
	// the declarations change: diff writes only the difference, over the hand file's effect
	one := []Interface{Order{}}
	if code, out, errs := do(t, g, one, "migrate", "diff", "-dir", dir, "b_drop"); code != 0 || !strings.Contains(out, "b_drop.sql") {
		t.Errorf("diff after hash: %d %q %s", code, out, errs)
	}
	if code, out, errs := do(t, g, one, "migrate", "hash", "-dir", filepath.Join(dir, "missing")); code != 1 || out != "" || errs == "" {
		t.Errorf("hash of a directory that is not there: %d %q %q", code, out, errs)
	}
}

func TestMigrateNeedsTheDevelopmentDatabase(t *testing.T) {
	t.Parallel()
	code, _, errs := do(t, envOf("DATABASE_URL", "postgres://x"), []Interface{Order{}}, "migrate", "check", "-dir", t.TempDir())
	if code != 2 || !strings.Contains(errs, "Z0_DEV_DATABASE_URL") {
		t.Errorf("%d %s", code, errs)
	}
}

// A request that is half read when the signal comes is answered before the program ends. The handler says it is reading the
// body by answering 100 Continue, and the end of the shutdown begun is seen when the listener refuses a connection.
func TestAShutdownAnswersTheRequestInFlight(t *testing.T) {
	t.Parallel()
	a := start(t, pgEnv(t, []Interface{Order{}}), []Interface{Order{}})
	conn, err := net.Dial("tcp", strings.TrimPrefix(a.base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	body := `{"number":"A1"}`
	_, _ = fmt.Fprintf(conn, "POST /orders HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", len(body))
	reader := bufio.NewReader(conn)
	if c, err := http.ReadResponse(reader, nil); err != nil || c.StatusCode != 100 {
		t.Fatalf("the handler did not ask for the body: %v %v", c, err)
	}
	_, _ = io.WriteString(conn, body[:5])
	a.cancel()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(10 * time.Millisecond) {
		c, err := net.Dial("tcp", strings.TrimPrefix(a.base, "http://"))
		if err != nil {
			break
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the listener did not close")
		}
	}
	select {
	case code := <-a.done:
		t.Fatalf("the program ended with %d with a request in flight", code)
	default:
	}
	_, _ = io.WriteString(conn, body[5:])
	r, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 201 {
		t.Errorf("the request in flight: %d", r.StatusCode)
	}
	select {
	case code := <-a.done:
		if code != 0 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("the program did not end")
	}
}

// The root links the explorer and the OpenAPI document; a browser (Accept: text/html) is sent to the explorer, a client that
// names z0 Hypermedia is not, and without the explorer nothing is linked or redirected.
func TestTheRootLinksTheExplorerAndOpenAPIAndSendsABrowserToTheExplorer(t *testing.T) {
	t.Parallel()
	get := func(a *app, accept string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", a.base+"/", nil)
		req.Header.Set("Accept", accept)
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		b, _ := io.ReadAll(r.Body)
		return r, string(b)
	}
	const browser = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	a := start(t, pgEnv(t, []Interface{Order{}}), []Interface{Order{}})
	if r, _ := get(a, browser); r.StatusCode != 303 || r.Header.Get("Location") != "/_explorer" {
		t.Errorf("a browser: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	if r, _ := get(a, "application/json, text/html;q=0.1"); r.StatusCode != 406 {
		t.Errorf("a client that prefers JSON to HTML: %d", r.StatusCode)
	}
	r, body := get(a, "application/vnd.z0+json")
	if r.StatusCode != 200 || !strings.Contains(body, `"service-doc":{"href":"/_explorer"}`) || !strings.Contains(body, `"service-desc":{"href":"/openapi.json"}`) {
		t.Errorf("the entry: %d %s", r.StatusCode, body)
	}
	if r, _ := get(a, "text/html,application/vnd.z0+json"); r.StatusCode != 200 {
		t.Errorf("a client that names z0 Hypermedia: %d", r.StatusCode)
	}
	b := start(t, pgEnv(t, []Interface{Order{}}), []Interface{Order{}}, WithoutExplorer())
	if r, body := get(b, browser); r.StatusCode != 200 || strings.Contains(body, "explorer") {
		t.Errorf("without the explorer: %d %s", r.StatusCode, body)
	}
}

// The start prints one line for each timeout of the role that is 0, with the statement that bounds it, and nothing once all three are bounded.
func TestUnboundedTimeoutsOfTheRoleAreWarnedAboutAtStart(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	_, ddl, _ := do(t, envOf(), []Interface{Sku{}}, "ddl")
	exec(t, u, ddl)
	pu, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	role, db := pu.User.Username(), strings.TrimPrefix(pu.Path, "/")
	start := func() string {
		rs, err := resources([]Interface{Sku{}})
		if err != nil {
			t.Fatal(err)
		}
		var e syncBuffer
		a, err := newApp(context.Background(), rs, envOf("DATABASE_URL", u), &e, newConfig(nil))
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		return e.String()
	}
	errs := start()
	for _, name := range []string{"statement_timeout", "idle_in_transaction_session_timeout", "lock_timeout"} {
		want := fmt.Sprintf(`z0: warning: %s is 0 (unbounded): ALTER ROLE "%s" IN DATABASE "%s" SET %s = '30s'`, name, role, db, name)
		if !strings.Contains(errs, want) {
			t.Errorf("no line %q in\n%s", want, errs)
		}
	}
	exec(t, u, fmt.Sprintf(`ALTER DATABASE "%s" SET statement_timeout = '30s'`, db))
	if errs = start(); strings.Contains(errs, "statement_timeout is 0") || !strings.Contains(errs, "lock_timeout is 0") {
		t.Errorf("one bounded, two not:\n%s", errs)
	}
	exec(t, u, fmt.Sprintf(`ALTER DATABASE "%s" SET idle_in_transaction_session_timeout = '1min'`, db), fmt.Sprintf(`ALTER DATABASE "%s" SET lock_timeout = '5s'`, db))
	if errs = start(); strings.Contains(errs, "timeout is 0") {
		t.Errorf("all bounded, still a warning:\n%s", errs)
	}
}

// ---- serve ----

// listening starts listen with h and returns the address and what listen returns; a request has read to arrive.
func listening(t *testing.T, ctx context.Context, h http.Handler, read time.Duration) (string, <-chan int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() { code <- listen(ctx, h, ln, read, io.Discard, io.Discard) }()
	return ln.Addr().String(), code
}

// An open /mcp request does not hold up the end of the server.
func TestShutdownWithStream(t *testing.T) {
	t.Parallel()
	open := make(chan struct{})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	addr, code := listening(t, ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		close(open)
		<-r.Context().Done() // a stream, until the client or the server ends it
	}), readTimeout)
	resp, err := http.Get("http://" + addr + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	<-open
	start := time.Now()
	stop()
	select {
	case c := <-code:
		if c != 0 || time.Since(start) > 2*time.Second*raceScale { // a server that waited for the stream would wait for Patience
			t.Errorf("exit %d after %v with a stream open, want 0 within %v", c, time.Since(start), 2*time.Second*raceScale)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("the server did not end with a stream open")
	}
}

// A body that drips a byte every 0.3 s is cut by a read timeout of 2 s.
func TestASlowBodyIsCut(t *testing.T) {
	t.Parallel()
	read := make(chan error, 1)
	addr, _ := listening(t, t.Context(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		read <- err
	}), 2*time.Second)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	_, _ = fmt.Fprint(conn, "POST /orders HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n")
	go func() {
		for range 100 {
			if _, err := conn.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(300 * time.Millisecond)
		}
	}()
	select {
	case err := <-read:
		if bound := 2*time.Second + time.Second*raceScale; err == nil || time.Since(start) > bound { // the whole body drips for 30 s
			t.Errorf("the body ended with %v after %v, want an error by %v", err, time.Since(start), bound)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("a body dripped a byte per 0.3 s was not cut")
	}
}

// The grace of a shutdown outlasts a request at its limit, or the exit is 1 for a request that was about to end.
func TestShutdownGraceOutlastsARequest(t *testing.T) {
	t.Parallel()
	if shutdownGrace <= requestTimeout {
		t.Errorf("shutdownGrace %v must be longer than requestTimeout %v", shutdownGrace, requestTimeout)
	}
}

// deadlineRecorder remembers the write deadline a handler sets through http.ResponseController.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
}

func (r *deadlineRecorder) SetWriteDeadline(t time.Time) error { r.writeDeadline = t; return nil }

// A request has the deadline of requestTimeout in its context (the App's: New sets it, ServeHTTP gives it), a write deadline unless it
// is /mcp.
func TestLimitsOfARequest(t *testing.T) {
	t.Parallel()
	var deadline time.Time
	var ok bool
	app, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { deadline, ok = r.Context().Deadline() })
	h := limits(app, context.Background())
	for _, path := range []string{"/orders", "/mcp"} {
		deadline, ok = time.Time{}, false
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if !ok || time.Until(deadline) > requestTimeout || time.Until(deadline) < requestTimeout-time.Second {
			t.Errorf("%s: deadline %v (set: %v), want about %v from now", path, deadline, ok, requestTimeout)
		}
		if rec.writeDeadline.IsZero() != (path == "/mcp") {
			t.Errorf("%s: write deadline %v", path, rec.writeDeadline)
		}
	}
}

// An App mounted in another server (New, no Run) ends a request that waits on its context after the timeout.
func TestAnAppEndsARequestAfterItsTimeout(t *testing.T) {
	t.Parallel()
	app := &App{timeout: 50 * time.Millisecond, h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		http.Error(w, r.Context().Err().Error(), http.StatusGatewayTimeout)
	})}
	start := time.Now()
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/orders", nil))
	if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "deadline exceeded") || time.Since(start) > 5*time.Second*raceScale {
		t.Errorf("%d %q after %v", rec.Code, rec.Body, time.Since(start))
	}
}

// The purge forgets the keys older than its age and keeps the others.
func TestPurgeKeysTick(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
	now := time.Now()
	save := func(key string, at time.Time) {
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			return tx.SaveKey(model.KeyRecord{Key: key, Value: []byte("{}"), At: at, Fingerprint: []byte("f")}, at.Add(-time.Hour))
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("old", now.Add(-25*time.Hour))
	save("new", now.Add(-time.Hour))
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go purgeKeys(ctx, s, nil, 10*time.Millisecond, nil, io.Discard, func(context.Context) {})
	has := func(key string) (found bool) {
		_ = s.View(ctx, func(tx model.Tx) (err error) { _, found, err = tx.LoadKey("", key, now.Add(-48*time.Hour)); return })
		return
	}
	for deadline := time.Now().Add(pgtest.Patience); has("old"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the day-old key was not purged")
		}
	}
	if !has("new") {
		t.Error("a key of an hour ago was purged")
	}
}

// ---- signal ----

// docs/stability.md: SIGINT and SIGTERM make Run drain and exit 0. The test starts its own binary as the app (Run reads the process
// signals, so a context that is cancelled would not prove it) and sends each signal once "serving on" is on stdout.
func TestASignalDrainsAndExitsZero(t *testing.T) {
	t.Parallel()
	if slices.Contains(os.Environ(), "SIGNAL_CHILD=1") {
		os.Args = os.Args[:1] // the test flags are no command
		Run([]Interface{Sku{}})
		return
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM} {
		cmd := osexec.Command(os.Args[0], "-test.run=^TestASignalDrainsAndExitsZero$")
		cmd.Env = append(os.Environ(), "SIGNAL_CHILD=1", "PORT=0", "DATABASE_URL="+pgDB(t, []Interface{Sku{}}, allowAllSeed([]Interface{Sku{}})...), "Z0_LISTEN=")
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		up := make(chan bool, 1)
		go func() {
			for sc := bufio.NewScanner(out); sc.Scan(); {
				if strings.Contains(sc.Text(), "serving on") {
					up <- true
				}
			}
		}()
		select {
		case <-up:
		case <-time.After(pgtest.Patience):
			_ = cmd.Process.Kill()
			t.Fatalf("%v: the app did not start", sig)
		}
		_ = cmd.Process.Signal(sig)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%v: the app ended with %v, want exit 0", sig, err)
			}
		case <-time.After(pgtest.Patience):
			_ = cmd.Process.Kill()
			t.Errorf("%v: the app did not end", sig)
		}
	}
}

// The purge forgets a key only when it can no longer be replayed: the life of a key is rest.KeyTTL for both, and docs/stability.md
// promises at least 24 hours. A key kept just inside the replay window must survive the purge that z0 serve runs.
func TestTheKeysAreForgottenOnlyAfterADay(t *testing.T) {
	t.Parallel()
	if rest.KeyTTL < 24*time.Hour {
		t.Errorf("a key lives %v, the promise is 24 hours", rest.KeyTTL)
	}
	st := testdb.NewStore(t)
	inside := time.Now().Add(-rest.KeyTTL + time.Minute)
	if err := st.Do(t.Context(), func(tx model.Tx) error {
		return tx.SaveKey(model.KeyRecord{Key: "inside", Value: []byte("{}"), At: inside, Fingerprint: []byte("f")}, time.Time{})
	}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		purgeKeys(ctx, st, nil, time.Millisecond, nil, io.Discard, func(context.Context) {})
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // many ticks
	stop()
	<-done
	loaded := func(key string) (ok bool) {
		_ = st.Do(t.Context(), func(tx model.Tx) (err error) {
			_, ok, err = tx.LoadKey("", key, time.Now().Add(-rest.KeyTTL))
			return err
		})
		return ok
	}
	if !loaded("inside") {
		t.Error("the purge forgot a key that can still be replayed")
	}
}

// ---- start_budget ----

// The writes of the start have no client that waits, so a first run that outlasts a request's two seconds and then loses to another replica
// (40001) is run again, not answered "took longer than the server allows". The first insert of the declaration sleeps 2.2 s and fails with
// 40001; the start must end running.
func TestTheDeclarationOfTheStartIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	schemas := []Interface{DoNote{}, DoLine{}}
	url := scratchWithDDL(t, schemas)
	exec(t, url,
		`CREATE SEQUENCE slow_start`,
		`CREATE FUNCTION slow_start() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_start') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_start BEFORE INSERT ON decisions FOR EACH ROW EXECUTE FUNCTION slow_start()`)
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatalf("the start after one slow 40001: %v", err)
	}
	a.Close()
}

// `<app> init --owner` runs the same declaration outside any start, and has the budget of the start too: its first insert sleeps 2.2 s and
// fails with 40001, the declaration is run again, and the command ends 0.
func TestInitOwnerIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	u := initDB(t)
	exec(t, u,
		`CREATE SEQUENCE slow_init`,
		`CREATE FUNCTION slow_init() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_init') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_init BEFORE INSERT ON decisions FOR EACH ROW EXECUTE FUNCTION slow_init()`)
	if code, out, errs := initRun(t, u, nil, "--owner", "idp|alice-7"); code != 0 || !strings.Contains(out, "declared") {
		t.Fatalf("init after one slow 40001: %d %q %q", code, out, errs)
	}
}

// The stamp of the settings' redacted marks is written at the start too, and has the budget of the start: its first write sleeps 2.2 s and
// fails with 40001 (another replica stamped the row), the stamp is run again, and the start ends running.
func TestTheStampOfRedactedIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	open := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true}
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true, Redacted: true}
	schemas := []Interface{HidOvr{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), plugSettingsResource("hid_ovrs"))...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	release := func(d AnySetting) (*App, error) {
		return New(schemas, append(allowAllSeed(schemas), WithPool(pool), plugSettingsResource("hid_ovrs"), plugSettings(d))...)
	}
	a, err := release(open)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"t.net.hosts","value":"\"a\"","redacted":false}`, "")
	ts.Close()
	a.Close()
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	exec(t, u,
		`CREATE SEQUENCE slow_stamp`,
		`CREATE FUNCTION slow_stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_stamp') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_stamp BEFORE UPDATE ON hid_ovrs FOR EACH ROW EXECUTE FUNCTION slow_stamp()`)
	a, err = release(hidden) // the key is Redacted now: the stamp of the open row is written
	if err != nil {
		t.Fatalf("the start after one slow 40001 of the stamp: %v", err)
	}
	a.Close()
}

// ---- startprobe ----

// The resources of the start probe tests: the table of each answers a request with no user in its own way (rowsOf, policy_test.go).
type (
	ProbeOpen   struct{ Schema } // lets everyone in, as the table of z0 init does while devNoLogin is true
	ProbeClosed struct{ Schema } // refuses a request with no user
	ProbeGet    struct{ Schema } // lets only a get in
	ProbeNarrow struct{ Schema } // allows a scope that matches no record at run time
	ProbeBare   struct{ Schema } // no table at all
	ProbeSaw    struct{ Schema } // its spy notes a request that has no user and is not a visitor; its table refuses every request
	ProbeReads  struct{ Schema } // its table reads the other records of the resource, then allows
	ProbeRecord struct{ Schema } // allows a create by the record's name, then refuses a request with no user
	ProbeFile   struct{ Schema } // has a File field and lets only a create in: the upload asks the table for a create, so the probe names it
)

var probeSaw atomic.Bool

func probeFields() []Field { return []Field{String("name").MaxLen(20).Optional()} }

func (ProbeOpen) Fields() []Field   { return probeFields() }
func (ProbeClosed) Fields() []Field { return probeFields() }
func (ProbeGet) Fields() []Field    { return probeFields() }
func (ProbeNarrow) Fields() []Field { return probeFields() }
func (ProbeBare) Fields() []Field   { return probeFields() }
func (ProbeSaw) Fields() []Field    { return probeFields() }
func (ProbeReads) Fields() []Field  { return probeFields() }
func (ProbeRecord) Fields() []Field { return probeFields() }

func (ProbeFile) Fields() []Field {
	return []Field{File("doc").Optional().MaxSize(1 << 10).Accept("image/png")}
}

// probeRowOnAction allows the requests whose action is action.
func probeRowOnAction(action string) string {
	return `[{"key":"` + action + `","when":{"field":"$request.action","eq":"` + action + `"},"then":{"effect":"allow"}}]`
}

const (
	probeSignedInRow = `{"key":"signed-in","when":{"field":"$actor.present","eq":true},"then":{"effect":"allow"}}`
	probeClosed      = `[` + probeSignedInRow + `]`
	// probeRefuse refuses every request.
	probeRefuse = `[{"key":"none","when":{"field":"$request.action","ne":null},"then":{"effect":"deny"}}]`
	// probeNarrow allows a scope that no record has now (and a create of no record).
	probeNarrow = `[{"key":"never","when":{"field":"name","eq":"never"},"then":{"effect":"allow"}}]`
	// probeRecord allows a create by the record's name, then every request with a user.
	probeRecord = `[{"key":"pub-create","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"name","eq":"pub"}]},"then":{"effect":"allow"}},` +
		probeSignedInRow + `]`
	// probeReadsInputs count the records of the resource: the table reads the store (one input, as an aggregate does).
	probeReadsInputs = `[{"name":"n","value":{"count":{"resource":"probe_reads","where":{"field":"name","ne":null}}}}]`
	probeReadsRows   = `[{"key":"counted","when":{"field":"$input.n","gte":0},"then":{"effect":"allow"}}]`
)

// probeReadsSeed is the seed of the table of ProbeReads.
func probeReadsSeed() []Option {
	return seedInputsTables(inputsTable{ProbeReads{}, probeReadsInputs, probeReadsRows})
}

// probeEnv is the environment of a serve on a PostgreSQL database of its own with the tables of schemas.
func probeEnv(t *testing.T, schemas []Interface, kv ...string) func(string) string {
	t.Helper()
	url := scratch(t)
	exec(t, url, seededDDL(t, schemas))
	return envOf(append([]string{"DATABASE_URL", url}, kv...)...)
}

// serveOf runs serve until it prints "serving on" (then stops it) or ends by itself; errs is without core's closed note (serveNote).
func serveOf(t *testing.T, getenv func(string) string, schemas []Interface, opts ...Option) (code int, out, errs string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var o, e syncBuffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, nil, getenv, nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...) }()
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(o.String(), "serving on") {
			cancel()
			return <-done, o.String(), strings.TrimPrefix(quiet(e.String()), serveNote)
		}
		select {
		case c := <-done:
			return c, o.String(), strings.TrimPrefix(quiet(e.String()), serveNote)
		default:
		}
	}
	t.Fatal("serve did not start or stop")
	return 0, "", ""
}

// quiet is the stderr without the lines about the timeouts of the PostgreSQL role, which the test database always prints.
func quiet(s string) string {
	var keep []string
	for _, l := range strings.SplitAfter(s, "\n") {
		if !strings.Contains(l, "(unbounded)") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "")
}

// freePort is a port nothing listens on now.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func plural(t *testing.T, s Interface) string { return resourcesOf(t, s)[0].Plural }

// A rule that lets a request with no user in decides the start: loopback warns, outside loopback refuses before a port is bound, the
// acknowledgement lets it listen with a warning, and only the value 1 is one.
func TestStartProbeDecidesBeforeAnythingIsBound(t *testing.T) {
	t.Parallel()
	schemas := []Interface{ProbeOpen{}}
	p := plural(t, ProbeOpen{})
	port := freePort(t)
	off := "0.0.0.0:" + port

	code, out, errs := serveOf(t, probeEnv(t, schemas, "Z0_LISTEN", "127.0.0.1:0"), schemas)
	want := "z0: warning: " + p + " let a request with no user in (rule of probe_open: get, list, create, update, patch, delete, restore, erase); fine on this machine, refused outside it\n"
	if code != 0 || !strings.Contains(out, "serving on") || errs != want {
		t.Errorf("loopback: %d %q %q", code, out, errs)
	}

	code, out, errs = serveOf(t, probeEnv(t, schemas, "Z0_LISTEN", off), schemas)
	refusal, _ := noSignIn([]openResource{{plural: p, name: "probe_open", ops: []string{"get", "list", "create", "update", "patch", "delete", "restore", "erase"}}}, off, "")
	if code != 2 || out != "" || errs != refusal {
		t.Errorf("outside loopback: %d %q %q", code, out, errs)
	}
	ln, err := net.Listen("tcp", off) // nothing was bound
	if err != nil {
		t.Errorf("the refusal left the port bound: %v", err)
	} else {
		_ = ln.Close()
	}

	code, out, errs = serveOf(t, probeEnv(t, schemas, "Z0_LISTEN", off, "Z0_ALLOW_NO_SIGN_IN", "1"), schemas)
	if code != 0 || !strings.Contains(out, "serving on") || errs != "z0: warning: Z0_ALLOW_NO_SIGN_IN=1: "+p+" are open to anyone who reaches "+off+"\n" {
		t.Errorf("acknowledged: %d %q %q", code, out, errs)
	}

	for _, v := range []string{"yes", "0", "true", " 1"} {
		code, out, errs = serveOf(t, probeEnv(t, schemas, "Z0_LISTEN", off, "Z0_ALLOW_NO_SIGN_IN", v), schemas)
		if code != 2 || out != "" || !strings.Contains(errs, "Z0_ALLOW_NO_SIGN_IN=") {
			t.Errorf("value %q: %d %q %q", v, code, out, errs)
		}
	}
}

// A closed app (the rule of z0 init with devNoLogin false) listens anywhere with nothing said, with the acknowledgement or without.
func TestStartProbeClosedAppListensAnywhereInSilence(t *testing.T) {
	t.Parallel()
	schemas := []Interface{ProbeClosed{}}
	for _, kv := range [][]string{{"Z0_LISTEN", "0.0.0.0:0"}, {"Z0_LISTEN", "127.0.0.1:0"}, {"Z0_LISTEN", "0.0.0.0:0", "Z0_ALLOW_NO_SIGN_IN", "1"}} {
		code, out, errs := serveOf(t, probeEnv(t, schemas, kv...), schemas)
		if code != 0 || !strings.Contains(out, "serving on") || errs != "" {
			t.Errorf("%v: %d %q %q", kv, code, out, errs)
		}
	}
}

// The probe asks the table what a request would: any allow, even a narrowed one, is open and names the operation; only a refusal is
// closed, and a resource with no table in an app that has some.
func TestStartProbeReadsTheTableAsARequestWould(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		schemas []Interface
		opts    []Option // the seed, when a schema has no table of rowsOf
		want    string   // what the loopback warning names, "" for closed
	}{
		{"only get", []Interface{ProbeGet{}}, nil, "(rule of probe_get: get)"},
		{"a File field, only a create", []Interface{ProbeFile{}}, nil, "(rule of probe_file: create)"},
		{"a narrowed allow", []Interface{ProbeNarrow{}}, nil, "(rule of probe_narrow: get, list"},
		{"no user refused", []Interface{ProbeClosed{}}, nil, ""},
		{"one open, one without a table", []Interface{ProbeGet{}, ProbeBare{}}, seedTables(table{ProbeGet{}, probeRowOnAction("get")}), "(rule of probe_get: get)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errs := serveOf(t, envOf("DATABASE_URL", pgDB(t, tc.schemas, append(allowAllSeed(tc.schemas), tc.opts...)...), "Z0_LISTEN", "127.0.0.1:0"), tc.schemas, tc.opts...)
			if code != 0 || !strings.Contains(out, "serving on") {
				t.Fatalf("%d %q %q", code, out, errs)
			}
			if tc.want == "" {
				if strings.Contains(errs, "warning") {
					t.Errorf("a closed app warned: %q", errs)
				}
				return
			}
			if !strings.Contains(errs, tc.want) || strings.Contains(errs, plural(t, ProbeBare{})+" let") {
				t.Errorf("want %q, no ProbeBare: %q", tc.want, errs)
			}
		})
	}
}

// Under WithAuth no request reaches a rule with no user: the verifier must name an actor (an empty one is a 500), a missing token is a
// 401 and a visitor is Anonymous. So the probe asks nothing, and an open rule starts anywhere.
func TestStartProbeSkipsAnAppWithAuthBecauseNoUserNeverReachesARule(t *testing.T) {
	t.Parallel()
	verify := func(context.Context, string) (Principal, error) { return Principal{Audience: restAud}, nil } // accepted, with no actor
	f := newAuth(t, verify, []Interface{ProbeSaw{}})
	p := plural(t, ProbeSaw{})
	if w := f.do("GET", "/"+p, bearerOf("tok")...); w.Code != 500 {
		t.Errorf("a verifier that names no actor: %d", w.Code)
	}
	if w := f.do("GET", "/"+p); w.Code != 401 {
		t.Errorf("no token: %d", w.Code)
	}
	if probeSaw.Load() {
		t.Error("a rule was asked for a request with no user under WithAuth")
	}
	auth := WithAuth(authRes, func(context.Context, string) (Principal, error) { return Principal{Actor: "a", Audience: restAud}, nil }, "https://idp.example.com")
	code, out, errs := serveOf(t, pgEnv(t, []Interface{ProbeOpen{}}, "Z0_LISTEN", "0.0.0.0:0"), []Interface{ProbeOpen{}}, auth)
	if code != 0 || !strings.Contains(out, "serving on") || strings.Contains(errs, "no user") {
		t.Errorf("WithAuth, open rule, outside loopback: %d %q %q", code, out, errs)
	}
}

// New and the stdio mcp command never probe: an embedding program has its own server, and stdio has no port.
func TestStartProbeIsNotRunByNewNorByStdioMCP(t *testing.T) {
	t.Parallel()
	var ne syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, ProbeOpen{}), envOf(), &ne, newConfig(append(allowAllSeed([]Interface{ProbeOpen{}}), startNoteStore(t, []Interface{ProbeOpen{}}, allowAllSeed([]Interface{ProbeOpen{}})...))))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if ne.String() != expectedCoreNote() {
		t.Errorf("New printed more than core's closed note: %q", ne.String())
	}
	for env, want := range map[string]int{"": 1, "alice": 0} {
		var o, e syncBuffer
		run(context.Background(), []string{"mcp"}, pgEnv(t, []Interface{ProbeOpen{}}, "Z0_ACTOR", env, "Z0_LISTEN", "0.0.0.0:0"), strings.NewReader(""), &o, &e, []Interface{ProbeOpen{}}, allowAllSeed([]Interface{ProbeOpen{}})...)
		if got := strings.Count(e.String(), "records you create have no owner; set Z0_ACTOR"); got != want || strings.Contains(e.String(), "let a request with no user in") || o.String() != "" {
			t.Errorf("Z0_ACTOR %q: %d times: %q %q", env, got, e.String(), o.String())
		}
	}
}

// countingStore counts the read-only transactions the probe opens.
type countingStore struct {
	model.Store
	views atomic.Int32
}

func (s *countingStore) View(ctx context.Context, fn func(model.Tx) error) error {
	s.views.Add(1)
	return s.Store.View(ctx, fn)
}

// The probe opens one read-only transaction for every resource, and does not write.
func TestStartProbeUsesOneReadOnlyTransaction(t *testing.T) {
	t.Parallel()
	schemas := []Interface{ProbeOpen{}, ProbeGet{}, ProbeFile{}}
	rs := resourcesOf(t, schemas...)
	a, err := newApp(context.Background(), rs, envOf(), os.Stderr, newConfig(append(allowAllSeed(schemas), pgStore(t, schemas, allowAllSeed(schemas)...))))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	cs := &countingStore{Store: a.store}
	a.store = cs
	open, err := a.openResources(context.Background(), rs, newConfig(nil))
	if err != nil || len(open) != 3 || cs.views.Load() != 1 {
		t.Errorf("%d open, %d views, %v", len(open), cs.views.Load(), err)
	}
}

// The texts of the docs are the ones the program prints.
func TestStartProbeTextsAreTheOnesInTheDocs(t *testing.T) {
	t.Parallel()
	open := []openResource{{plural: "invoices", name: "invoice", ops: []string{"get", "list", "create"}}}
	doc, err := os.ReadFile("docs/auth.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ addr, ack string }{{"0.0.0.0:8080", ""}, {"127.0.0.1:8080", ""}, {"0.0.0.0:8080", "1"}} {
		text, _ := noSignIn(open, c.addr, c.ack)
		if !strings.Contains(string(doc), text) {
			t.Errorf("docs/auth.md does not hold the text for %v:\n%s", c, text)
		}
	}
}

// failingTx answers every read with an error of the database.
type failingTx struct{ model.Tx }

func (failingTx) Get(string, string) (model.Record, bool, error) {
	return nil, false, errors.New("db down")
}
func (failingTx) List(string, model.Query) ([]model.Record, error) {
	return nil, errors.New("db down")
}
func (failingTx) Aggregate(string, model.Agg, string, []model.Where) (string, bool, error) {
	return "", false, errors.New("db down")
}

type failingStore struct{ model.Store }

func (s failingStore) View(ctx context.Context, fn func(model.Tx) error) error {
	return s.Store.View(ctx, func(tx model.Tx) error { return fn(failingTx{tx}) })
}

// An error of the database during the probe is not a refusal: a table that reads the store must not make the app look closed when the
// read fails. The probe returns the error, and serve (fail(1, err)) exits with it.
func TestStartProbeFailsOnAnErrorOfTheDatabase(t *testing.T) {
	t.Parallel()
	rs := resourcesOf(t, ProbeReads{})
	a, err := newApp(context.Background(), rs, envOf(), os.Stderr, newConfig(append(probeReadsSeed(), pgStore(t, []Interface{ProbeReads{}}, probeReadsSeed()...))))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	open, err := a.openResources(context.Background(), rs, newConfig(nil))
	if err != nil || len(open) != 1 {
		t.Fatalf("a working store: %d open, %v", len(open), err)
	}
	a.store = failingStore{a.store}
	if open, err = a.openResources(context.Background(), rs, newConfig(nil)); err == nil || !strings.Contains(err.Error(), "db down") {
		t.Errorf("a failing store: %d open, %v", len(open), err)
	}
}

// A panic of the judge during the probe is a refusal to start, which serve answers with exit 1, not a crash.
func TestStartProbeTurnsAPanicIntoARefusalToStart(t *testing.T) {
	t.Parallel()
	rs := resourcesOf(t, ProbeReads{})
	a, err := newApp(context.Background(), rs, envOf(), os.Stderr, newConfig(append(probeReadsSeed(), pgStore(t, []Interface{ProbeReads{}}, probeReadsSeed()...))))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for name, p := range a.peers {
		p.Judge = func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			panic("a secret of the app")
		}
		a.peers[name] = p
	}
	open, err := a.openResources(context.Background(), rs, newConfig(nil))
	if err == nil || !strings.Contains(err.Error(), "panicked") || strings.Contains(err.Error(), "a secret of the app") || open != nil {
		t.Errorf("a judge that panics: %d open, %v", len(open), err)
	}
}

// The probe asks with no record, so a row on the record reads as the scope it is: ProbeRecord's create narrowed to the name "pub" is let
// in (an allow counts even when it narrows), and the row for a signed-in user is not.
func TestStartProbeSeesARowOnTheRecordAsAScope(t *testing.T) {
	t.Parallel()
	off := "0.0.0.0:" + freePort(t)
	schemas := []Interface{ProbeRecord{}}
	code, out, errs := serveOf(t, pgEnv(t, schemas, "Z0_LISTEN", off), schemas)
	if code != 2 || out != "" || !strings.Contains(errs, "(rule of probe_record: create)") {
		t.Errorf("a table that allows a create by the record: %d %q %q", code, out, errs)
	}
}

func TestLintNotesApplicationDataAndRefusesSignInData(t *testing.T) {
	t.Parallel()
	dir, g := t.TempDir(), envOf("Z0_DEV_DATABASE_URL", scratch(t))
	for _, c := range []struct {
		sql, says string
		exit      int
	}{
		{"CREATE TABLE widgets(n int);\nUPDATE widgets SET n=1;", "Z0102 UPDATE on widgets", 0},
		{"CREATE TABLE widgets(n int);\nUPDATE widgets SET n=1; DELETE FROM z0_files;", "Z0103 DELETE on z0_files", 1},
		{"CREATE TABLE users(department text); UPDATE users SET department='x';", "Z0102 UPDATE on users", 0},
		{"CREATE TABLE sailors(department text, version int, updated_at timestamp, updated_by text); UPDATE sailors SET department='x', version=version+1, updated_at=now(), updated_by='a';", "Z0102 UPDATE on sailors", 0},
		{"CREATE TABLE sailors(n text); UPDATE sailors SET n='x';", "Z0103 UPDATE on sailors", 1},
		{"DO $$BEGIN NULL; END$$;", "does not read a DO block or a function body", 0},
	} {
		if err := os.WriteFile(filepath.Join(dir, "001_data.sql"), []byte(c.sql), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _, errs := do(t, g, []Interface{Order{}}, "migrate", "hash", "-dir", dir); code != 0 {
			t.Fatal(errs)
		}
		code, out, errs := do2(t, g, []Interface{Claim{}}, []Option{crew(nil)}, "migrate", "lint", "-dir", dir)
		if code != c.exit || !strings.Contains(out, c.says) || strings.Contains(c.sql, "UPDATE widgets") && !strings.Contains(out, "001_data.sql:2 Z0102 UPDATE on widgets") {
			t.Errorf("%s: %d %s %s", c.sql, code, out, errs)
		}
	}
}
