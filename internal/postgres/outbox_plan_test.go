// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
)

// A claim reads the tail of the outbox by its index and never scans the table: a scan of 100,000 rows costs 40 ms, and under
// SERIALIZABLE it reads a lock on the whole table, so every write of the app that enqueues a message would conflict with every claim.
func TestAClaimDoesNotScanTheOutboxTable(t *testing.T) {
	s := newStore(t, storetest.Resources()).(*postgres.Store)
	stop := errors.New("rolled back")
	var scans int64
	err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `INSERT INTO z0_outbox SELECT gen_random_uuid(), 'order', gen_random_uuid(), 'create', 1, NULL, now(), 'pending', 0,
			now() - g * interval '1 second', NULL, NULL, NULL FROM generate_series(1, 100000) g`); err != nil {
			return err
		}
		if _, err := tx.Exec(t.Context(), `ANALYZE z0_outbox`); err != nil {
			return err
		}
		var before int64
		const seq = `SELECT coalesce(seq_scan, 0) FROM pg_stat_xact_user_tables WHERE relname = 'z0_outbox'`
		if err := tx.QueryRow(t.Context(), seq).Scan(&before); err != nil {
			return err
		}
		if _, ok, err := s.ClaimForTest(t.Context(), tx, "r1", time.Now(), time.Minute, 10); err != nil || !ok {
			return errors.Join(errors.New("claim failed"), err)
		}
		if err := tx.QueryRow(t.Context(), seq).Scan(&scans); err != nil {
			return err
		}
		scans -= before
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if scans != 0 {
		t.Errorf("a claim scanned the table %d times", scans)
	}
}
