// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	_ "embed"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/saas/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain lets the test binary print the DDL of the app: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("SAAS_DDL") != "" {
		main() // exits
	}
	os.Exit(pgtest.Run(m)) // the databases of pgtest's pool are dropped at the end
}

// The deploy declares the owners of the decision tables by Z0_OWNER, as every app does.
func init() {
	_ = os.Setenv("Z0_OWNER", "owner@example.com")   // the environment of the deploy, set once before any test runs; identity names owners by address
	if _, given := os.LookupEnv("APP_KEK"); !given { // the ddl of postgres runs with it empty: ddl needs no key
		_ = os.Setenv("APP_KEK", "5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a")
	}
}

// postgres makes a database of its own on the PostgreSQL of Z0_TEST_PG from the DDL the app prints (the identity module's tables and SQL file
// in it) and the triggers of its trail, and returns a pool on it. The test fails when no PostgreSQL answers.
func postgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "SAAS_DDL=1", "APP_KEK=") // no key encryption key: ddl seals nothing and runs without one
	ddl, err := cmd.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	trail, err := audit.SQL(schema.All) // as z0/trail prints it
	if err != nil {
		t.Fatal(err)
	}
	sqls := []string{string(ddl), trail}
	if os.Getenv("SAAS_AUTOEXPLAIN") != "" {
		pgtest.Own(t) // the settings below are the database's: a copy of the test's own
	}
	u := pgtest.FromDDL(t, sqls...) // a database of the pool, from a template built once for these statements
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	if os.Getenv("SAAS_AUTOEXPLAIN") != "" { // the app's own statements and plans, in the server log: every session of this database loads auto_explain (the pool's tracer sees none)
		admin, err := pgx.Connect(ctx, pgtest.DSN())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = admin.Close(ctx) }()
		pu, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		name := pgx.Identifier{strings.TrimPrefix(pu.Path, "/")}.Sanitize()
		for _, set := range []string{"session_preload_libraries = 'auto_explain'", "auto_explain.log_min_duration = 0", "auto_explain.log_analyze = on", "auto_explain.log_buffers = on", "auto_explain.log_nested_statements = on", "auto_explain.log_format = 'text'"} {
			if _, err := admin.Exec(ctx, "ALTER DATABASE "+name+" SET "+set); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg, err := pgxpool.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the app is closed
	return pool
}

// rules is who may do what, as the owner of these tests puts it in force: the app's own resources, and the users, whose table takes the place of identity's: here
// people see the name and the address of whoever shares an org with them, and the owner of the deployment sees nobody.
//
//go:embed testdata/rules.json
var rules []byte

