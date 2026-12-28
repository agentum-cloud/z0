// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

const lease = time.Minute

// hd is the handler of the messages the cases write unless a case names another.
const hd = "h"

// suiteHandlers are the handlers the instance of a suite's Store runs (a heartbeat, testdb.Runs): the claims of a runner are fenced by them.
var suiteHandlers = []string{hd, "a", "b"}

// running is mk's Store, its instance live and running suiteHandlers.
func running(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) model.Store {
	t.Helper()
	s := mk(t, Resources())
	testdb.Runs(t, s, suiteHandlers...)
	return s
}

// RunOutbox runs the tests of the outbox contract over the Store that mk returns; the Store must keep model.OutboxTable.
// The tests carry the names of the laws of the outbox they check.
func RunOutbox(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	for name, fn := range map[string]func(*testing.T, model.Store){
		"WriteHasMessage":             writeHasMessage,
		"NoMessageWithoutWrite":       noMessageWithoutWrite,
		"ClaimExclusive":              claimExclusive,
		"LeaseExpires":                leaseExpires,
		"RetryBounded":                retryBounded,
		"RetryAndBuryAreOfTheHolder":  ofTheHolder,
		"LateSuccessDelivers":         lateSuccessDelivers,
		"DoneFromAnyStatus":           doneFromAnyStatus,
		"LateSuccessThroughTheRunner": lateSuccessThroughTheRunner,
		"PastTheLastAttempt":          pastTheLastAttempt,
		"DiesBeforeDone":              diesBeforeDone,
		"EarliestDueFirst":            earliestDueFirst,
		"Purge":                       purge,
		"ReadOnly":                    outboxReadOnly,
		"ClaimRace":                   claimRace,
		"LeaseEndedOnTheLastAttempt":  leaseEndedOnTheLastAttempt,
		"ErrorTextOfAnyBytes":         errorTextOfAnyBytes,
		"OneRowPerHandler":            oneRowPerHandler,
		"ClaimOfOneHandler":           claimOfOneHandler,
		"WaitIsNoFailure":             waitIsNoFailure,
		"TwoRunnersTwoRows":           twoRunnersTwoRows,
		"PurgePerRow":                 purgePerRow,
		"EndOfAClaimIsOfItsRow":       endOfAClaimIsOfItsRow,
	} {
		t.Run(name, func(t *testing.T) { fn(t, running(t, mk)) })
	}
}

func message(op model.Op, at time.Time) model.Message {
	return model.Message{Handler: hd, Event: model.Event{ID: model.NewID(), Resource: "order", RecordID: model.NewID(), Op: op, Version: 3, Actor: "alice", At: at, Action: "ship", RequestID: "req-1", InternalBy: "engine", Kind: "agent", Via: "bot-1"}}
}

func enqueue(t *testing.T, s model.Store, ms ...model.Message) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for _, m := range ms {
			if err := tx.EnqueueAll([]model.Message{m}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func claim(t *testing.T, s model.Store, runner string, now time.Time) (m model.Message, ok bool) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		m, ok, err = testdb.Claim(tx, runner, hd, now, lease)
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
		m, ok, err = tx.Message(id, hd)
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
	if !reflect.DeepEqual(got, want) {
		t.Errorf("message = %+v, want %+v", got, want)
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.EnqueueAll([]model.Message{m}) }); err == nil {
		t.Error("the same message id was enqueued twice")
	}
}

// noMessageWithoutWrite: a transaction that fails leaves no message.
func noMessageWithoutWrite(t *testing.T, s model.Store) {
	m := message("create", t0)
	boom := errors.New("boom")
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if err := tx.EnqueueAll([]model.Message{m}); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if err := s.View(t.Context(), func(tx model.Tx) error {
		if _, ok, err := tx.Message(m.ID, hd); ok || err != nil {
			t.Errorf("the message of a rolled back transaction is there: %v, %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := claim(t, s, "r1", t0.Add(time.Hour)); ok {
		t.Error("a runner claimed the message of a rolled back transaction")
	}
}

// claimExclusive: while its lease runs a message is held by one runner; nothing is claimed before it is due.
func claimExclusive(t *testing.T, s model.Store) {
	m := message("create", t0.Add(time.Second))
	enqueue(t, s, m)
	if _, ok := claim(t, s, "r1", t0); ok {
		t.Fatal("a message was claimed before it was due")
	}
	got, ok := claim(t, s, "r1", t0.Add(time.Second))
	if !ok || got.ID != m.ID || got.Status != model.MsgClaimed || got.Attempts != 1 || got.ClaimedBy != "r1" || !got.ClaimedUntil.Equal(t0.Add(time.Second+lease)) {
		t.Fatalf("claim = %+v, %v", got, ok)
	}
	if _, ok := claim(t, s, "r2", t0.Add(30*time.Second)); ok {
		t.Error("a second runner took a message under a live lease")
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r2", t0, "x") }) {
		t.Error("a runner that does not hold the message retried it")
	}
}

// leaseExpires: after the lease a second runner takes the message, and the first runner no longer holds it (its Retry and
// Bury are refused; its Done is the late success of lateSuccessDelivers).
func leaseExpires(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	claim(t, s, "r1", t0)
	got, ok := claim(t, s, "r2", t0.Add(lease))
	if !ok || got.ID != m.ID || got.ClaimedBy != "r2" || got.Attempts != 2 {
		t.Fatalf("claim after the lease = %+v, %v", got, ok)
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r1", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, hd, "r1", "x") }) {
		t.Error("the first runner still held the message")
	}
	if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, hd, "r2") }) {
		t.Error("the second runner did not hold the message")
	}
	if peek(t, s, m.ID).Status != model.MsgDelivered {
		t.Error("the message is not delivered")
	}
}

