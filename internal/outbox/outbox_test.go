// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package outbox_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// terminates: Run delivers what is written while it runs, and returns once its context is done.
func TestRunDeliversAndStops(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "h") // the instance of s is live and runs h: its runners claim
	var got atomic.Int32
	r := outbox.New(s, "h", func(context.Context, model.Message) error { got.Add(1); return nil })
	r.Poll = time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	if err := s.Do(ctx, func(tx model.Tx) error {
		for range 3 {
			if err := tx.EnqueueAll([]model.Message{model.Message{ID: model.NewID(), Handler: "h", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(pgtest.Patience); got.Load() < 3 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	stop()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("Run did not return")
	}
	if got.Load() != 3 {
		t.Errorf("%d deliveries, want 3", got.Load())
	}
}

// Runner.orphan_discard_keeps_live_lease: the handler's deadline is no later than the claimed_until the claim wrote, so a discard of an
// orphan whose lease ran out never deletes the row of a handler still running. The clock reads 10 s later after the claim: the deadline is then 50 s
// from now, not 60 s (before the fix it was Lease from the moment after the claim, past claimed_until).
func TestTheHandlersDeadlineIsNoLaterThanItsLease(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "h") // the instance of s is live and runs h: its runners claim
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		return tx.EnqueueAll([]model.Message{{ID: model.NewID(), Handler: "h", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}})
	}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	var reads, calls atomic.Int32
	r := outbox.New(s, "h", func(ctx context.Context, m model.Message) error {
		calls.Add(1)
		if d, ok := ctx.Deadline(); !ok || d.After(m.ClaimedUntil) || m.ClaimedUntil.IsZero() {
			t.Errorf("the handler's deadline is %v (set %v), claimed_until is %v: want a deadline no later than the lease", d, ok, m.ClaimedUntil)
		}
		return nil
	})
	r.Now = func() time.Time {
		if reads.Add(1) == 1 {
			return t0
		}
		return t0.Add(10 * time.Second)
	}
	if worked, err := r.Step(t.Context()); !worked || err != nil || calls.Load() != 1 {
		t.Fatalf("step: %v %v, %d calls", worked, err, calls.Load())
	}
}

// contended refuses every transaction the way a Store does after its own tries. The runner's claim, end and purge run at READ COMMITTED,
// through ReadCommitted: Do is refused as well, so a runner that fell back to it would be counted.
type contended struct {
	model.Store
	calls atomic.Int32
}

func (c *contended) Do(context.Context, func(model.Tx) error) error {
	c.calls.Add(1)
	return model.ErrContention
}

func (c *contended) ReadCommitted(context.Context, func(model.OutboxTx) error) error {
	c.calls.Add(1)
	return model.ErrContention
}

// one transaction is one call of Store.ReadCommitted: the Store retries inside, the runner does not run it again (it was up to 20 times).
func TestARunnerDoesNotRetryAContendedStore(t *testing.T) {
	t.Parallel()
	c := &contended{Store: testdb.NewStore(t)}
	testdb.Runs(t, c.Store, "h")
	r := outbox.New(c, "h", func(context.Context, model.Message) error { return nil })
	if worked, err := r.Step(t.Context()); worked || !errors.Is(err, model.ErrContention) {
		t.Fatalf("Step = %v, %v; want false and ErrContention", worked, err)
	}
	if n := c.calls.Load(); n != 1 {
		t.Errorf("the Store was called %d times for one claim, want 1", n)
	}
}

// A handler that panics is a failed delivery whose last_error names the type of the value and never the value, which may hold the app's data.
func TestAPanicIsStoredAsItsTypeNotItsValue(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "h") // the instance of s is live and runs h: its runners claim
	id := model.NewID()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		return tx.EnqueueAll([]model.Message{model.Message{ID: id, Handler: "h", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}})
	}); err != nil {
		t.Fatal(err)
	}
	r := outbox.New(s, "h", func(context.Context, model.Message) error { panic("tok-SECRET-4711") })
	r.Max = 1 // the one failure buries the row
	if worked, err := r.Step(t.Context()); !worked || err != nil {
		t.Fatalf("step: %v %v", worked, err)
	}
	var m model.Message
	if err := s.View(t.Context(), func(tx model.Tx) (err error) { m, _, err = tx.Message(id, "h"); return err }); err != nil {
		t.Fatal(err)
	}
	if m.Status != model.MsgDead || strings.Contains(m.LastError, "tok-SECRET-4711") || !strings.Contains(m.LastError, "string") {
		t.Errorf("the row is %s with last_error %q: want dead, the type of the value, never the value", m.Status, m.LastError)
	}
}

