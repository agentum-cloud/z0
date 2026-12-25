// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// A retried row that keeps failing is dead again after Max more claims (Lean retry_bounded): the requeue gives the attempts back, it does not lift the bound.
func TestARetriedRowIsDeadAgainAfterMaxMoreFailures(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	if err := a.st.Requeue(t.Context(), a.judged(dead[0])); err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := outbox.New(a.st, "h", func(context.Context, model.Message) error { calls++; return errors.New("boom") })
	r.Max = 3
	clock := time.Now()
	r.Now = func() time.Time { clock = clock.Add(time.Hour); return clock } // every step is past the due time of the last failure
	for i := 0; i < 20 && a.statusOf(dead[0]) != "dead"; i++ {
		if _, err := r.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if s := a.statusOf(dead[0]); s != "dead" || calls != 3 {
		t.Errorf("after the requeue the row is %s after %d deliveries, want dead after 3 (Max)", s, calls)
	}
	if j := a.judged(dead[0]); j.Attempts != 3 || j.LastError == nil || *j.LastError != "boom" {
		t.Errorf("the row is %+v, want 3 attempts and the last error", j)
	}
}

// The purge deletes at most model.PurgeBatch rows in a transaction and says how many; a caller asks again until fewer go, and the dead and
// the not yet delivered rows stay.
func TestThePurgeDeletesInBatches(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	extra := 5
	if _, err := a.db.Exec(t.Context(), `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at)
		SELECT gen_random_uuid(), 'h', 'order', gen_random_uuid(), 'create', 1, now() - interval '30 days', 'delivered', 1, now() FROM generate_series(1, $1::int)`, model.PurgeBatch+extra); err != nil {
		t.Fatal(err)
	}
	_, keep := a.rows("dead", "h")
	purge := func() (n int) {
		if err := a.st.ReadCommitted(t.Context(), func(tx model.OutboxTx) (err error) { n, err = tx.PurgeOutbox(time.Now()); return err }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if first, second, third := purge(), purge(), purge(); first != model.PurgeBatch || second != extra || third != 0 {
		t.Errorf("three purges deleted %d, %d and %d rows, want %d, %d and 0", first, second, third, model.PurgeBatch, extra)
	}
	if a.statusOf(keep[0]) != "dead" || a.total() != 1 {
		t.Errorf("after the purges: the dead row is %s and %d rows are left, want dead and 1", a.statusOf(keep[0]), a.total())
	}
}

// The version of the view, the ETag of the record, is derived from attempts and the status, so a retry changes it (RFC 9110, 8.8.3).
func TestTheViewVersionChangesWithARetry(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	_, dead := a.rows("dead", "h")
	version := func() (v int64) {
		if err := a.db.QueryRow(t.Context(), `SELECT version FROM outbox_messages WHERE id = $1::uuid`, dead[0]).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	if err := a.st.Requeue(t.Context(), a.judged(dead[0])); err != nil {
		t.Fatal(err)
	}
	if after := version(); after == before {
		t.Errorf("the version is %d before and after a retry", before)
	}
}
