// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

const lease = time.Minute

// RunOutbox runs the tests of the outbox contract over the Store that mk returns; the Store must keep model.OutboxTable.
// The tests carry the names of the laws of the outbox they check.
func RunOutbox(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	for name, fn := range map[string]func(*testing.T, model.Store){
		"WriteHasMessage":             writeHasMessage,
		"NoMessageWithoutWrite":       noMessageWithoutWrite,
		"ClaimExclusive":              claimExclusive,
		"LeaseExpires":                leaseExpires,
		"RetryBounded":                retryBounded,
		"DoneRetryBuryAreOfTheHolder": ofTheHolder,
		"EarliestDueFirst":            earliestDueFirst,
		"Purge":                       purge,
		"ReadOnly":                    outboxReadOnly,
		"ClaimRace":                   claimRace,
		"LeaseEndedOnTheLastAttempt":  leaseEndedOnTheLastAttempt,
		"ErrorTextOfAnyBytes":         errorTextOfAnyBytes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, mk(t, Resources())) })
	}
}

func message(op string, at time.Time) model.Message {
	return model.Message{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: op, Version: 3, Actor: "alice", At: at}
}

func enqueue(t *testing.T, s model.Store, ms ...model.Message) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for _, m := range ms {
			if err := tx.Enqueue(m); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func claim(t *testing.T, s model.Store, runner string, now time.Time, max int) (m model.Message, ok bool) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		m, ok, err = tx.Claim(runner, now, lease, max)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return m, ok
}

// finish runs one of Done, Retry, Bury and says whether the runner held the message.
func finish(t *testing.T, s model.Store, f func(tx model.Tx) (bool, error)) (held bool) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		held, err = f(tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return held
}

func peek(t *testing.T, s model.Store, id string) model.Message {
	t.Helper()
	var m model.Message
	var ok bool
	if err := s.View(t.Context(), func(tx model.Tx) (err error) {
		m, ok, err = tx.Message(id)
		return err
	}); err != nil || !ok {
		t.Fatalf("Message(%s) = %v, %v", id, ok, err)
	}
	return m
}

// writeHasMessage and written_message_starts_pending: the message is there after the commit, with what the write
// carried, pending, no attempt, due at the write's time.
func writeHasMessage(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	got := peek(t, s, m.ID)
	want := m
	want.Status, want.Attempts, want.Due = model.MsgPending, 0, t0
	if got != want {
		t.Errorf("message = %+v, want %+v", got, want)
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Enqueue(m) }); err == nil {
		t.Error("the same message id was enqueued twice")
	}
}

// noMessageWithoutWrite: a transaction that fails leaves no message.
func noMessageWithoutWrite(t *testing.T, s model.Store) {
	m := message("create", t0)
	boom := errors.New("boom")
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if err := tx.Enqueue(m); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if err := s.View(t.Context(), func(tx model.Tx) error {
		if _, ok, err := tx.Message(m.ID); ok || err != nil {
			t.Errorf("the message of a rolled back transaction is there: %v, %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := claim(t, s, "r1", t0.Add(time.Hour), 3); ok {
		t.Error("a runner claimed the message of a rolled back transaction")
	}
}

// claimExclusive: while its lease runs a message is held by one runner; nothing is claimed before it is due.
func claimExclusive(t *testing.T, s model.Store) {
	m := message("create", t0.Add(time.Second))
	enqueue(t, s, m)
	if _, ok := claim(t, s, "r1", t0, 3); ok {
		t.Fatal("a message was claimed before it was due")
	}
	got, ok := claim(t, s, "r1", t0.Add(time.Second), 3)
	if !ok || got.ID != m.ID || got.Status != model.MsgClaimed || got.Attempts != 1 || got.ClaimedBy != "r1" || !got.ClaimedUntil.Equal(t0.Add(time.Second+lease)) {
		t.Fatalf("claim = %+v, %v", got, ok)
	}
	if _, ok := claim(t, s, "r2", t0.Add(30*time.Second), 3); ok {
		t.Error("a second runner took a message under a live lease")
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "r2") }) {
		t.Error("a runner that does not hold the message marked it delivered")
	}
}

// leaseExpires: after the lease a second runner takes the message, and the first runner no longer holds it.
func leaseExpires(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	claim(t, s, "r1", t0, 3)
	got, ok := claim(t, s, "r2", t0.Add(lease), 3)
	if !ok || got.ID != m.ID || got.ClaimedBy != "r2" || got.Attempts != 2 {
		t.Fatalf("claim after the lease = %+v, %v", got, ok)
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "r1") }) {
		t.Error("the first runner still held the message")
	}
	if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "r2") }) {
		t.Error("the second runner did not hold the message")
	}
	if peek(t, s, m.ID).Status != model.MsgDelivered {
		t.Error("the message is not delivered")
	}
}