// TestTheAppStartsClosed: until the owner has put a rule in force, somebody who signed up makes no org and reads nothing. The save of a version and its activation
// check every table against the schema (an unknown field, a wrong kind), so an error of them is a table the app cannot run with.
func TestTheAppStartsClosed(t *testing.T) {
	t.Parallel()
	w, _ := opened(t, []byte(`[]`))
	w.signup("ann")
	w.refused("closed", "ann", "POST", "/orgs", `{"name":"Acme"}`, 403, "")
	for _, path := range []string{"/orgs", "/members", "/departments", "/positions", "/docs", "/notes", "/users"} {
		w.refused("closed", "ann", "GET", path, "", 403, "")
	}
	if err := ownertest.PutInForce(w.app, ownertest.Bearer(w.tok["owner"]), rules); err != nil {
		t.Fatal(err)
	}
	// no line of the rules opens nothing, but one of the first table of session (docs/identity.md, "Who may get a login")
	var idle int
	if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id
		WHERE v.warnings::text LIKE '%row_idle%' AND d.resource <> 'session'`).Scan(&idle); err != nil || idle != 0 {
		t.Errorf("%d tables have a row that opens nothing: %v", idle, err)
	}
	w.create("closed", "ann", "/orgs", `{"name":"Acme"}`)
	if w.failed["closed"] != "" {
		t.Error(w.failed["closed"])
	}
}

// A mail about a seat has the app's own words, with the id a person accepts, and every other mail the module's.
func TestTheMailOfASeatIsTheAppsOwn(t *testing.T) {
	t.Parallel()
	id, err := identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	defer id.Close()
	var got mail.Message
	if err := seatMail(func(_ context.Context, m mail.Message) error { got = m; return nil })(t.Context(), "bea@example.com", "seat-1"); err != nil {
		t.Fatal(err)
	}
	words := texts(id, resource)
	seat, err := words(t.Context(), got)
	if err != nil || got.To != "bea@example.com" || got.ID != "seat-1" || !strings.Contains(seat.Body, "accept the seat seat-1.") || !strings.Contains(seat.Body, resource) {
		t.Errorf("%+v: %+v, %v", got, seat, err)
	}
	if verify, err := words(t.Context(), mail.Message{Purpose: identity.PurposeVerify, Code: "12345678"}); err != nil || !strings.Contains(verify.Body, "12345678") {
		t.Errorf("%+v, %v", verify, err)
	}
}

// probe is a table of one row and one input on a resource, as the app would save it: the answer of the save is what V1 to V3 record.
func probe(resource, input, when string) []byte {
	return []byte(`[{"name":"probe","resource":"` + resource + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},` +
		`"inputs":[` + input + `],"rows":[{"key":"r","then":{"effect":"allow"},"when":` + when + `}]}}]`)
}

// TestV1V2V3 records what the save answers to the forms a membership row may take; the answers are logged, not asserted.
func TestV1V2V3(t *testing.T) {
	t.Parallel()
	ids := `{"name":"x","value":{"values":{"resource":"member","field":"org_id","where":{"all":[{"field":"user_id","eq":{"ref":"$actor.id"}}]}}}}`
	for name, table := range map[string][]byte{
		// V1: a values input over member whose where has user_id eq $actor.id: is the read narrowed (no unindexed_read)?
		"V1": probe("doc", ids, `{"field":"org_id","in":{"ref":"$input.x"}}`),
		// V1c: the control of V1: seat is no index, so the same read narrowed by seat alone must be told (to see that a warning would show)
		"V1c": probe("doc", `{"name":"x","value":{"values":{"resource":"member","field":"org_id","where":{"field":"seat","eq":"admin"}}}}`, `{"field":"org_id","in":{"ref":"$input.x"}}`),
		// V2: in {"ref":"$actor.via"} in a where
		"V2": probe("member", `{"name":"x","value":{"count":{"resource":"member","where":{"all":[{"field":"user_id","ne":null},{"field":"user_id","in":{"ref":"$actor.via"}}]}}}}`, `{"field":"$input.x","gte":1}`),
		// V2b: the same with eq, the form a flow row could use when the agent chain is one string
		"V2b": probe("member", `{"name":"x","value":{"count":{"resource":"member","where":{"all":[{"field":"user_id","ne":null},{"field":"user_id","eq":{"ref":"$actor.via"}}]}}}}`, `{"field":"$input.x","gte":1}`),
		// V3: audit.record_id (a String) in a list of ids
		"V3": probe("audit", ids, `{"field":"record_id","in":{"ref":"$input.x"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := opened(t, table)
			t.Logf("%s: %v", name, err)
		})
	}
}

// What the README has a team apply is the whole trail: the start says nothing of it, and one write leaves one row, which says who and what.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheTrailIsWhole(t *testing.T) {
	want, err := audit.SQL(schema.All)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", "./z0/trail")
	cmd.Dir = "."
	if got, err := cmd.Output(); err != nil || string(got) != want {
		t.Errorf("go run ./z0/trail prints %d bytes, want the %d of audit.SQL: %v", len(got), len(want), err)
	}
	readme, err := os.ReadFile("./README.md")
	if err != nil || !strings.Contains(string(readme), "\ngo run ./z0/trail | psql ") {
		t.Errorf("the README does not apply it: %v", err)
	}
	var log locked
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	w := newWorld(t, rules)
	if strings.Contains(log.String(), "audit") {
		t.Errorf("the start speaks of the trail: %s", log.String())
	}
	w.signup("ann")
	id := w.create("org", "ann", "/orgs", `{"name":"Acme"}`)
	var n int
	if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE resource = 'org' AND record_id = $1`, id).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d rows of the trail for one write: %v", n, err)
	}
	if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE record_id = $1 AND op = 'create' AND created_by = $2 AND changes ->> 'name' = 'Acme'`, id, w.uid["ann"]).Scan(&n); err != nil || n != 1 {
		t.Errorf("the row does not say who made what: %v", err)
	}
}

// locked is a log that several goroutines write.
type locked struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *locked) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