// retryBounded and terminates: a message that always fails is claimed max times, then buried by its runner, and never claimed again.
func retryBounded(t *testing.T, s model.Store) {
	const max = 3
	m := message("create", t0)
	enqueue(t, s, m)
	now := t0
	for i := 1; i <= max; i++ {
		got, ok := claim(t, s, "r1", now)
		if !ok || got.Attempts != i {
			t.Fatalf("claim %d = %+v, %v", i, got, ok)
		}
		due := now.Add(time.Duration(i*i*i*i) * time.Second)
		if i < max {
			if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r1", due, "failed") }) {
				t.Fatal("Retry: not held")
			}
			if p := peek(t, s, m.ID); p.Status != model.MsgPending || !p.Due.Equal(due) || p.LastError != "failed" || p.ClaimedBy != "" {
				t.Fatalf("after Retry %d: %+v", i, p)
			}
			if _, ok := claim(t, s, "r1", due.Add(-time.Second)); ok {
				t.Fatal("claimed before the back-off ended")
			}
			now = due
		} else if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, hd, "r1", "gave up") }) {
			t.Fatal("Bury: not held")
		}
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgDead || p.LastError != "gave up" {
		t.Fatalf("after Bury: %+v", p)
	}
	if _, ok := claim(t, s, "r2", now.Add(24*time.Hour)); ok {
		t.Error("a dead message was claimed")
	}

}

// ofTheHolder: Retry and Bury change only the message a runner holds (Done does not: lateSuccessDelivers).
func ofTheHolder(t *testing.T, s model.Store) {
	m := message("patch", t0)
	enqueue(t, s, m)
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r1", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, hd, "r1", "x") }) {
		t.Error("a runner changed a pending message it does not hold")
	}
	claim(t, s, "r1", t0)
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r2", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, hd, "r2", "x") }) {
		t.Error("a runner changed a message another one holds")
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgClaimed || p.ClaimedBy != "r1" {
		t.Errorf("message = %+v", p)
	}
	// the lease of r1 ends and r2 claims: a stale Retry or Bury of r1 must not undo the claim of r2
	if _, ok := claim(t, s, "r2", t0.Add(lease)); !ok {
		t.Fatal("r2 did not claim after the lease")
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r1", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, hd, "r1", "x") }) {
		t.Error("a runner that lost its lease changed the message of the one that holds it")
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgClaimed || p.ClaimedBy != "r2" {
		t.Errorf("message = %+v, want claimed by r2", p)
	}
}

// lateSuccessDelivers (late_success_delivers, delivered_is_final, success_never_dead, done_holder_only_loses): the lostLease
// run of the law with at most two attempts. Runner r0 claims, its lease ends, r1 claims, r0's handler succeeds late: the
// message is delivered, and stays so; a Done that held it only for the runner that holds it would end it dead.
func lateSuccessDelivers(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	claim(t, s, "r0", t0)
	if got, ok := claim(t, s, "r1", t0.Add(lease)); !ok || got.Attempts != 2 || got.ClaimedBy != "r1" {
		t.Fatalf("claim of r1 = %+v, %v", got, ok)
	}
	if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, hd, "r0") }) {
		t.Error("the late success of r0 was refused")
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgDelivered || p.ClaimedBy != "" || !p.ClaimedUntil.IsZero() {
		t.Fatalf("after the late success: %+v, want delivered and unclaimed", p)
	}
	// the claim of r0 after the lease of r1 (the claim after the last attempt buries) finds nothing; r1's success changes nothing
	if _, ok := claim(t, s, "r0", t0.Add(3*lease)); ok {
		t.Error("a delivered message was claimed")
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, hd, "r1") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(m.ID, hd, "r1", t0, "x") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(m.ID, hd, "r1", "x") }) {
		t.Error("a delivered message was changed")
	}
	if p := peek(t, s, m.ID); p.Status != model.MsgDelivered {
		t.Errorf("message = %+v, want delivered", p)
	}
}

