// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package testdb gives z0's own tests a database with the tables of an app, on [pgtest]. It is for tests only and a leaf of the layer
// rule: no production package imports it.
package testdb

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// MaxConns is the size of the pool of one scratch database. pgx's default, max(4, NumCPU), times the parallel tests of a gate overruns
// the 300 connections of its PostgreSQL (TestScratchPoolsFitMaxConnections).
const MaxConns = 4

// NoPooler fails a test for which no PgBouncer answered at addr (the tests that run behind a pooler in transaction mode).
func NoPooler(t testing.TB, addr string, err error) {
	t.Helper()
	t.Fatalf("no PgBouncer at %s: %v\nstart it with `docker compose up -d` (compose.yaml) or set Z0_TEST_PGBOUNCER", addr, err)
}

// NewDB makes a FromDDL database with the tables of rs, the outbox, the tables of the owners and of the resources served, and the files, and returns its pool (MaxConns
// connections). A table the app under test does not declare does no harm.
func NewDB(t testing.TB, rs ...model.Resource) *pgxpool.Pool {
	t.Helper()
	ddl, err := migrate.DDL(rs, model.OutboxTable, model.OutboxInstancesTable, model.OwnerTable, model.KnownTable, model.TriggerTable, model.FilesTable, model.FileChunksTable)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(pgtest.FromDDL(t, ddl))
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

// Keys are the key encryption keys of every Store NewStore gives: a Secret field is sealed at rest, so a Store that writes one needs them.
var Keys, _ = model.NewKeys([]byte("testdb-key-encryption-key-32-byt"))

// NewStore is the Store over a NewDB for rs, sealing under Keys.
func NewStore(t testing.TB, rs ...model.Resource) model.Store {
	t.Helper()
	pool := NewDB(t, rs...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // the budget of the start (app.go), for New alone
	defer cancel()
	s, err := postgres.New(ctx, pool, rs, model.OutboxTable, model.OutboxInstancesTable)
	if err != nil {
		t.Fatal(err)
	}
	s.Keys = Keys
	return s
}

// Claim is a claim of one row of handler under the claim id runner (model.OutboxTx.Claim with one id): the row, and whether one was due.
func Claim(tx model.OutboxTx, runner, handler string, now time.Time, lease time.Duration) (model.Message, bool, error) {
	ms, err := tx.Claim([]string{runner}, handler, now, lease)
	if len(ms) == 0 {
		return model.Message{}, false, err
	}
	return ms[0], true, err
}

// Runs writes a heartbeat of the instance of s (a Store of this package's database) that names handlers, as the start of an app does: its
// runners claim the rows of those handlers only after it (the claim's fence), for model.InstanceLive.
func Runs(t testing.TB, s model.Store, handlers ...string) {
	t.Helper()
	if err := s.(interface {
		Beat(context.Context, []string) error
	}).Beat(context.Background(), handlers); err != nil {
		t.Fatal(err)
	}
}
