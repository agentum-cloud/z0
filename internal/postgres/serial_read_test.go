// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
)

// TestViewSerialRead (FlowAt P5): under WithSerialRead every read runs SERIALIZABLE READ ONLY, without it REPEATABLE READ READ ONLY; a read
// PostgreSQL aborts (40001) is a contention, for its caller to make again.
func TestViewSerialRead(t *testing.T) {
	t.Parallel()
	rs := Resources()
	s, err := postgres.New(t.Context(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	level := func(ctx context.Context) (iso, ro string) {
		t.Helper()
		if err := s.ViewForTest(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&iso, &ro)
		}); err != nil {
			t.Fatal(err)
		}
		return iso, ro
	}
	serial := postgres.WithSerialRead(t.Context())
	for page := range 2 { // two reads under one context, as two pages of a scan
		if iso, ro := level(serial); iso != "serializable" || ro != "on" {
			t.Errorf("page %d under the flag: %s, read only %s", page+1, iso, ro)
		}
	}
	if iso, ro := level(t.Context()); iso != "repeatable read" || ro != "on" {
		t.Errorf("without the flag: %s, read only %s", iso, ro)
	}
	err = s.ViewForTest(serial, func(tx pgx.Tx) error {
		_, err := tx.Exec(serial, `DO $$ BEGIN RAISE EXCEPTION 'aborted' USING ERRCODE = '40001'; END $$`)
		return err
	})
	if !errors.Is(err, model.ErrContention) {
		t.Errorf("a read aborted by 40001: %v, want model.ErrContention", err)
	}
}

// TestViewSnapshot (deferred group E, 1136; the pages of a flow's list): under WithSnapshot every read of the context runs in the one REPEATABLE
// READ READ ONLY transaction the first read began, so a row committed between two reads is not seen by the second, while a read of another
// context sees it; end ends the transaction and gives its connection back.
func TestViewSnapshot(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // it adds a table
	rs := Resources()
	pool := newDB(t, rs)
	s, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `CREATE TABLE snap_rows (n int)`); err != nil {
		t.Fatal(err)
	}
	count := func(ctx context.Context) (n int, iso string) {
		t.Helper()
		if err := s.ViewForTest(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*), current_setting('transaction_isolation') FROM snap_rows`).Scan(&n, &iso)
		}); err != nil {
			t.Fatal(err)
		}
		return n, iso
	}
	snap, end := postgres.WithSnapshot(t.Context())
	first, iso := count(snap)
	if _, err := pool.Exec(t.Context(), `INSERT INTO snap_rows VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	second, _ := count(snap)
	other, _ := count(t.Context())
	if held := pool.Stat().AcquiredConns(); first != 0 || second != 0 || iso != "repeatable read" || other != 1 || held != 1 {
		t.Errorf("under the snapshot %d then %d at %s, another read %d, %d connections held: want 0, 0, repeatable read, 1, 1", first, second, iso, other, held)
	}
	end()
	if held := pool.Stat().AcquiredConns(); held != 0 {
		t.Errorf("%d connections held after end", held)
	}
	// a serializable read is refused under a snapshot, whichever flag came first, before anything runs
	both, end := postgres.WithSnapshot(postgres.WithSerialRead(t.Context()))
	defer end()
	for name, ctx := range map[string]context.Context{"serial, then snapshot": both, "snapshot, then serial": postgres.WithSerialRead(snap)} {
		ran := false
		if err := s.ViewForTest(ctx, func(pgx.Tx) error { ran = true; return nil }); err == nil || ran {
			t.Errorf("%s: %v, the read ran %v; want it refused", name, err, ran)
		}
	}
	if held := pool.Stat().AcquiredConns(); held != 0 {
		t.Errorf("%d connections held after a refused read", held)
	}
}
