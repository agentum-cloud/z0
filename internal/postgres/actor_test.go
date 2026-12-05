// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// what a trigger or a policy of the user writes: ” (the value a connection keeps after a transaction that set it) reads as NULL
const readActor = `SELECT NULLIF(current_setting('z0.actor', true), '')`

func actorOf(t *testing.T, ctx context.Context, tx pgx.Tx) *string {
	t.Helper()
	var got *string
	if err := tx.QueryRow(ctx, readActor).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A transaction sees the actor of its request and no other transaction does, in a write and in a read, on the same connection and behind
// a pooler in transaction mode.
func testTheActorIsLocalToItsTransaction(t *testing.T, pool *pgxpool.Pool, rs []model.Resource) {
	s, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	alice := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	for name, run := range map[string]func(context.Context, func(pgx.Tx) error) error{"write": s.RunForTest, "read": s.ViewForTest} {
		var inside, after, anon *string
		if err := run(alice, func(tx pgx.Tx) error { inside = actorOf(t, alice, tx); return nil }); err != nil {
			t.Fatal(err)
		}
		for range 3 { // several transactions, so the pool hands the same connection back at least once
			if err := run(t.Context(), func(tx pgx.Tx) error { after = actorOf(t, t.Context(), tx); return nil }); err != nil {
				t.Fatal(err)
			}
			if after != nil {
				break
			}
		}
		if err := run(model.WithActor(t.Context(), model.Actor{}), func(tx pgx.Tx) error { anon = actorOf(t, t.Context(), tx); return nil }); err != nil {
			t.Fatal(err)
		}
		if inside == nil || *inside != "alice" || after != nil || anon != nil {
			t.Errorf("%s: inside %v, after %v, with no actor %v", name, inside, after, anon)
		}
	}
}

func TestTheActorIsLocalToItsTransaction(t *testing.T) {
	rs := storetest.Resources()
	direct := newDB(t, rs)
	testTheActorIsLocalToItsTransaction(t, poolOf(t, direct, "", func(c *pgxpool.Config) { c.MaxConns = 1 }), rs)
}

func TestTheActorIsLocalToItsTransactionBehindPgBouncer(t *testing.T) {
	rs := storetest.Resources()
	testTheActorIsLocalToItsTransaction(t, pooled(t, newDB(t, rs)), rs)
}

// setConfigs counts the statements that set the actor, and those that are not the BEGIN of the transaction (a round trip of their own).
type setConfigs struct{ n, apart atomic.Int32 }

func (c *setConfigs) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "set_config") {
		c.n.Add(1)
		if !strings.HasPrefix(d.SQL, "BEGIN") {
			c.apart.Add(1)
		}
	}
	return ctx
}
func (*setConfigs) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// An app that sets no actor pays no statement in a write; one that does pays one per transaction inside its BEGIN (no round trip of its own), again on each run of a retried write.
// A read carries its own settings in its BEGIN (the actor rides the same statement), one statement and no round trip of its own.
func TestTheActorCostsOneStatementAndNoneWithoutAnActor(t *testing.T) {
	rs := storetest.Resources()
	var seen setConfigs
	s, err := postgres.New(t.Context(), poolOf(t, newDB(t, rs), "", func(c *pgxpool.Config) { c.ConnConfig.Tracer = &seen }), rs)
	if err != nil {
		t.Fatal(err)
	}
	none := func(pgx.Tx) error { return nil }
	for i, ctx := range []context.Context{t.Context(), model.WithActor(t.Context(), model.Actor{})} {
		if s.RunForTest(ctx, none) != nil || s.Do(ctx, func(model.Tx) error { return nil }) != nil || seen.n.Load() != int32(i) {
			t.Fatalf("a write with no actor: %d statements", seen.n.Load())
		}
		if s.ViewForTest(ctx, none) != nil || seen.n.Load() != int32(i)+1 {
			t.Fatalf("a read with no actor: %d statements, want its settings only", seen.n.Load())
		}
	}
	alice := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	if err := s.RunForTest(alice, none); err != nil || seen.n.Load() != 3 {
		t.Errorf("a write: %v, %d statements", err, seen.n.Load())
	}
	if err := s.ViewForTest(alice, none); err != nil || seen.n.Load() != 4 {
		t.Errorf("a read: %v, %d statements", err, seen.n.Load())
	}
	failed := false
	if err := s.RunForTest(alice, func(pgx.Tx) error {
		if !failed {
			failed = true
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	}); err != nil || seen.n.Load() != 6 {
		t.Errorf("a write run twice: %v, %d statements", err, seen.n.Load())
	}
	if seen.apart.Load() != 0 {
		t.Errorf("%d statements set the actor apart from the BEGIN", seen.apart.Load())
	}
}