// retryBounded and terminates: a message that always fails is claimed max times, then dead, and never again; a
// message whose runner died on its last attempt becomes dead when the lease ends.
func retryBounded(t *testing.T, s model.Store) {
	const max = 3
	m := message("create", t0)
	enqueue(t, s, m)
	now := t0
	for i := 1; i <= max; i++ {
		got, ok := claim(t, s, "r1", now, max)
		if !ok || got.Attempts != i {
			t.Fatalf("claim %d = %+v, %v", i, got, ok)
		}
		due := now.Add(time.Duration(i*i*i*i) * time.Second)
		if i < max {
			if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Retry(m.ID, "r1", due, "failed") }) {
				t.Fatal("Retry: not held")
			}
			if p := peek(t, s, m.ID); p.Status != model.MsgPending || !p.Due.Equal(due) || p.LastError != "failed" || p.ClaimedBy != "" {
				t.Fatalf("after Retry %d: %+v", i, p)
			}
			if _, ok := claim(t, s, "r1", due.Add(-time.Second), max); ok {
				t.Fatal("claimed before the back-off ended")
			}
			now = due
		} else if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, "r1", "gave up") }) {
			t.Fatal("Bury: not held")
		}
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgDead || p.LastError != "gave up" {
		t.Fatalf("after Bury: %+v", p)
	}
	if _, ok := claim(t, s, "r2", now.Add(24*time.Hour), max); ok {
		t.Error("a dead message was claimed")
	}

	// the runner died on the last attempt: the lease ends, the message is dead and not claimed
	d := message("delete", t0)
	enqueue(t, s, d)
	for i := range max {
		if _, ok := claim(t, s, "r1", t0.Add(time.Duration(i)*lease), max); !ok {
			t.Fatalf("claim %d of the message that is never ended", i+1)
		}
	}
	if _, ok := claim(t, s, "r2", t0.Add(max*lease), max); ok {
		t.Error("a message past its last attempt was claimed")
	}
	if p := peek(t, s, d.ID); p.Status != model.MsgDead {
		t.Errorf("a message whose last lease ended is %q, want dead", p.Status)
	}
}

// ofTheHolder: Retry and Bury, like Done, change only the message a runner holds.
func ofTheHolder(t *testing.T, s model.Store) {
	m := message("patch", t0)
	enqueue(t, s, m)
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Retry(m.ID, "r1", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, "r1", "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "r1") }) {
		t.Error("a runner changed a pending message it does not hold")
	}
	claim(t, s, "r1", t0, 3)
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Retry(m.ID, "r2", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, "r2", "x") }) {
		t.Error("a runner changed a message another one holds")
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgClaimed || p.ClaimedBy != "r1" {
		t.Errorf("message = %+v", p)
	}
}

func earliestDueFirst(t *testing.T, s model.Store) {
	late, early := message("create", t0.Add(2*time.Second)), message("create", t0.Add(time.Second))
	enqueue(t, s, late, early)
	for _, want := range []string{early.ID, late.ID} {
		if got, ok := claim(t, s, "r1", t0.Add(time.Hour), 3); !ok || got.ID != want {
			t.Fatalf("claimed %v (%v), want %s", got.ID, ok, want)
		}
	}
}

// purge forgets the delivered messages written before the time, and only those.
func purge(t *testing.T, s model.Store) {
	old, fresh, pending := message("create", t0), message("create", t0.Add(48*time.Hour)), message("create", t0.Add(time.Hour))
	enqueue(t, s, old, fresh)
	for range 2 {
		m, _ := claim(t, s, "r1", t0.Add(72*time.Hour), 3)
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, "r1") })
	}
	enqueue(t, s, pending)
	var n int
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		n, err = tx.PurgeOutbox(t0.Add(24 * time.Hour))
		return err
	}); err != nil || n != 1 {
		t.Fatalf("PurgeOutbox = %d, %v, want 1", n, err)
	}
	_ = s.View(t.Context(), func(tx model.Tx) error {
		for id, want := range map[string]bool{old.ID: false, fresh.ID: true, pending.ID: true} {
			if _, ok, _ := tx.Message(id); ok != want {
				t.Errorf("message %s kept = %v, want %v", id, ok, want)
			}
		}
		return nil
	})
}

