// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// rowsOf returns the row of m for handler: the same event, one row per handler.
func rowsOf(m model.Message, handler string) model.Message {
	m.Handler = handler
	return m
}

func claimFor(t *testing.T, s model.Store, runner, handler string, now time.Time) (m model.Message, ok bool) {
	t.Helper()
	testdb.Runs(t, s, append(slices.Clone(suiteHandlers), handler)...) // the claim is fenced by the instance of s, which runs handler too
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		m, ok, err = testdb.Claim(tx, runner, handler, now, lease)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return m, ok
}

func peekFor(t *testing.T, s model.Store, id, handler string) model.Message {
	t.Helper()
	var m model.Message
	var ok bool
	if err := s.View(t.Context(), func(tx model.Tx) (err error) {
		m, ok, err = tx.Message(id, handler)
		return err
	}); err != nil || !ok {
		t.Fatalf("Message(%s, %s) = %v, %v", id, handler, ok, err)
	}
	return m
}

// oneRowPerHandler: a write with two handlers leaves two rows in one commit, and an aborted write none.
func oneRowPerHandler(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"), rowsOf(m, "b"))
	for _, h := range []string{"a", "b"} {
		if got := peekFor(t, s, m.ID, h); got.Handler != h || got.Status != model.MsgPending || got.Attempts != 0 {
			t.Errorf("row of %s = %+v", h, got)
		}
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error { // a second row of one (id, handler) is refused
		return tx.EnqueueAll([]model.Message{rowsOf(m, "a")})
	}); err == nil {
		t.Error("a second row of the same (id, handler) was accepted")
	}
	abort := message("update", t0)
	stop := errors.New("abort")
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if err := tx.EnqueueAll([]model.Message{rowsOf(abort, "a")}); err != nil {
			return err
		}
		if err := tx.EnqueueAll([]model.Message{rowsOf(abort, "b")}); err != nil {
			return err
		}
		return stop
	}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	for _, h := range []string{"a", "b"} {
		if err := s.View(t.Context(), func(tx model.Tx) error {
			if _, ok, _ := tx.Message(abort.ID, h); ok {
				t.Errorf("an aborted write left the row of %s", h)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// claimOfOneHandler: a claim of handler a never returns the row of b, and what a does to its row leaves b's alone.
func claimOfOneHandler(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "b"))
	if _, ok := claimFor(t, s, "r1", "a", t0); ok {
		t.Fatal("the claim of a took the row of b")
	}
	enqueue(t, s, rowsOf(m, "a"))
	got, ok := claimFor(t, s, "r1", "a", t0)
	if !ok || got.Handler != "a" || got.ID != m.ID {
		t.Fatalf("claim of a = %+v, %v", got, ok)
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, "a", "r1", "boom") }); peekFor(t, s, m.ID, "b").Status != model.MsgPending {
		t.Error("the burial of a's row touched b's")
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "a", "r1") }); peekFor(t, s, m.ID, "b").Status != model.MsgPending {
		t.Error("Done of a's row delivered b's")
	}
	if b, ok := claimFor(t, s, "r2", "b", t0); !ok || b.Handler != "b" || b.Attempts != 1 {
		t.Errorf("claim of b = %+v, %v", b, ok)
	}
	if peekFor(t, s, m.ID, "a").Status != model.MsgDelivered { // the Done above
		t.Error("the claim of b touched a's row")
	}
}

// waitIsNoFailure: Wait of the holder puts the row back pending at the new due time with the attempt given back; Wait of
// a runner that does not hold it changes nothing.
func waitIsNoFailure(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"))
	if _, ok := claimFor(t, s, "r1", "a", t0); !ok {
		t.Fatal("no claim")
	}
	later := t0.Add(time.Hour)
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Wait(m.ID, "a", "r2", later) }) {
		t.Error("Wait of a runner that does not hold the row matched it")
	}
	if got := peekFor(t, s, m.ID, "a"); got.Status != model.MsgClaimed || got.Attempts != 1 || got.ClaimedBy != "r1" {
		t.Errorf("a stale Wait changed the row: %+v", got)
	}
	if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Wait(m.ID, "a", "r1", later) }) {
		t.Fatal("Wait of the holder matched nothing")
	}
	got := peekFor(t, s, m.ID, "a")
	if got.Status != model.MsgPending || got.Attempts != 0 || !got.Due.Equal(later) || got.ClaimedBy != "" || got.LastError != "" {
		t.Errorf("after Wait: %+v", got)
	}
	if _, ok := claimFor(t, s, "r1", "a", t0.Add(time.Minute)); ok {
		t.Error("a waiting row was claimed before its time")
	}
	if g, ok := claimFor(t, s, "r1", "a", later); !ok || g.Attempts != 1 {
		t.Errorf("claim at the time of the wait = %+v, %v", g, ok)
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Wait(m.ID, "a", "r1", later) }); peekFor(t, s, m.ID, "a").Attempts != 0 {
		t.Error("Wait did not give the attempt back a second time")
	}
}

