// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// fastOutbox makes the runners poll every 5 ms and a clock that jumps a day at each reading, so a back-off is over at once; it returns
// what each handler's runners got as Max.
func fastOutbox(t *testing.T) (max func(handler string) []int) {
	t.Helper()
	old := tuneOf(t).tuneOutbox.Load()
	var mu sync.Mutex
	got := map[string][]int{}
	var ticks atomic.Int64
	base := time.Now()
	tune(t, func(r *outbox.Runner) {
		mu.Lock()
		got[r.Handler] = append(got[r.Handler], r.Max)
		mu.Unlock()
		r.Poll = 5 * time.Millisecond
		r.Now = func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * 24 * time.Hour) }
	})

	t.Cleanup(func() { tuneOf(t).tuneOutbox.Store(old) })
	return func(handler string) []int { mu.Lock(); defer mu.Unlock(); return append([]int(nil), got[handler]...) }
}

// enqueue writes one event for each handler, all with one event id, due now.
func enqueue(t *testing.T, s model.Store, handlers ...string) string {
	t.Helper()
	id := model.NewID()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for _, h := range handlers {
			if err := tx.EnqueueAll([]model.Message{model.Message{Event: model.Event{ID: id, Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now().Add(-time.Hour)}, Handler: h}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func row(t *testing.T, s model.Store, id, handler string) (m model.Message) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) { m, _, err = tx.Message(id, handler); return err }); err != nil {
		t.Fatal(err)
	}
	return m
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

// A handler with Attempts has its own number: 3 and 1 are dead after 3 and 1 calls, the default handler of the same event gets 10, and every
// row keeps its own count.
func TestAttemptsOfAHandlerAreItsOwn(t *testing.T) {
	t.Parallel()
	max := fastOutbox(t)
	var pay, one, mail atomic.Int32
	fail := func(n *atomic.Int32) func(context.Context, http.Handler, Event) error {
		return func(context.Context, http.Handler, Event) error { n.Add(1); return errors.New("down") }
	}
	hp, h1, hm := th("pay", fail(&pay)), th("one", fail(&one)), th("mail", fail(&mail))
	hp.Attempts, h1.Attempts = 3, 1
	idle := th("idle", nopHandler) // two runners, none of them called: every runner of a handler gets the handler's number
	idle.Attempts, idle.Runners = 5, 2
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "pay", "one", "mail", "idle") // the start's heartbeat: the claims are fenced by it
	stop := startOutbox(s, nil, config{handlers: []Handler{hp, h1, hm, idle}, tune: tuneOf(t)}, nil)
	defer stop()
	id := enqueue(t, s, "pay", "one", "mail")
	until(t, "the three rows dead", func() bool {
		return row(t, s, id, "pay").Status == model.MsgDead && row(t, s, id, "one").Status == model.MsgDead && row(t, s, id, "mail").Status == model.MsgDead
	})
	time.Sleep(50 * time.Millisecond) // a dead row is never called again
	if pay.Load() != 3 || one.Load() != 1 || mail.Load() != 10 {
		t.Errorf("calls pay %d one %d mail %d, want 3, 1, 10", pay.Load(), one.Load(), mail.Load())
	}
	for h, want := range map[string]int{"pay": 3, "one": 1, "mail": 10} {
		if a := row(t, s, id, h).Attempts; a != want {
			t.Errorf("row of %s has %d attempts, want %d", h, a, want)
		}
	}
	if m := max("idle"); len(m) != 2 || m[0] != 5 || m[1] != 5 {
		t.Errorf("Max of the runners of idle: %v, want [5 5]", m)
	}
	if m := max("pay"); len(m) != 1 || m[0] != 3 {
		t.Errorf("Max of the runner of pay: %v, want [3]", m)
	}
	if m := max("one"); len(m) != 1 || m[0] != 1 {
		t.Errorf("Max of the runners of one: %v, want [1]", m)
	}
	if m := max("mail"); len(m) != 1 || m[0] != outbox.MaxAttempts {
		t.Errorf("Max of the runner of mail: %v, want [%d]", m, outbox.MaxAttempts)
	}
}

// Waits are not attempts: twenty RetryAt on a handler of two attempts, then the delivery succeeds on the first attempt.
func TestRetryAtIsNotCountedAgainstAttempts(t *testing.T) {
	t.Parallel()
	fastOutbox(t)
	var calls atomic.Int32
	h := th("waiter", func(context.Context, http.Handler, Event) error {
		if calls.Add(1) <= 20 {
			return RetryAt(time.Time{})
		}
		return nil
	})
	h.Attempts = 2
	s := testdb.NewStore(t)
	testdb.Runs(t, s, h.Name)
	defer startOutbox(s, nil, config{handlers: []Handler{h}, tune: tuneOf(t)}, nil)()
	id := enqueue(t, s, "waiter")
	// the day-long clock also purges a delivered row at once, so "delivered" is a row that is delivered or already forgotten
	until(t, "delivered", func() bool {
		st := row(t, s, id, "waiter").Status
		return calls.Load() == 21 && (st == model.MsgDelivered || st == "")
	})
	if calls.Load() != 21 {
		t.Errorf("%d calls, want 21", calls.Load())
	}
}

// A handler that waits and then fails is dead after its own number of failures, not before: one wait, then two failures of two attempts.
func TestAFailureAfterAWaitCountsOnce(t *testing.T) {
	t.Parallel()
	fastOutbox(t)
	var calls atomic.Int32
	h := th("mixed", func(context.Context, http.Handler, Event) error {
		if calls.Add(1) == 1 {
			return RetryAt(time.Time{})
		}
		return errors.New("down")
	})
	h.Attempts = 2
	s := testdb.NewStore(t)
	testdb.Runs(t, s, h.Name)
	defer startOutbox(s, nil, config{handlers: []Handler{h}, tune: tuneOf(t)}, nil)()
	id := enqueue(t, s, "mixed")
	until(t, "dead", func() bool { return row(t, s, id, "mixed").Status == model.MsgDead })
	time.Sleep(50 * time.Millisecond)
	if calls.Load() != 3 {
		t.Errorf("%d calls, want 3 (a wait and two failures)", calls.Load())
	}
}

// Attempts from 0 to 100 start; below 0 and above 100 are refused with the text.
func TestAttemptsOfAHandlerAreChecked(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		n    int
		fail string
	}{
		"default": {0, ""}, "one": {1, ""}, "hundred": {100, ""},
		"minus one": {-1, "Attempts -1 of handler \"h\" must be 1 to 100"},
		"101":       {101, "Attempts 101 of handler \"h\" must be 1 to 100"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := config{marks: []*handlerMark{{Handler: Handler{Name: "h", Func: nopHandler, Attempts: tc.n}}}}.handlerFault(nil)
			if (err == nil) != (tc.fail == "") || (err != nil && !strings.Contains(err.Error(), tc.fail)) {
				t.Errorf("handlerFault = %v, want %q", err, tc.fail)
			}
		})
	}
}
