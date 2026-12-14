// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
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