// doneFromAnyStatus: a success delivers a pending row (the new holder failed and put it back), a dead one (a late success
// after the burial) and a claimed one of another runner; the handler is idempotent by id, so none of them is a double effect
// that the store could prevent. Cleanup of delivered rows never touches the dead ones that this can still deliver.
func doneFromAnyStatus(t *testing.T, s model.Store) {
	pending, dead := message("create", t0), message("create", t0.Add(time.Second)) // claimed in this order
	enqueue(t, s, pending, dead)
	claim(t, s, "r0", t0.Add(time.Second))
	claim(t, s, "r1", t0.Add(time.Second))
	finish(t, s, func(tx model.Tx) (bool, error) { return tx.Fail(pending.ID, hd, "r0", t0.Add(time.Hour), "x") })
	finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(dead.ID, hd, "r1", "x") })
	if p := peek(t, s, pending.ID); p.Status != model.MsgPending {
		t.Fatalf("pending = %+v", p)
	}
	if p := peek(t, s, dead.ID); p.Status != model.MsgDead {
		t.Fatalf("dead = %+v", p)
	}
	var n int
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) { n, err = tx.PurgeOutbox(t0.Add(time.Hour)); return err }); err != nil || n != 0 {
		t.Fatalf("PurgeOutbox = %d, %v: it forgot a message that is not delivered", n, err)
	}
	for _, id := range []string{pending.ID, dead.ID} {
		if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(id, hd, "late") }) || peek(t, s, id).Status != model.MsgDelivered {
			t.Errorf("a late success did not deliver %s", id)
		}
	}
	if finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(model.NewID(), hd, "late") }) {
		t.Error("Done of a message that is not there matched a row")
	}
}

// lateSuccessThroughTheRunner: the same through the runner. The handler of r0 outlives its lease: while it runs, r1 takes the
// message at its last attempt, fails and buries it; r0's handler then returns nil and the message ends delivered, not dead.
// The handler of r0 is called once and the message once claimed by each runner, and the delivery of r1 is not repeated.
func lateSuccessThroughTheRunner(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	var r0, r1 *outbox.Runner
	calls := 0
	r1 = outbox.New(s, hd, func(context.Context, model.Message) error { calls++; return errors.New("r1 failed") })
	r1.Max, r1.Now = 2, func() time.Time { return t0.Add(lease + time.Second) }
	r0 = outbox.New(s, hd, func(ctx context.Context, _ model.Message) error {
		calls++
		if worked, err := r1.Step(ctx); err != nil || !worked {
			t.Errorf("Step of r1 = %v, %v", worked, err)
		}
		if p := peek(t, s, m.ID); p.Status != model.MsgDead {
			t.Errorf("while the handler of r0 runs: %+v, want dead", p)
		}
		return nil
	})
	r0.Max, r0.Now = 2, func() time.Time { return t0 }
	if worked, err := r0.Step(t.Context()); err != nil || !worked {
		t.Fatalf("Step of r0 = %v, %v", worked, err)
	}
	if p := peek(t, s, m.ID); calls != 2 || p.Status != model.MsgDelivered {
		t.Errorf("%d handler calls, message %+v; want 2 and delivered", calls, p)
	}
}

// pastTheLastAttempt: the handler is never called past attempt Max (the claim at Max+1 buries without it), and a runner that
// dies between that claim and its Bury leaves the message claimed at Max+1; the next claim, at Max+2, buries without a call
// too. A late success that lands between the claim at Max+1 and the Bury delivers, and the Bury is then refused.
func pastTheLastAttempt(t *testing.T, s model.Store) {
	const max = 1
	calls := 0
	h := func(context.Context, model.Message) error { calls++; return errors.New("failed") }
	step := func(at time.Time) {
		r := outbox.New(s, hd, h)
		r.Max, r.Now = max, func() time.Time { return at }
		if _, err := r.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	m := message("create", t0)
	enqueue(t, s, m)
	claim(t, s, "dead0", t0) // attempt 1 = Max: its runner died without a call
	step(t0.Add(lease))      // attempt 2 = Max+1: buries, no call
	if p := peek(t, s, m.ID); calls != 0 || p.Status != model.MsgDead || p.Attempts != 2 {
		t.Fatalf("after Max+1: %d calls, %+v; want 0 calls, dead, 2 attempts", calls, p)
	}
	n := message("create", t0)
	enqueue(t, s, n)
	claim(t, s, "dead0", t0)
	claim(t, s, "dead1", t0.Add(lease)) // attempt 2 = Max+1: its runner died before the Bury
	step(t0.Add(2 * lease))             // attempt 3 = Max+2: buries, no call
	if p := peek(t, s, n.ID); calls != 0 || p.Status != model.MsgDead || p.Attempts != 3 {
		t.Fatalf("after Max+2: %d calls, %+v; want 0 calls, dead, 3 attempts", calls, p)
	}
	late := message("create", t0)
	enqueue(t, s, late)
	claim(t, s, "dead0", t0)
	claim(t, s, "r", t0.Add(lease)) // the claim at Max+1 of the runner that will bury
	if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(late.ID, hd, "dead0") }) ||
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Bury(late.ID, hd, "r", "x") }) ||
		peek(t, s, late.ID).Status != model.MsgDelivered {
		t.Error("a success between the claim at Max+1 and the Bury did not win")
	}
}

