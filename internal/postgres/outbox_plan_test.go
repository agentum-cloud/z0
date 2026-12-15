// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/jackc/pgx/v5"
)

// A claim reads the tail of the outbox by its index and never scans the table: a scan of 100,000 rows costs 40 ms, and under
// SERIALIZABLE it reads a lock on the whole table, so every write of the app that enqueues a message would conflict with every claim.
func TestAClaimDoesNotScanTheOutboxTable(t *testing.T) {
	t.Parallel()
	s := newStore(t, Resources()).(*postgres.Store)
	testdb.Runs(t, s, "h")
	stop := errors.New("rolled back")
	var scans int64
	err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), seedOutbox("now() - g * interval '1 second'")); err != nil {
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
		if _, ok, err := s.ClaimForTest(t.Context(), tx, "r1", "h", time.Now(), time.Minute); err != nil || !ok {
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

// seedOutbox is the INSERT of 100,000 pending messages due at dueAt (an expression of g, the number of the row). It names its
// columns, so a column added to the table does not break it.
func seedOutbox(dueAt string) string { return seedTagged(dueAt, "NULL") }

// seedTagged is seedOutbox with the tags column set to tags, an expression of g.
func seedTagged(dueAt, tags string) string {
	return `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at, tags, message_id, enqueued_at)
		SELECT gen_random_uuid(), 'h', 'order', gen_random_uuid(), 'create', 1, now(), 'pending', 0, ` + dueAt + `, ` + tags + `, gen_random_uuid(), clock_timestamp() FROM generate_series(1, 100000) g`
}

// claimPlan is the plan of the claim over the rows seed inserts, all due long ago, in a transaction that is rolled back.
func claimPlan(t *testing.T, seed string) (plan string) {
	t.Helper()
	s := newStore(t, Resources()).(*postgres.Store)
	stop := errors.New("rolled back")
	err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), seed); err != nil {
			return err
		}
		if _, err := tx.Exec(t.Context(), `ANALYZE z0_outbox`); err != nil {
			return err
		}
		now := time.Now()
		rows, err := tx.Query(t.Context(), `EXPLAIN `+postgres.ClaimSQLForTest(), "r1", now.Add(time.Minute), now, "h", s.InstanceForTest())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			plan += line + "\n"
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	return plan
}

// A claim with many messages due at the same instant (a bulk "run the dead messages again" sets one due time to all of them)
// takes the first by the index and sorts nothing: the index holds (due_at, id), the order of the claim. With the index on
// due_at alone the plan has a Sort node and each claim sorts every due row (57 ms at 280,000 rows, delivery 19 messages a second).
func TestAClaimOfManyEqualDueTimesSortsNothing(t *testing.T) {
	t.Parallel()
	if plan := claimPlan(t, seedOutbox("now() - interval '1 hour'")); strings.Contains(plan, "Sort") || !strings.Contains(plan, "z0_outbox_due_idx") {
		t.Errorf("the claim sorts or does not use the index of the rows to deliver:\n%s", plan)
	}
}

// The tags of a row are payload: rows that carry them, of two kinds, are claimed by the same index of (handler, due_at, id) with no
// sort, and the claim names no tag.
func TestAClaimOfRowsWithTagsUsesTheSameIndexAndSortsNothing(t *testing.T) {
	t.Parallel()
	tags := `CASE WHEN g % 2 = 0 THEN ARRAY['big'] ELSE ARRAY['a', 'b', 'a'] END`
	plan := claimPlan(t, seedTagged("now() - interval '1 hour'", tags))
	if strings.Contains(plan, "Sort") || !strings.Contains(plan, "z0_outbox_due_idx") {
		t.Errorf("the claim of rows with tags sorts or does not use the index of the rows to deliver:\n%s", plan)
	}
	if sql, _, _ := strings.Cut(postgres.ClaimSQLForTest(), "RETURNING"); strings.Contains(sql, "tags") { // it returns them, and filters by none
		t.Errorf("the claim names the tags: %s", sql)
	}
}
