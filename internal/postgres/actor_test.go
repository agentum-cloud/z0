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
		// the four keys of the audit trigger: set with the actor, each only when it has a value, and gone with the transaction
		var in, out, onlyID []*string
		keys := func(ctx context.Context, into *[]*string) {
			t.Helper()
			if err := run(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, readKeys).Scan(into) }); err != nil {
				t.Fatal(err)
			}
		}
		keys(model.WithRequestID(model.WithActor(t.Context(), model.Actor{ID: "alice", Kind: model.KindAgent, Via: "bot", Handler: "h1"}), "req-9"), &in)
		for range 3 {
			if keys(t.Context(), &out); out[0] == nil {
				break
			}
		}
		keys(alice, &onlyID)
		if got := strings.Join(deref(in), ",") + " " + strings.Join(deref(out), ",") + " " + strings.Join(deref(onlyID), ","); got != "alice,agent,bot,h1,req-9 ,,,, alice,,,," {
			t.Errorf("%s: the keys inside, after and with an actor only: %s", name, got)
		}
	}
}

// readKeys is the five settings of a transaction in one row, NULL for each one that is not set.
const readKeys = `SELECT ARRAY[NULLIF(current_setting('z0.actor', true), ''), NULLIF(current_setting('z0.kind', true), ''), NULLIF(current_setting('z0.via', true), ''),
	NULLIF(current_setting('z0.handler', true), ''), NULLIF(current_setting('z0.request_id', true), '')]`

func deref(ss []*string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		if s != nil {
			out[i] = *s
		}
	}
	return out
}

func TestTheActorIsLocalToItsTransaction(t *testing.T) {
	t.Parallel()
	rs := Resources()
	direct := newDB(t, rs)
	testTheActorIsLocalToItsTransaction(t, poolOf(t, direct, "", func(c *pgxpool.Config) { c.MaxConns = 1 }), rs)
}

func TestTheActorIsLocalToItsTransactionBehindPgBouncer(t *testing.T) {
	t.Parallel()
	rs := Resources()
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

// a write may ride a batch: each statement of it is counted too
func (*setConfigs) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (c *setConfigs) TraceBatchQuery(ctx context.Context, cn *pgx.Conn, d pgx.TraceBatchQueryData) {
	c.TraceQueryStart(ctx, cn, pgx.TraceQueryStartData{SQL: d.SQL})
}
func (*setConfigs) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// The settings of a transaction ride its BEGIN, one statement and no round trip of its own: since W6-ISO a write carries the two bounds of every
// transaction (idle_in_transaction_session_timeout, transaction_timeout) whoever acts, so a write with no actor is one such statement, and one that
// has an actor adds its own settings to the same statement; a retried write pays one per run. A read carries its own settings (and the idle bound) the same way.
func TestTheActorCostsOneStatementAndNoneWithoutAnActor(t *testing.T) {
	t.Parallel()
	rs := Resources()
	var seen setConfigs
	s, err := postgres.New(t.Context(), poolOf(t, newDB(t, rs), "", func(c *pgxpool.Config) { c.ConnConfig.Tracer = &seen }), rs)
	if err != nil {
		t.Fatal(err)
	}
	none := func(pgx.Tx) error { return nil }
	// cost is how many statements carrying a set_config f runs
	cost := func(f func() error) int32 {
		before := seen.n.Load()
		if err := f(); err != nil {
			t.Fatal(err)
		}
		return seen.n.Load() - before
	}
	for _, ctx := range []context.Context{t.Context(), model.WithActor(t.Context(), model.Actor{})} {
		if n := cost(func() error { return s.RunForTest(ctx, none) }); n != 1 {
			t.Fatalf("a write with no actor: %d statements, want the one BEGIN that carries its bounds", n)
		}
		if n := cost(func() error { return s.Do(ctx, func(model.Tx) error { return nil }) }); n != 1 {
			t.Fatalf("a Do with no actor: %d statements, want 1", n)
		}
		if n := cost(func() error { return s.ViewForTest(ctx, none) }); n != 1 {
			t.Fatalf("a read with no actor: %d statements, want its settings only", n)
		}
	}
	alice := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	if n := cost(func() error { return s.RunForTest(alice, none) }); n != 1 {
		t.Errorf("a write: %d statements, want 1 (the actor rides the BEGIN)", n)
	}
	if n := cost(func() error { return s.ViewForTest(alice, none) }); n != 1 {
		t.Errorf("a read: %d statements, want 1", n)
	}
	failed := false
	if n := cost(func() error {
		return s.RunForTest(alice, func(pgx.Tx) error {
			if !failed {
				failed = true
				return &pgconn.PgError{Code: "40001"}
			}
			return nil
		})
	}); n != 2 {
		t.Errorf("a write run twice: %d statements, want 2", n)
	}
	// a request id with no actor is in the same BEGIN (the key of the audit trigger)
	if n := cost(func() error { return s.RunForTest(model.WithRequestID(t.Context(), "req-1"), none) }); n != 1 {
		t.Errorf("a write with a request id and no actor: %d statements", n)
	}
	if seen.apart.Load() != 0 {
		t.Errorf("%d statements set the actor apart from the BEGIN", seen.apart.Load())
	}
}