// diesBeforeDone: at least once. A runner whose handler succeeded and that dies before Done commits loses that success: the
// message stays claimed, and after the lease it is claimed again and delivered again.
func diesBeforeDone(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	claim(t, s, "dies", t0) // the handler ran, then the process ended: no Done
	got, ok := claim(t, s, "next", t0.Add(lease))
	if !ok || got.ID != m.ID || got.Attempts != 2 {
		t.Fatalf("claim after the death = %+v, %v", got, ok)
	}
	if !finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, hd, "next") }) || peek(t, s, m.ID).Status != model.MsgDelivered {
		t.Error("the second delivery did not end delivered")
	}
}

func earliestDueFirst(t *testing.T, s model.Store) {
	late, early := message("create", t0.Add(2*time.Second)), message("create", t0.Add(time.Second))
	enqueue(t, s, late, early)
	for _, want := range []string{early.ID, late.ID} {
		if got, ok := claim(t, s, "r1", t0.Add(time.Hour)); !ok || got.ID != want {
			t.Fatalf("claimed %v (%v), want %s", got.ID, ok, want)
		}
	}
}

// purge forgets the delivered messages written before the time, and only those.
func purge(t *testing.T, s model.Store) {
	old, fresh, pending := message("create", t0), message("create", t0.Add(48*time.Hour)), message("create", t0.Add(time.Hour))
	enqueue(t, s, old, fresh)
	for range 2 {
		m, _ := claim(t, s, "r1", t0.Add(72*time.Hour))
		finish(t, s, func(tx model.Tx) (bool, error) { return tx.Done(m.ID, hd, "r1") })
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
			if _, ok, _ := tx.Message(id, hd); ok != want {
				t.Errorf("message %s kept = %v, want %v", id, ok, want)
			}
		}
		return nil
	})
}

func outboxReadOnly(t *testing.T, s model.Store) {
	err := s.View(t.Context(), func(tx model.Tx) error { return tx.EnqueueAll([]model.Message{message("create", t0)}) })
	if !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("Enqueue in a View = %v, want ErrReadOnly", err)
	}
	err = s.View(t.Context(), func(tx model.Tx) error { _, _, err := testdb.Claim(tx, "r1", hd, t0, lease); return err })
	if !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("Claim in a View = %v, want ErrReadOnly", err)
	}
	var n int
	err = s.View(t.Context(), func(tx model.Tx) (err error) { n, err = tx.PruneInstances(); return err })
	if n != 0 || !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("PruneInstances in a View = %d, %v, want 0 and ErrReadOnly", n, err)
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
			runner := string(rune('a' + r)) // #nosec G115 -- r is below the runner count, a handful
			for {
				var m model.Message
				var ok bool
				err := s.Do(t.Context(), func(tx model.Tx) (err error) { m, ok, err = testdb.Claim(tx, runner, hd, t0, lease); return err })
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
				for err = model.ErrContention; errors.Is(err, model.ErrContention); { // sent again, as the claim is: on a busy machine the budget of one Do may end first
					err = s.Do(t.Context(), func(tx model.Tx) error { _, err := tx.Done(m.ID, hd, runner); return err })
				}
				if err != nil {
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
		if _, ok := claim(t, s, "dead", t0.Add(time.Duration(i)*lease)); !ok {
			t.Fatalf("claim %d", i+1)
		}
	}
	calls := 0
	r := outbox.New(s, hd, func(context.Context, model.Message) error { calls++; return nil })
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
	r := outbox.New(s, hd, func(context.Context, model.Message) error { return errors.New("bad \xff byte, nul \x00, end") })
	r.Max, r.Now = 3, func() time.Time { return t0 }
	if worked, err := r.Step(t.Context()); err != nil || !worked {
		t.Fatalf("Step = %v, %v", worked, err)
	}
	p := peek(t, s, m.ID)
	if p.Status != model.MsgPending || !jittered(p.Due.Sub(t0), time.Second) || p.LastError == "" || !utf8.ValidString(p.LastError) {
		t.Errorf("after a failed delivery: %+v, want pending, due in 1 s (10 %% more or less), with a valid non-empty last_error", p)
	}
}
