// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package testdb gives a test a PostgreSQL database of its own, dropped when the test ends. It is for tests only and a leaf of the
// layer rule: no production package imports it. With no PostgreSQL answering, a test FAILS: a skip would mean nothing was tested.
// The PostgreSQL is the one of tools/gate-pg.compose.yaml (127.0.0.1:5464, user and password z0); Z0_TEST_PG overrides it.
package testdb

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
		t.Fatal(err)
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
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// NewDB makes a Scratch database with the tables of rs, the outbox, the owner table and the files, and returns its pool (MaxConns
// connections). A table the app under test does not declare does no harm.
func NewDB(t testing.TB, rs ...model.Resource) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(Scratch(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = MaxConns
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ddl, err := migrate.DDL(rs, model.OutboxTable, model.OwnerTable, model.FilesTable, model.FileChunksTable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), ddl); err != nil {
		t.Fatal(err)
	}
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
