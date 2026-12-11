// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// TestMain lets the test binary print the DDL of the app: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("SAAS_DDL") != "" {
		main() // exits
	}
	os.Exit(m.Run())
}

// The deploy declares the owners of the decision tables by Z0_OWNER, as every app does.
func init() {
	_ = os.Setenv("Z0_OWNER", "owner@example.com") // the environment of the deploy, set once before any test runs; identity names owners by address
}

// sqlTrace keeps the statements of a pool when it is on: the measure reads the SQL a list runs, to EXPLAIN it.
type sqlTrace struct {
	mu  sync.Mutex
	on  bool
	log []tracedSQL
}

type tracedSQL struct {
	sql  string
	args []any
}

func (s *sqlTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.on {
		s.log = append(s.log, tracedSQL{d.SQL, slices.Clone(d.Args)})
	}
	return ctx
}

func (s *sqlTrace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}

func (s *sqlTrace) TraceBatchQuery(_ context.Context, _ *pgx.Conn, d pgx.TraceBatchQueryData) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.on {
		s.log = append(s.log, tracedSQL{d.SQL, slices.Clone(d.Args)})
	}
}

func (s *sqlTrace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

func (s *sqlTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func postgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	p, _ := postgresT(t)
	return p
}

// postgresT makes a database of its own on the PostgreSQL of Z0_TEST_PG from the DDL the app prints and the files of the identity module, and returns a
// pool on it and its trace. The test fails when no PostgreSQL answers.
func postgresT(t *testing.T) (*pgxpool.Pool, *sqlTrace) {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("no PostgreSQL: %v", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_saas_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	if os.Getenv("SAAS_AUTOEXPLAIN") != "" { // the app's own statements and plans, in the server log: every session of this database loads auto_explain (the pool's tracer sees none)
		for _, set := range []string{"session_preload_libraries = 'auto_explain'", "auto_explain.log_min_duration = 0", "auto_explain.log_analyze = on", "auto_explain.log_buffers = on", "auto_explain.log_nested_statements = on", "auto_explain.log_format = 'text'"} {
			if _, err := admin.Exec(ctx, "ALTER DATABASE "+name+" SET "+set); err != nil {
				t.Fatal(err)
			}
		}
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "SAAS_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		t.Fatalf("apply the ddl: %v", err)
	}
	files, _ := filepath.Glob("../../contrib/identity/migrations/*.sql") // the module's files come after the tables, in their order
	slices.Sort(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Exec(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
	_ = c.Close(ctx)
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		t.Fatal(err)
	}
	tr := &sqlTrace{}
	cfg.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the app is closed
	return pool, tr
}

// start puts the tables of seed in force at a first start, as the app does (the identity module started on the database, its handler in the
// options), and returns what the start answered.
func start(t *testing.T, seed []byte) error {
	t.Helper()
	pool := postgres(t)
	id, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: "http://localhost:8080", SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	defer id.Close()
	_, auditPlugin := audit.New()
	_, mailPlugin := mail.New(sender)
	app, err := z0.New(schemas(), id.Plugin(), auditPlugin, mailPlugin, z0.WithPool(pool), z0.WithSeed(seed))
	if err == nil {
		app.Close()
	}
	return err
}

// TestTheStartJudgesTheTables: seed.json is put in force at the first start, which checks every table against the schema (an unknown field,
// a wrong kind, a read no index narrows): an error here is a table the app cannot run with.
func TestTheStartJudgesTheTables(t *testing.T) {
	if err := start(t, seed); err != nil {
		t.Fatalf("the start refuses seed.json: %v", err)
	}
}

// probe is a table of one row and one input on a resource, as the app would save it: the answer of the start is what V1 to V3 record.
func probe(resource, input, when string) []byte {
	var all []map[string]any // the rows the identity module needs (user, api_key) and the mail plugin (mail) come from seed.json; the probe is the one table of its resource
	if err := json.Unmarshal(seed, &all); err != nil {
		panic(err)
	}
	tables := []any{}
	for _, tb := range all {
		if r := tb["resource"]; r == "user" || r == "api_key" || r == "mail" {
			tables = append(tables, tb)
		}
	}
	p := `{"name":"probe","resource":"` + resource + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},` +
		`"inputs":[` + input + `],"rows":[{"key":"r","then":{"effect":"allow"},"when":` + when + `}]}}`
	tables = append(tables, json.RawMessage(p))
	b, err := json.Marshal(tables)
	if err != nil {
		panic(err)
	}
	return b
}

// TestV1V2V3 records, for the plan (saas-orgs-plan.md section 8, phase 1), what the save answers; the answers are logged, not asserted.
func TestV1V2V3(t *testing.T) {
	ids := `{"name":"x","value":{"values":{"resource":"member","field":"org_id","where":{"all":[{"field":"user_id","eq":{"ref":"$actor.id"}}]}}}}`
	for name, seed := range map[string][]byte{
		// V1: a values input over member whose where has user_id eq $actor.id: is the read narrowed (no unindexed_read)?
		"V1": probe("doc", ids, `{"field":"org_id","in":{"ref":"$input.x"}}`),
		// V1c: the control of V1: seat is no index, so the same read narrowed by seat alone must be told (to see that a warning would show)
		"V1c": probe("doc", `{"name":"x","value":{"values":{"resource":"member","field":"org_id","where":{"field":"seat","eq":"admin"}}}}`, `{"field":"org_id","in":{"ref":"$input.x"}}`),
		// V2: in {"ref":"$actor.via"} in a where
		"V2": probe("member", `{"name":"x","value":{"count":{"resource":"member","where":{"all":[{"field":"user_id","ne":null},{"field":"user_id","in":{"ref":"$actor.via"}}]}}}}`, `{"field":"$input.x","gte":1}`),
		// V2b: the same with eq, the form a flow row of the plan could use when the agent chain is one string
		"V2b": probe("member", `{"name":"x","value":{"count":{"resource":"member","where":{"all":[{"field":"user_id","ne":null},{"field":"user_id","eq":{"ref":"$actor.via"}}]}}}}`, `{"field":"$input.x","gte":1}`),
		// V3: audit.record_id (a String) in a list of ids
		"V3": probe("audit", ids, `{"field":"record_id","in":{"ref":"$input.x"}}`),
	} {
		t.Run(name, func(t *testing.T) { t.Logf("%s: %v", name, start(t, seed)) })
	}
}
