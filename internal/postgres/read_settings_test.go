// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func settingsOf(t *testing.T, ctx context.Context, tx pgx.Tx) (jit, plan, timeout string) {
	t.Helper()
	const q = `SELECT current_setting('jit'), current_setting('plan_cache_mode'), current_setting('statement_timeout')`
	if err := tx.QueryRow(ctx, q).Scan(&jit, &plan, &timeout); err != nil {
		t.Fatal(err)
	}
	return
}

// Every read, with an actor or without, runs with no JIT, a plan for its own values and the statement timeout of the list; a write is
// left as the database has it, and nothing outlasts the transaction.
func TestEveryReadRunsWithNoJitCustomPlansAndAStatementTimeout(t *testing.T) {
	t.Parallel()
	rs := Resources()
	db := newDB(t, rs)
	var own string // the database's own statement_timeout, which a write keeps
	if err := db.QueryRow(t.Context(), `SELECT current_setting('statement_timeout')`).Scan(&own); err != nil {
		t.Fatal(err)
	}
	s, err := postgres.New(t.Context(), db, rs)
	if err != nil {
		t.Fatal(err)
	}
	alice := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	for name, ctx := range map[string]context.Context{"anonymous": t.Context(), "with an actor": alice} {
		var jit, plan, timeout string
		if err := s.ViewForTest(ctx, func(tx pgx.Tx) error { jit, plan, timeout = settingsOf(t, ctx, tx); return nil }); err != nil {
			t.Fatal(err)
		}
		if jit != "off" || plan != "force_custom_plan" || timeout != "5s" {
			t.Errorf("%s: jit %q, plan_cache_mode %q, statement_timeout %q", name, jit, plan, timeout)
		}
	}
	s.ListTimeout = func(context.Context) time.Duration { return 250 * time.Millisecond }
	var timeout string
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error { _, _, timeout = settingsOf(t, t.Context(), tx); return nil }); err != nil {
		t.Fatal(err)
	}
	if timeout != "250ms" {
		t.Errorf("statement_timeout %q, want 250ms from the hook", timeout)
	}
	var jit, plan, wtimeout string
	if err := s.RunForTest(alice, func(tx pgx.Tx) error { jit, plan, wtimeout = settingsOf(t, alice, tx); return nil }); err != nil {
		t.Fatal(err)
	}
	if jit == "off" || plan == "force_custom_plan" || wtimeout != own || own == "5s" || own == "250ms" {
		t.Errorf("a write: jit %q, plan_cache_mode %q, statement_timeout %q", jit, plan, wtimeout)
	}
}

// A statement past the timeout is cancelled by the database (57014), and the read answers model.ErrTimeout, which wraps the database's
// error; a read the client cancels is not one.
func TestAReadPastTheTimeoutIsACancelledStatement(t *testing.T) {
	t.Parallel()
	rs := Resources()
	s, err := postgres.New(t.Context(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	s.ListTimeout = func(context.Context) time.Duration { return 100 * time.Millisecond }
	err = s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `SELECT pg_sleep(2)`)
		return err
	})
	if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "57014" {
		t.Errorf("%v, want SQLSTATE 57014", err)
	}
	if !errors.Is(err, model.ErrTimeout) {
		t.Errorf("%v is not model.ErrTimeout", err)
	}
	s.ListTimeout = nil // the default of 5 s: only the client's own deadline stops this read
	gone, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err = s.ViewForTest(gone, func(tx pgx.Tx) error {
		_, err := tx.Exec(gone, `SELECT pg_sleep(2)`)
		return err
	})
	if err == nil || errors.Is(err, model.ErrTimeout) {
		t.Errorf("a read the client cancelled: %v, want an error that is no timeout", err)
	}
}
