// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"os"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// TestRowsOfTheFirstReleaseBehaveAsDocumented: testdata/outbox-v0.1.0.sql holds a row of z0_outbox in each status, as v0.1.0
// wrote them; a later version must still claim, retry, bury, deliver and purge them as docs/outbox.md says.
func TestRowsOfTheFirstReleaseBehaveAsDocumented(t *testing.T) {
	db := newDB(t, storetest.Resources())
	sql, err := os.ReadFile("testdata/outbox-v0.1.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), string(sql)); err != nil {
		t.Fatal(err)
	}
	s := newStoreOver(t, db)
	const pending, expired, running, delivered, dead = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002",
		"00000000-0000-4000-8000-000000000003", "00000000-0000-4000-8000-000000000004", "00000000-0000-4000-8000-000000000005"
	at := func(h, m int) time.Time { return time.Date(2026, 11, 28, h, m, 0, 0, time.UTC) }
	do := func(fn func(tx model.Tx)) {
		t.Helper()
		if err := s.Do(t.Context(), func(tx model.Tx) error { fn(tx); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id string) (m model.Message) {
		t.Helper()
		do(func(tx model.Tx) {
			var ok bool
			if m, ok, err = tx.Message(id); !ok || err != nil {
				t.Fatalf("message %s: %v %v", id, ok, err)
			}
		})
		return m
	}
	claim := func(now time.Time) (m model.Message, ok bool) {
		t.Helper()
		do(func(tx model.Tx) {
			if m, ok, err = tx.Claim("r1", now, time.Minute); err != nil {
				t.Fatal(err)
			}
		})
		return m, ok
	}

	// the columns read as written: NULL actor and error are "", the times are what the row holds
	if m := get(pending); m.Status != model.MsgPending || m.Op != "create" || m.Version != 1 || m.Actor != "alice" || m.Attempts != 0 || !m.At.Equal(at(11, 0)) || !m.Due.Equal(at(11, 0)) || m.ClaimedBy != "" {
		t.Errorf("pending row: %+v", m)
	}
	if m := get(expired); m.Actor != "" || m.ClaimedBy != "old" || !m.ClaimedUntil.Equal(at(11, 2)) || m.Attempts != 1 {
		t.Errorf("claimed row: %+v", m)
	}
	if m := get(dead); m.Status != model.MsgDead || m.LastError != "boom" || m.Attempts != 10 {
		t.Errorf("dead row: %+v", m)
	}

	// claim at 12:00: the pending one, then the claimed one whose lease ended, in due order; not the one whose lease runs, a delivered or a dead one
	first, ok := claim(at(12, 0))
	if !ok || first.ID != pending || first.Status != model.MsgClaimed || first.Attempts != 1 || first.ClaimedBy != "r1" {
		t.Fatalf("first claim: %v %+v", ok, first)
	}
	second, ok := claim(at(12, 0))
	if !ok || second.ID != expired || second.Attempts != 2 || second.ClaimedBy != "r1" || !second.ClaimedUntil.Equal(at(12, 1)) {
		t.Fatalf("second claim, a lease that ended: %v %+v", ok, second)
	}
	if m, ok := claim(at(12, 0)); ok {
		t.Fatalf("a third claim took %+v: a lease that runs, a delivered and a dead message are not claimed", m)
	}
	// retry, bury and done of the holder; a late success delivers a dead message
	do(func(tx model.Tx) {
		if ok, err := tx.Retry(pending, "r1", at(14, 0), "later"); !ok || err != nil {
			t.Fatalf("retry: %v %v", ok, err)
		}
		if ok, err := tx.Bury(expired, "r1", "gave up"); !ok || err != nil {
			t.Fatalf("bury: %v %v", ok, err)
		}
		if ok, err := tx.Done(dead, "r1"); !ok || err != nil {
			t.Fatalf("done of a dead message: %v %v", ok, err)
		}
	})
	if m := get(pending); m.Status != model.MsgPending || !m.Due.Equal(at(14, 0)) || m.LastError != "later" || m.ClaimedBy != "" {
		t.Errorf("retried: %+v", m)
	}
	if m := get(expired); m.Status != model.MsgDead || m.LastError != "gave up" {
		t.Errorf("buried: %+v", m)
	}
	if m := get(dead); m.Status != model.MsgDelivered {
		t.Errorf("late success: %+v", m)
	}

	// the lease of the third ended at 13:00; the first, retried, is due at 14:00
	if m, ok := claim(at(13, 1)); !ok || m.ID != running || m.Attempts != 2 {
		t.Errorf("after the lease: %v %+v", ok, m)
	}

	// the housekeeping deletes delivered messages: the fixture's and the late success, no other
	do(func(tx model.Tx) {
		if n, err := tx.PurgeOutbox(at(23, 0)); n != 2 || err != nil {
			t.Errorf("purge: %d %v, want the 2 delivered", n, err)
		}
		if _, ok, _ := tx.Message(delivered); ok {
			t.Error("a delivered row stayed")
		}
	})
	// the documented SQL that runs a dead message again (docs/outbox.md)
	if _, err := db.Exec(t.Context(), `UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = $1, claimed_by = NULL, claimed_until = NULL WHERE status = 'dead'`, at(10, 0)); err != nil {
		t.Fatal(err)
	}
	if m, ok := claim(at(15, 0)); !ok || m.ID != expired || m.Attempts != 1 {
		t.Errorf("a dead message run again: %v %+v", ok, m)
	}
}