// twoRunnersTwoRows: two runners of one handler that claim before either ends take two different rows.
func twoRunnersTwoRows(t *testing.T, s model.Store) {
	m1, m2 := message("create", t0), message("update", t0.Add(time.Second))
	enqueue(t, s, rowsOf(m1, "a"), rowsOf(m2, "a"))
	a, ok1 := claimFor(t, s, "r1", "a", t0.Add(time.Minute))
	b, ok2 := claimFor(t, s, "r2", "a", t0.Add(time.Minute))
	if !ok1 || !ok2 || a.ID == b.ID {
		t.Errorf("two claims took %v (%v) and %v (%v)", a.ID, ok1, b.ID, ok2)
	}
	if _, ok := claimFor(t, s, "r3", "a", t0.Add(time.Minute)); ok {
		t.Error("a third claim found a row")
	}
}

// purgePerRow: the purge forgets a delivered row, not the other rows of its event: the id alone does not name a row.
func purgePerRow(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"), rowsOf(m, "b"))
	if _, ok := claimFor(t, s, "r1", "a", t0); !ok {
		t.Fatal("nothing claimed")
	}
	finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "a", "r1") })
	var n int
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) { n, err = tx.PurgeOutbox(t0.Add(24 * time.Hour)); return err }); err != nil || n != 1 {
		t.Fatalf("PurgeOutbox = %d, %v, want the one delivered row", n, err)
	}
	if got := peekFor(t, s, m.ID, "b"); got.Status != model.MsgPending {
		t.Errorf("row of b after the purge of a's: %+v", got)
	}
	_ = s.View(t.Context(), func(tx model.Tx) error {
		if _, ok, _ := tx.Message(m.ID, "a"); ok {
			t.Error("the delivered row of a stayed")
		}
		return nil
	})
}

// endOfAClaimIsOfItsRow: one runner holds the rows a and b of an event; Retry, Wait and Bury of a's row leave b's claimed. The
// holder guard alone does not say it, a runner may hold both: each statement names the handler.
func endOfAClaimIsOfItsRow(t *testing.T, s model.Store) {
	var ms [3]model.Message
	for i := range ms {
		ms[i] = message("create", t0.Add(time.Duration(i)*time.Second))
		enqueue(t, s, rowsOf(ms[i], "a"), rowsOf(ms[i], "b"))
	}
	for _, h := range []string{"a", "b"} {
		for range ms {
			if _, ok := claimFor(t, s, "r1", h, t0.Add(time.Minute)); !ok {
				t.Fatalf("nothing claimed for %s", h)
			}
		}
	}
	later := t0.Add(time.Hour)
	for i, end := range []func(tx model.Tx) (bool, error){
		func(tx model.Tx) (bool, error) { return tx.Retry(ms[0].ID, "a", "r1", later, "x") },
		func(tx model.Tx) (bool, error) { return tx.Wait(ms[1].ID, "a", "r1", later) },
		func(tx model.Tx) (bool, error) { return tx.Bury(ms[2].ID, "a", "r1", "x") },
	} {
		if !finish(t, s, end) {
			t.Fatalf("end %d of a's row did not hold", i)
		}
		if got := peekFor(t, s, ms[i].ID, "b"); got.Status != model.MsgClaimed || got.ClaimedBy != "r1" || got.Attempts != 1 {
			t.Errorf("end %d of a's row changed b's: %+v", i, got)
		}
	}
}
