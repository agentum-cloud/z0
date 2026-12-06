// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// TestRowsOfTheFirstReleaseBehaveAsDocumented: testdata/outbox-v0.1.0.sql holds a row of z0_outbox in each status, as v0.1.0
// wrote them (never regenerated). v0.4.0 changed the table (a Breaking entry of CHANGELOG), so the rows are first run through the SQL
// of docs/outbox.md "Upgrading from v0.3.0" (testdata/upgrade-v0.3.0.sql, the same text: internal/repo checks it), on a table in the shape of v0.3.0; after it the store must claim, retry, bury,
// deliver and purge them as the page says.
func TestRowsOfTheFirstReleaseBehaveAsDocumented(t *testing.T) {
	db := newDB(t, storetest.Resources())
	const indexdef = `SELECT indexdef FROM pg_indexes WHERE indexname = 'z0_outbox_due_idx'`
	var want string
	if err := db.QueryRow(t.Context(), indexdef).Scan(&want); err != nil {
		t.Fatal(err)
	}
	const keydef = `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = 'z0_outbox'::regclass AND contype = 'p'`
	var wantKey string
	if err := db.QueryRow(t.Context(), keydef).Scan(&wantKey); err != nil {
		t.Fatal(err)
	}
	const columns = `SELECT string_agg(column_name || ' ' || data_type || ' ' || is_nullable, ', ' ORDER BY column_name) FROM information_schema.columns WHERE table_name = 'z0_outbox'`
	var wantColumns string
	if err := db.QueryRow(t.Context(), columns).Scan(&wantColumns); err != nil {
		t.Fatal(err)
	}
	// the table as v0.3.0 made it: key (id), no handler column, the index on (due_at, id)
	if _, err := db.Exec(t.Context(), `DROP INDEX z0_outbox_due_idx;
		ALTER TABLE z0_outbox DROP CONSTRAINT z0_outbox_pkey, DROP COLUMN handler, DROP COLUMN tags, ADD PRIMARY KEY (id);
		CREATE INDEX z0_outbox_due_idx ON z0_outbox (due_at, id) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]))`); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/outbox-v0.1.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), string(fixture)); err != nil {
		t.Fatal(err)
	}
	// the SQL of the page (internal/repo checks that this file is its block)
	upgrade, err := os.ReadFile("testdata/upgrade-v0.3.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	// the page: the INSERT is repeated for each handler (here "h" and "g"), the rest runs once
	i := strings.Index(string(upgrade), "INSERT INTO")
	j := i + strings.Index(string(upgrade)[i:], ";\n") + 1
	insert, repeat := string(upgrade)[i:j], "-- repeat the INSERT for each other handler, then:"
	if i < 0 || j <= i || !strings.Contains(string(upgrade), repeat) {
		t.Fatal("testdata/upgrade-v0.3.0.sql lost its INSERT or the line that says to repeat it")
	}
	sql := strings.Replace(string(upgrade), repeat, strings.ReplaceAll(insert, "<handler>", "g"), 1)
	if _, err := db.Exec(t.Context(), strings.ReplaceAll(sql, "<handler>", "h")); err != nil {
		t.Fatalf("the documented upgrade: %v", err)
	}
	if got := ""; db.QueryRow(t.Context(), keydef).Scan(&got) != nil || got != wantKey {
		t.Errorf("the primary key after the documented upgrade is %s, the DDL of z0 makes %s", got, wantKey)
	}
	if got := ""; db.QueryRow(t.Context(), indexdef).Scan(&got) != nil || got != want {
		t.Errorf("the index after the documented upgrade is\n%s\nthe DDL of z0 makes\n%s", got, want)
	}

	if got := ""; db.QueryRow(t.Context(), columns).Scan(&got) != nil || got != wantColumns {
		t.Errorf("the columns after the documented upgrade are\n%s\nthe DDL of z0 makes\n%s", got, wantColumns)
	}

	s := newStoreOver(t, db)
	const pending, expired, running, delivered, dead = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002",
		"00000000-0000-4000-8000-000000000003", "00000000-0000-4000-8000-000000000004", "00000000-0000-4000-8000-000000000005"
	at := func(h, m int) time.Time { return time.Date(2026, 11, 28, h, m, 0, 0, time.UTC) }
	now := time.Now()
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
			if m, ok, err = tx.Message(id, "h"); !ok || err != nil {
				t.Fatalf("message %s: %v %v", id, ok, err)
			}
		})
		return m
	}
	claim := func(at time.Time) (m model.Message, ok bool) {
		t.Helper()
		do(func(tx model.Tx) {
			if m, ok, err = tx.Claim("r1", "h", at, time.Minute); err != nil {
				t.Fatal(err)
			}
		})
		return m, ok
	}

	// the columns read as written (a NULL actor is ""), what was in flight is pending with no attempt spent, a dead row stays dead, a delivered one is gone
	if m := get(pending); m.Status != model.MsgPending || m.Op != "create" || m.Version != 1 || m.Actor != "alice" || m.Attempts != 0 || !m.At.Equal(at(11, 0)) || m.ClaimedBy != "" {
		t.Errorf("pending row: %+v", m)
	}
	if m := get(expired); m.Status != model.MsgPending || m.Actor != "" || m.Attempts != 0 || m.ClaimedBy != "" {
		t.Errorf("row that was claimed: %+v", m)
	}
	if m := get(dead); m.Status != model.MsgDead || m.LastError != "boom" || m.Attempts != 10 {
		t.Errorf("dead row: %+v", m)
	}
	do(func(tx model.Tx) {
		for _, h := range []string{"h", "g"} {
			if _, ok, _ := tx.Message(delivered, h); ok {
				t.Errorf("a delivered row survived the upgrade for %s", h)
			}
		}
		// the second handler has its own row of each message that was in flight or dead
		for _, id := range []string{pending, expired, running, dead} {
			m, ok, err := tx.Message(id, "g")
			if err != nil || !ok || (id != dead && m.Status != model.MsgPending) || (id == dead && m.Status != model.MsgDead) {
				t.Errorf("handler g, message %s: %v %v %+v", id, ok, err, m)
			}
		}
	})

	// the three that were in flight are claimed in order; a dead one is not
	for i, want := range []string{pending, expired, running} {
		if m, ok := claim(now.Add(time.Hour)); !ok || m.ID != want || m.Attempts != 1 || m.ClaimedBy != "r1" {
			t.Fatalf("claim %d: %v %+v, want %s", i+1, ok, m, want)
		}
	}
	if m, ok := claim(now.Add(time.Hour)); ok {
		t.Fatalf("a fourth claim took %+v: a dead message is not claimed", m)
	}
	// retry, bury and done of the holder; a late success delivers a dead message
	do(func(tx model.Tx) {
		if ok, err := tx.Retry(pending, "h", "r1", now.Add(3*time.Hour), "later"); !ok || err != nil {
			t.Fatalf("retry: %v %v", ok, err)
		}
		if ok, err := tx.Bury(expired, "h", "r1", "gave up"); !ok || err != nil {
			t.Fatalf("bury: %v %v", ok, err)
		}
		if ok, err := tx.Done(dead, "h", "r1"); !ok || err != nil {
			t.Fatalf("done of a dead message: %v %v", ok, err)
		}
	})
	if m := get(pending); m.Status != model.MsgPending || m.LastError != "later" || m.ClaimedBy != "" {
		t.Errorf("retried: %+v", m)
	}
	if m := get(expired); m.Status != model.MsgDead || m.LastError != "gave up" {
		t.Errorf("buried: %+v", m)
	}
	if m := get(dead); m.Status != model.MsgDelivered {
		t.Errorf("late success: %+v", m)
	}

	// the housekeeping deletes delivered messages, here the late success, no other
	do(func(tx model.Tx) {
		if n, err := tx.PurgeOutbox(now); n != 1 || err != nil {
			t.Errorf("purge: %d %v, want the 1 delivered", n, err)
		}
	})
	// the documented SQL that runs a dead message again (docs/outbox.md)
	if _, err := db.Exec(t.Context(), `UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = $1, claimed_by = NULL, claimed_until = NULL WHERE id = $2 AND handler = 'h'`, at(10, 0), expired); err != nil {
		t.Fatal(err)
	}
	if m, ok := claim(now.Add(time.Hour)); !ok || m.ID != expired || m.Attempts != 1 {
		t.Errorf("a dead message run again: %v %+v", ok, m)
	}
}