// A runner purges the delivered rows only when Purge says so: one runner of an app does, the others cost nothing.
func TestARunnerPurgesOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		s := testdb.NewStore(t)
		testdb.Runs(t, s, "h") // the instance of s is live and runs h: its runners claim
		id := model.NewID()
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			return tx.EnqueueAll([]model.Message{model.Message{ID: id, Handler: "h", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}})
		}); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		r := outbox.New(s, "h", func(context.Context, model.Message) error { calls.Add(1); return nil })
		r.Poll, r.Purge = time.Millisecond, purge
		r.Now = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }             // the message is a month old: past what is kept
		if worked, err := r.Step(t.Context()); !worked || err != nil || calls.Load() != 1 { // delivered before Run: its first act is the purge
			t.Fatalf("step: %v %v, %d calls", worked, err, calls.Load())
		}
		ctx, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
		r.Run(ctx)
		stop()
		var kept bool
		_ = s.View(t.Context(), func(tx model.Tx) (err error) { _, kept, err = tx.Message(id, "h"); return err })
		if kept == purge {
			t.Errorf("Purge = %v: the delivered row kept = %v", purge, kept)
		}
	}
}

// rcOnly is a Store whose Do and View fail the test: a runner that opened a SERIALIZABLE (or a REPEATABLE READ) transaction is seen.
type rcOnly struct {
	model.Store
	t *testing.T
}

func (s rcOnly) Do(context.Context, func(model.Tx) error) error {
	s.t.Error("the runner called Store.Do")
	return errors.New("no Do")
}

func (s rcOnly) View(context.Context, func(model.Tx) error) error {
	s.t.Error("the runner called Store.View")
	return errors.New("no View")
}

// The fence of the claim, the run and the purge of internal/repo's rcSites: each runs in a READ COMMITTED transaction of its own,
// through Store.ReadCommitted, never Store.Do or Store.View. A failed delivery and a good one end, and the purge forgets the delivered row.
func TestTheRunnerUsesReadCommittedAlone(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "h") // the instance of s is live and runs h: its runners claim
	good, bad := model.NewID(), model.NewID()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		return tx.EnqueueAll([]model.Message{
			{ID: good, Handler: "h", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()},
			{ID: bad, Handler: "h", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()},
		})
	}); err != nil {
		t.Fatal(err)
	}
	r := outbox.New(rcOnly{s, t}, "h", func(_ context.Context, m model.Message) error {
		if m.ID == bad {
			return errors.New("down")
		}
		return nil
	})
	r.Runners, r.Poll, r.Purge = 2, time.Millisecond, true
	if worked, err := r.Step(t.Context()); !worked || err != nil { // the claim, and the end of each row
		t.Fatalf("step: %v %v", worked, err)
	}
	r.Now = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) } // a month on: the delivered row is past what is kept
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)           // a loaded host may take seconds for the DELETE: the run ends when the row is gone
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }() // its first act is the purge
	defer func() { stop(); <-done }()             // a t.Fatal below stops Run too: rcOnly's t.Error after the test ended would panic
	kept := true
	for deadline := time.Now().Add(20 * time.Second); kept && time.Now().Before(deadline); {
		if err := s.View(t.Context(), func(tx model.Tx) (err error) { _, kept, err = tx.Message(good, "h"); return err }); err != nil {
			t.Fatal(err)
		}
		if kept {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if kept {
		t.Error("the purge kept the delivered row")
	}
}

// closing is a Store whose app closes in the middle of the purge, or whose database fails.
type closing struct {
	model.Store
	close context.CancelFunc
}

func (s closing) ReadCommitted(ctx context.Context, _ func(model.OutboxTx) error) error {
	if s.close == nil {
		return errors.New("the disk is full")
	}
	s.close()
	return ctx.Err()
}

// A purge that the close of the app cuts is no error to read of: a command that has done its work (rewrap) ends without one. A purge that fails says so.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAPurgeThatTheCloseCutsIsNoError(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	for name, want := range map[string]bool{"the app closes": false, "the database fails": true} {
		var log bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
		s := closing{close: stop}
		if want {
			s.close = nil
		}
		r := outbox.New(s, "h", nil)
		r.Purge = true
		r.Run(ctx)
		stop()
		if said := strings.Contains(log.String(), "outbox: purge failed"); said != want {
			t.Errorf("%s: the log says that the purge failed: %t, want %t:\n%s", name, said, want, log.String())
		}
	}
}
