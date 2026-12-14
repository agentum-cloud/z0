// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package testdb gives a test a PostgreSQL database of its own, dropped when the test ends. It is for tests only and a leaf of the
// layer rule: no production package imports it. With no PostgreSQL answering, a test FAILS: a skip would mean nothing was tested.
// The PostgreSQL is the one of tools/gate-pg.compose.yaml (127.0.0.1:5464, user and password z0); Z0_TEST_PG overrides it.
package testdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// MaxConns is the size of the pool of one scratch database. pgx's default, max(4, NumCPU), times the parallel tests of a gate overruns
// the 300 connections of its PostgreSQL (TestScratchPoolsFitMaxConnections).
const MaxConns = 4

const defaultDSN = "postgres://z0:z0@127.0.0.1:5464/postgres" // #nosec G101 -- the throwaway test PostgreSQL of tools/gate-pg.compose.yaml, no secret

// DSN is the PostgreSQL the tests run on: Z0_TEST_PG, or the one of the gate.
func DSN() string {
	if dsn := os.Getenv("Z0_TEST_PG"); dsn != "" {
		return dsn
	}
	return defaultDSN
}

var keyPassword = regexp.MustCompile(`(?i)(password\s*=\s*)('(?:[^'\\]|\\.)*'|[^\s&]+)`)

// NoPostgres fails a test for which no PostgreSQL answered at dsn (the password stays out of the message).
func NoPostgres(t testing.TB, dsn string, err error) {
	t.Helper()
	where := dsn
	if u, perr := url.Parse(dsn); perr == nil && strings.Contains(dsn, "://") {
		where = u.Redacted() // the password of the userinfo stays out of a log
	}
	where = keyPassword.ReplaceAllString(where, "${1}xxxxx") // key=value, and ?password= of a URL
	t.Fatalf("no PostgreSQL at %s: %v\nstart PostgreSQL 18 at 127.0.0.1:5464 (user and password z0) or set Z0_TEST_PG", where, err)
}

// NoPooler fails a test for which no PgBouncer answered at addr (the tests that run behind a pooler in transaction mode).
func NoPooler(t testing.TB, addr string, err error) {
	t.Helper()
	t.Fatalf("no PgBouncer at %s: %v\nstart it with `docker compose up -d` (compose.yaml) or set Z0_TEST_PGBOUNCER", addr, err)
}

// Scratch makes an empty database of its own (options is the tail of CREATE DATABASE, "" for none), drops it when the test ends and
// returns its URL. No connection stays open between the two statements.
func Scratch(t testing.TB, options string) string {
	t.Helper()
	u, err := create(t, options)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// building holds one mutex per template name: the tests of one process that miss a template wait for one build.
var building sync.Map

// FromDDL is a Scratch database holding what the statements ddl, run in order on one connection, make. The statements run once per
// distinct list, into a template that every later call copies (CREATE DATABASE ... TEMPLATE, PostgreSQL's default strategy WAL_LOG,
// which its documentation names the efficient one for a small template; FILE_COPY would force two checkpoints per test). The template
// is z0_test_tpl_ and a hash of ddl: the hub's tools/pg-clean-testdbs drops it when idle and old, as any z0_test_ database, and a test
// that then misses it builds it again. Only what the database itself holds is copied: ALTER DATABASE and ALTER ROLE ... IN DATABASE
// settings are not, so a test sets those on its own copy.
func FromDDL(t testing.TB, ddl ...string) string {
	t.Helper()
	tpl := templateName(ddl)
	u, err := create(t, "TEMPLATE "+tpl)
	if missing(err) {
		u, err = buildThenCreate(t, tpl, ddl)
	}
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// templateName is z0_test_tpl_ and a hash of the list ddl.
func templateName(ddl []string) string {
	h := sha256.New()
	for _, s := range ddl {
		_, _ = fmt.Fprintf(h, "%d:%s", len(s), s)
	}
	return fmt.Sprintf("z0_test_tpl_%x", h.Sum(nil)[:8])
}

// buildThenCreate builds the template tpl unless another test did meanwhile, then copies it.
func buildThenCreate(t testing.TB, tpl string, ddl []string) (string, error) {
	mu, _ := building.LoadOrStore(tpl, new(sync.Mutex))
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if u, err := create(t, "TEMPLATE "+tpl); !missing(err) {
		return u, err
	}
	if err := build(tpl, ddl); err != nil {
		return "", fmt.Errorf("template %s: %w", tpl, err)
	}
	return create(t, "TEMPLATE "+tpl)
}

// build runs ddl into a database of a temporary name, then renames it tpl, so that no test ever copies half a template. Another
// process that renamed its own first wins: this one drops its copy and uses that one.
func build(tpl string, ddl []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dsn := DSN()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = admin.Close(ctx) }()
	var b [6]byte
	_, _ = rand.Read(b[:])
	tmp := fmt.Sprintf("%s_%x", tpl, b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+tmp); err != nil {
		return err
	}
	renamed := false
	defer func() {
		if !renamed {
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+tmp+" WITH (FORCE)")
		}
	}()
	u, err := url.Parse(dsn)
	if err != nil {
		return err
	}
	u.Path = "/" + tmp
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return err
	}
	for _, s := range ddl {
		if _, err := c.Exec(ctx, s); err != nil {
			_ = c.Close(ctx)
			return err
		}
	}
	if err := c.Close(ctx); err != nil { // a database is copied or renamed only with no connection to it
		return err
	}
	// no connection, autovacuum's included, may then open on it: each would make a copy wait or fail
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+tmp+" WITH ALLOW_CONNECTIONS false"); err != nil {
		return err
	}
	_, err = admin.Exec(ctx, "ALTER DATABASE "+tmp+" RENAME TO "+tpl)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "42P04" { // duplicate_database: another process's template is the same
		return nil
	}
	renamed = err == nil
	return err
}

// missing says whether err is PostgreSQL's invalid_catalog_name: the template is not there.
func missing(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "3D000"
}

// create makes the database of a test with the tail options of CREATE DATABASE, drops it when the test ends and returns its URL.
func create(t testing.TB, options string) (string, error) {
	t.Helper()
	dsn := DSN()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		NoPostgres(t, dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name+" "+options)
	_ = admin.Close(ctx)
	if err != nil {
		return "", err
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if c, err := pgx.Connect(ctx, dsn); err == nil {
			_, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
			_ = c.Close(ctx)
		}
	})
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

// NewDB makes a FromDDL database with the tables of rs, the outbox, the owner table and the files, and returns its pool (MaxConns
// connections). A table the app under test does not declare does no harm.
func NewDB(t testing.TB, rs ...model.Resource) *pgxpool.Pool {
	t.Helper()
	ddl, err := migrate.DDL(rs, model.OutboxTable, model.OwnerTable, model.FilesTable, model.FileChunksTable)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(FromDDL(t, ddl))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = MaxConns
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// NewStore is the Store over a NewDB for rs.
func NewStore(t testing.TB, rs ...model.Resource) model.Store {
	t.Helper()
	pool := NewDB(t, rs...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // the budget of the start (app.go), for New alone
	defer cancel()
	s, err := postgres.New(ctx, pool, rs, model.OutboxTable)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