// A row born dead with last_error match_failed (z0.Wrote: the Match of its handler failed) is an alarm for the operator, never a message: the
// Match is the handler's filter, so delivering the row would deliver an event the filter never approved. The "run all the dead rows again" SQL of
// docs/outbox.md (the line is read from the page and run) leaves it dead, and a claim never takes it even when something else (a hand-made UPDATE
// of that one row) has set it pending. An ordinary dead row runs again as before.
func TestAMatchFailedRowIsNeverDeliverable(t *testing.T) {
	s := newStore(t, storetest.Resources()).(*postgres.Store)
	at := time.Now().UTC().Add(-time.Hour)
	row := func(status, lastError string) model.Message {
		return model.Message{Handler: "h", Status: status, LastError: lastError, Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: at}}
	}
	failed, boom := row(model.MsgDead, "match_failed"), row(model.MsgDead, "boom")
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		return tx.(interface{ EnqueueAll([]model.Message) error }).EnqueueAll([]model.Message{failed, boom})
	}); err != nil {
		t.Fatal(err)
	}
	// claim asks an hour ahead: the now() of the database in the requeue may be ahead of this clock
	claim := func() (m model.Message, ok bool) {
		t.Helper()
		if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = tx.Claim("r1", "h", time.Now().Add(time.Hour), time.Minute)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return m, ok
	}
	status := func(id string) (st string) {
		t.Helper()
		if err := s.View(t.Context(), func(tx model.Tx) error {
			m, ok, err := tx.Message(id, "h")
			st = m.Status
			if !ok {
				t.Fatalf("no row %s: %v", id, err)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if m, ok := claim(); ok {
		t.Fatalf("a dead row was claimed: %+v", m)
	}
	all, err := os.ReadFile("testdata/requeue-dead.sql") // the line of docs/outbox.md that runs every dead row again (internal/repo checks it is there)
	if err != nil {
		t.Fatal(err)
	}
	err = s.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), string(all)); return err })
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := claim(); !ok || m.ID != boom.ID {
		t.Fatalf("the claim after the requeue took %v %+v, want the ordinary dead row", ok, m)
	}
	if st := status(failed.ID); st != model.MsgDead {
		t.Errorf("the page's requeue of every dead row made the match_failed row %s", st)
	}
	// whatever sets it pending (a hand-made UPDATE of that row), the claim leaves it
	err = s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = now() WHERE id = $1`, failed.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := claim(); ok {
		t.Fatalf("a pending match_failed row was claimed: %+v", m)
	}
}

// A handler whose error reads exactly match_failed must not make its own row undeliverable: Retry and Bury keep the text with a prefix, so only
// z0.Wrote writes the sentinel. The row stays claimable after the retry, and the page's requeue of dead rows runs it again after the burial.
func TestAHandlerErrorNamedMatchFailedIsNotTheSentinel(t *testing.T) {
	s := newStore(t, storetest.Resources()).(*postgres.Store)
	now := time.Now().UTC().Add(time.Hour) // ahead of the clock of the database, as in the test above
	m := model.Message{Handler: "h", Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: now.Add(-2 * time.Hour)}}
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Enqueue(m) }); err != nil {
		t.Fatal(err)
	}
	// what the runner does with a handler that fails (internal/outbox may not be imported here: it is a higher layer): claim, then Retry or Bury with the error text
	step := func(end func(tx model.Tx) (bool, error)) {
		t.Helper()
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			if _, ok, err := tx.Claim("r1", "h", now, time.Minute); !ok || err != nil {
				t.Fatalf("claim: %v %v", ok, err)
			}
			held, err := end(tx)
			if !held {
				t.Fatal("the runner does not hold the row")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	last := func() (got model.Message) {
		t.Helper()
		if err := s.View(t.Context(), func(tx model.Tx) (err error) { got, _, err = tx.Message(m.ID, "h"); return err }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	const want = "handler: " + model.MatchFailedError
	step(func(tx model.Tx) (bool, error) {
		return tx.Retry(m.ID, "h", "r1", now.Add(time.Second), model.MatchFailedError)
	})
	if got := last(); got.Status != model.MsgPending || got.LastError != want {
		t.Fatalf("after the retry: %+v, want pending with last_error %q", got, want)
	}
	now = now.Add(time.Hour) // past the retry's due time: the claim of step takes the row again, so it is claimable
	step(func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, "h", "r1", model.MatchFailedError) })
	if got := last(); got.Status != model.MsgDead || got.LastError != want {
		t.Fatalf("after the burial: %+v, want dead with last_error %q", got, want)
	}
	all, err := os.ReadFile("testdata/requeue-dead.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), string(all)); return err }); err != nil {
		t.Fatal(err)
	}
	if got := last(); got.Status != model.MsgPending {
		t.Errorf("the page's requeue left the buried row %s: a handler error must not be the sentinel", got.Status)
	}
}

// An empty list of tags is stored as NULL, as docs/outbox.md says: a read cannot tell, so the column is asked.
func TestAnEmptyListOfTagsIsStoredAsNULL(t *testing.T) {
	s := newStore(t, storetest.Resources()).(*postgres.Store)
	m := model.Message{Handler: "h", Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: model.OpCreate, Version: 1, At: time.Now(), Tags: []string{}}}
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Enqueue(m) }); err != nil {
		t.Fatal(err)
	}
	var null bool
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), `SELECT tags IS NULL FROM z0_outbox`).Scan(&null)
	}); err != nil || !null {
		t.Errorf("tags IS NULL = %v, %v, want true", null, err)
	}
}
