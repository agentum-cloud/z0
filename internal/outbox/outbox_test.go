// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package outbox_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// terminates: Run delivers what is written while it runs, and returns once its context is done.
func TestRunDeliversAndStops(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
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
	for end := time.Now().Add(5 * time.Second); got.Load() < 3 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
	if got.Load() != 3 {
		t.Errorf("%d deliveries, want 3", got.Load())
	}
}

// contended refuses every write transaction the way a Store does after its own tries.
type contended struct {
	model.Store
	calls atomic.Int32
}

func (c *contended) Do(context.Context, func(model.Tx) error) error {
	c.calls.Add(1)
	return model.ErrContention
}

// one transaction is one call of Store.Do: the Store retries inside, the runner does not run it again (it was up to 20 times).
func TestARunnerDoesNotRetryAContendedStore(t *testing.T) {
	t.Parallel()
	c := &contended{Store: testdb.NewStore(t)}
	r := outbox.New(c, "h", func(context.Context, model.Message) error { return nil })
	if worked, err := r.Step(t.Context()); worked || !errors.Is(err, model.ErrContention) {
		t.Fatalf("Step = %v, %v; want false and ErrContention", worked, err)
	}
	if n := c.calls.Load(); n != 1 {
		t.Errorf("Store.Do called %d times for one claim, want 1", n)
	}
}

// A handler that panics is a failed delivery whose last_error names the type of the value and never the value, which may hold the app's data.
func TestAPanicIsStoredAsItsTypeNotItsValue(t *testing.T) {
	t.Parallel()
	s := testdb.NewStore(t)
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
