// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

func runnerFor(s model.Store, handler, id string, c *clock, h outbox.Handler) *outbox.Runner {
	r := outbox.New(s, handler, h)
	r.ID, r.Now = id, c.Now
	return r
}

// runnerRetryAt: a handler that answers RetryAt twenty times on a message of ten attempts never gets it dead and keeps its attempts,
// the sibling handler of the same message is called once and delivered once, and a wrapped RetryAt is the same as a bare one.
func runnerRetryAt(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"), rowsOf(m, "b"))
	c, waits, siblings := &clock{t: t0}, 0, 0
	a := runnerFor(s, "a", "ra", c, func(_ context.Context, m model.Message) error {
		waits++
		var err error = &outbox.WaitError{At: c.Now().Add(time.Hour)}
		if waits%2 == 0 {
			err = fmt.Errorf("handler a: %w", err)
		}
		return err
	})
	b := runnerFor(s, "b", "rb", c, func(context.Context, model.Message) error { siblings++; return nil })
	if !step(t, b) || step(t, b) || siblings != 1 {
		t.Fatalf("the sibling was called %d times, want once", siblings)
	}
	for i := 1; i <= 20; i++ {
		if !step(t, a) {
			t.Fatalf("wait %d: nothing claimed", i)
		}
		got := peekFor(t, s, m.ID, "a")
		if got.Status != model.MsgPending || got.Attempts != 0 || got.LastError != "" || !got.Due.Equal(c.Now().Add(time.Hour)) {
			t.Fatalf("after wait %d: %+v, want pending, no attempt spent, due in an hour", i, got)
		}
		if step(t, a) {
			t.Fatalf("wait %d: claimed before it was due", i)
		}
		c.Add(time.Hour)
	}
	if got := peekFor(t, s, m.ID, "b"); got.Status != model.MsgDelivered || siblings != 1 {
		t.Errorf("sibling row %+v after %d calls, want delivered by one", got, siblings)
	}
	a.Handle = func(context.Context, model.Message) error { return nil }
	if !step(t, a) || peekFor(t, s, m.ID, "a").Status != model.MsgDelivered {
		t.Error("after twenty waits the message was not delivered")
	}
}

// runnerAttemptCountsFailures: Event.Attempt is 1 for the first delivery, a failure counts and a wait does not.
func runnerAttemptCountsFailures(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"))
	c, answers, seen := &clock{t: t0}, []error{errors.New("no"), &outbox.WaitError{At: t0}, errors.New("no"), nil}, []int{}
	r := runnerFor(s, "a", "ra", c, func(_ context.Context, m model.Message) error {
		seen = append(seen, m.Attempt)
		return answers[len(seen)-1]
	})
	for range answers {
		c.Add(time.Hour)
		if !step(t, r) {
			t.Fatalf("nothing claimed after %v", seen)
		}
	}
	if fmt.Sprint(seen) != "[1 2 2 3]" {
		t.Errorf("Event.Attempt over the calls = %v, want [1 2 2 3] (the wait gives its attempt back)", seen)
	}
}

// runnerRetryAtInThePast: a time not in the future, or the zero time, is one poll after the clock of the runner: the row is not claimed again at once.
func runnerRetryAtInThePast(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"))
	c := &clock{t: t0}
	at := []func() time.Time{func() time.Time { return t0.Add(-time.Hour) }, func() time.Time { return time.Time{} }, c.Now} // past, zero, and exactly now
	r := runnerFor(s, "a", "ra", c, func(context.Context, model.Message) error { a := at[0]; at = at[1:]; return &outbox.WaitError{At: a()} })
	r.Poll = time.Second
	for range 3 {
		if !step(t, r) {
			t.Fatal("nothing claimed")
		}
		if got := peekFor(t, s, m.ID, "a"); got.Status != model.MsgPending || !got.Due.Equal(c.Now().Add(time.Second)) || got.Attempts != 0 {
			t.Fatalf("after a RetryAt that is not in the future: %+v, want pending, due one poll after %s, no attempt", got, c.Now())
		}
		if step(t, r) {
			t.Fatal("the row was claimed again at once")
		}
		c.Add(time.Second)
	}
}

// runnerWaitFromAStaleRunner: a handler that outlives its lease and then answers RetryAt changes nothing: the row is the other runner's.
func runnerWaitFromAStaleRunner(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, rowsOf(m, "a"))
	c := &clock{t: t0}
	var r1 *outbox.Runner
	second := runnerFor(s, "a", "r2", c, func(context.Context, model.Message) error { return nil })
	r1 = runnerFor(s, "a", "r1", c, func(context.Context, model.Message) error {
		c.Add(lease + time.Second) // the lease of r1 ends, r2 claims and delivers
		if !step(t, second) {
			t.Error("the second runner could not claim after the lease")
		}
		return &outbox.WaitError{At: c.Now().Add(time.Hour)}
	})
	r1.Lease = lease
	second.Lease = lease
	if !step(t, r1) {
		t.Fatal("nothing claimed")
	}
	if got := peekFor(t, s, m.ID, "a"); got.Status != model.MsgDelivered {
		t.Errorf("row %+v after a stale RetryAt, want delivered by the second runner", got)
	}
}