func outboxReadOnly(t *testing.T, s model.Store) {
	err := s.View(t.Context(), func(tx model.Tx) error { return tx.Enqueue(message("create", t0)) })
	if !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("Enqueue in a View = %v, want ErrReadOnly", err)
	}
	err = s.View(t.Context(), func(tx model.Tx) error { _, _, err := tx.Claim("r1", t0, lease, 3); return err })
	if !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("Claim in a View = %v, want ErrReadOnly", err)
	}
}

// claimRace: eight runners claim 200 messages at once under a lease that does not end; each message is held by one
// runner, so a handler that counts the ids it gets sees every id once.
func claimRace(t *testing.T, s model.Store) {
	const total, runners = 200, 8
	ids := map[string]bool{}
	var ms []model.Message
	for range total {
		m := message("create", t0)
		ids[m.ID] = true
		ms = append(ms, m)
	}
	enqueue(t, s, ms...)
	var (
		mu   sync.Mutex
		seen = map[string]int{}
		wg   sync.WaitGroup
	)
	for r := range runners {
		wg.Go(func() {
			runner := string(rune('a' + r))
			for {
				var m model.Message
				var ok bool
				err := s.Do(t.Context(), func(tx model.Tx) (err error) { m, ok, err = tx.Claim(runner, t0, lease, 3); return err })
				if errors.Is(err, model.ErrContention) {
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				if !ok {
					return
				}
				mu.Lock()
				seen[m.ID]++
				mu.Unlock()
				if err := s.Do(t.Context(), func(tx model.Tx) error { _, err := tx.Done(m.ID, runner); return err }); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	if len(seen) != total {
		t.Errorf("%d messages were claimed, want %d", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 || !ids[id] {
			t.Errorf("message %s was claimed %d times", id, n)
		}
	}
}

// leaseEndedOnTheLastAttempt: a runner died on the last attempt and left the message claimed; the next runner that takes it
// after the lease ends buries it and does not call the handler (stuck_iff_final).
func leaseEndedOnTheLastAttempt(t *testing.T, s model.Store) {
	m := message("delete", t0)
	enqueue(t, s, m)
	const max = 2
	for i := range max {
		if _, ok := claim(t, s, "dead", t0.Add(time.Duration(i)*lease), max); !ok {
			t.Fatalf("claim %d", i+1)
		}
	}
	calls := 0
	r := outbox.New(s, func(context.Context, model.Message) error { calls++; return nil })
	r.Max, r.Now = max, func() time.Time { return t0.Add(max * lease) }
	if worked, err := r.Step(t.Context()); err != nil || !worked {
		t.Fatalf("Step = %v, %v", worked, err)
	}
	if p := peek(t, s, m.ID); calls != 0 || p.Status != model.MsgDead || p.LastError != "the lease ended after the last attempt" {
		t.Errorf("handler called %d times, message %+v; want 0 calls and dead with the lease text", calls, p)
	}
	if worked, err := r.Step(t.Context()); err != nil || worked {
		t.Errorf("a dead message was claimed: %v, %v", worked, err)
	}
}

// errorTextOfAnyBytes: whatever bytes the error of a handler holds, the message goes back to pending with its back-off and keeps
// a text (PostgreSQL refuses invalid UTF-8 and NUL in text, and the message would stay claimed for a whole lease).
func errorTextOfAnyBytes(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	r := outbox.New(s, func(context.Context, model.Message) error { return errors.New("bad \xff byte, nul \x00, end") })
	r.Max, r.Now = 3, func() time.Time { return t0 }
	if worked, err := r.Step(t.Context()); err != nil || !worked {
		t.Fatalf("Step = %v, %v", worked, err)
	}
	p := peek(t, s, m.ID)
	if p.Status != model.MsgPending || !p.Due.Equal(t0.Add(time.Second)) || p.LastError == "" || !utf8.ValidString(p.LastError) {
		t.Errorf("after a failed delivery: %+v, want pending, due in 1 s, with a valid non-empty last_error", p)
	}
}
