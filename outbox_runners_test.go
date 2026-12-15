// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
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

func TestRunnersAndLeaseOfAHandlerAreChecked(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		h    Handler
		fail string
	}{
		"defaults":         {Handler{}, ""},
		"sixteen runners":  {Handler{Runners: 16}, ""},
		"seventeen":        {Handler{Runners: 17}, "Runners 17"},
		"negative":         {Handler{Runners: -1}, "Runners -1"},
		"one second":       {Handler{Lease: time.Second}, ""},
		"an hour":          {Handler{Lease: time.Hour}, ""},
		"under a second":   {Handler{Lease: time.Second - 1}, "Lease"},
		"over an hour":     {Handler{Lease: time.Hour + 1}, "Lease"},
		"a negative lease": {Handler{Lease: -time.Second}, "Lease"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.h.Name, tc.h.Func = "h", nopHandler
			err := config{marks: []*handlerMark{{Handler: tc.h}}}.handlerFault(nil)
			if (err == nil) != (tc.fail == "") || (err != nil && !strings.Contains(err.Error(), tc.fail)) {
				t.Errorf("handlerFault = %v, want %q", err, tc.fail)
			}
		})
	}
}

// A handler with Runners delivers its messages at once; a handler of the same resource is not delayed by its slow calls.
func TestRunnersMakeASlowHandlerFastAndDoNotDelayASibling(t *testing.T) {
	t.Parallel()
	var slow, fast, inflight atomic.Int32
	release := make(chan struct{}) // the slow calls hold until the fast handler is seen to be done
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	slowH := th("slow", func(ctx context.Context, _ http.Handler, _ Event) error {
		inflight.Add(1)
		defer inflight.Add(-1)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		slow.Add(1)
		return nil
	})
	slowH.Runners = 4
	_, ts := postgresApp(t, []Interface{Order{}}, withHandler(slowH), withHandler(th("fast", func(context.Context, http.Handler, Event) error { fast.Add(1); return nil })), quick)
	start := time.Now()
	for i := range 20 {
		if c, b := send(t, "POST", ts.URL+"/orders", fmt.Sprintf(`{"number":"A%d"}`, i), ""); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
	}
	for time.Since(start) < 3*time.Second && fast.Load() < 20 {
		time.Sleep(10 * time.Millisecond)
	}
	if fast.Load() != 20 {
		t.Errorf("the fast handler delivered %d of 20 in %s: the slow one delayed it", fast.Load(), time.Since(start))
	}
	eventually(t, "four slow calls at once", func() bool { return inflight.Load() == 4 })
	free()
	for time.Since(start) < 15*time.Second && slow.Load() < 20 {
		time.Sleep(50 * time.Millisecond)
	}
	if slow.Load() != 20 || time.Since(start) >= 15*time.Second {
		t.Errorf("the slow handler with 4 runners delivered %d of 20 in %s, want 20 in under 15s", slow.Load(), time.Since(start))
	}
}

// The lease of a handler is its own: a call longer than it is delivered again, one shorter is not.
func TestTheLeaseOfAHandlerIsItsOwn(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	h := th("short", func(context.Context, http.Handler, Event) error {
		if calls.Add(1) == 1 { // the first call outlives the lease: it ends when the message is delivered again
			for end := time.Now().Add(pgtest.Patience); calls.Load() < 2 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			}
		}
		return nil
	})
	h.Lease, h.Runners = time.Second, 2
	_, ts := postgresApp(t, []Interface{Order{}}, withHandler(h), quick)
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	for end := time.Now().Add(pgtest.Patience); calls.Load() < 2 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if calls.Load() < 2 {
		t.Errorf("a call of 2.5 s under a lease of 1 s was made %d time, want delivered again", calls.Load())
	}
}

// RetryAt, wrapped or not, gives the attempt back: twelve waits on a message of ten attempts, then delivered; the sibling is called once.
func TestRetryAtNeverBuriesAndTheSiblingIsCalledOnce(t *testing.T) {
	t.Parallel()
	var waits, sibling atomic.Int32
	var attempts atomic.Int32 // the largest Event.Attempt seen
	a := th("waiter", func(_ context.Context, _ http.Handler, e Event) error {
		if int32(e.Attempt) > attempts.Load() {
			attempts.Store(int32(e.Attempt))
		}
		if waits.Add(1) <= 12 {
			return fmt.Errorf("not yet: %w", RetryAt(time.Now().Add(-time.Hour))) // the past means now
		}
		return nil
	})
	_, ts := postgresApp(t, []Interface{Order{}}, withHandler(a), withHandler(th("sib", func(context.Context, http.Handler, Event) error { sibling.Add(1); return nil })), quick)
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	for end := time.Now().Add(pgtest.Patience); waits.Load() < 13 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
	time.Sleep(100 * time.Millisecond)
	if waits.Load() != 13 || sibling.Load() != 1 || attempts.Load() != 1 {
		t.Errorf("waiter called %d times (want 13), sibling %d (want 1), highest Event.Attempt %d (want 1)", waits.Load(), sibling.Load(), attempts.Load())
	}
}

// One runner of the app forgets the delivered rows, whatever the handlers and their Runners.
func TestOnlyOneRunnerOfTheAppPurges(t *testing.T) {
	t.Parallel()
	var all, purging atomic.Int32
	old := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) {
		all.Add(1)
		if r.Purge {
			purging.Add(1)
		}
	})

	defer tuneOf(t).tuneOutbox.Store(old)
	a, b := th("a", nil), th("b", nil)
	a.Runners, b.Runners = 3, 2
	stop := startOutbox(testdb.NewStore(t), http.NotFoundHandler(), config{handlers: []Handler{a, b}, tune: tuneOf(t)}, nil)
	stop()
	if all.Load() != 5 || purging.Load() != 1 {
		t.Errorf("%d runners, %d of them purge: want 5 and 1", all.Load(), purging.Load())
	}
}

// A handler that answers RetryAt with the zero time, or a time in the past, is called again after a poll, not in a loop (a provider
// whose RetryAfter is zero does this).
func TestRetryAtThatIsNotInTheFutureWaitsAPoll(t *testing.T) {
	t.Parallel()
	old := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) { r.Poll = 50 * time.Millisecond })
	defer tuneOf(t).tuneOutbox.Store(old)
	var calls atomic.Int32
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "zero")
	stop := startOutbox(s, nil, config{handlers: []Handler{{Name: "zero", Func: func(context.Context, http.Handler, Event) error {
		calls.Add(1)
		return RetryAt(time.Time{})
	}}}, tune: tuneOf(t)},

		nil)
	defer stop()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		return tx.EnqueueAll([]model.Message{model.Message{ID: model.NewID(), Handler: "zero", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}})
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if n := calls.Load(); n < 2 || n > 14 {
		t.Errorf("called %d times in 0.5 s with a poll of 50 ms, want about 10", n)
	}
}

// The Lease of a handler is the lease of its runners: 90 seconds is not cut to the default minute (a call of that length is not delivered twice).
func TestTheLeaseOfAHandlerReachesItsRunners(t *testing.T) {
	t.Parallel()
	old := tuneOf(t).tuneOutbox.Load()
	got := map[string]time.Duration{}
	var mu sync.Mutex
	tune(t, func(r *outbox.Runner) { mu.Lock(); got[r.Handler] = r.Lease; mu.Unlock() })
	defer tuneOf(t).tuneOutbox.Store(old)
	slow, plain := th("slow", nil), th("plain", nil)
	slow.Lease = 90 * time.Second
	startOutbox(testdb.NewStore(t), http.NotFoundHandler(), config{handlers: []Handler{slow, plain}, tune: tuneOf(t)}, nil)()
	if got["slow"] != 90*time.Second || got["plain"] != outbox.Lease {
		t.Errorf("leases %v, want slow 90s and plain %v", got, outbox.Lease)
	}
}

// Close waits for every runner of a handler, not the first: with three runners and three calls in flight it returns only after the last ends.
func TestCloseWaitsForEveryRunnerOfAHandler(t *testing.T) {
	t.Parallel()
	in, release := make(chan struct{}, 3), make(chan struct{})
	h := th("many", func(context.Context, http.Handler, Event) error { in <- struct{}{}; <-release; return nil })
	h.Runners = 3
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "many")
	stop := startOutbox(s, nil, config{handlers: []Handler{h}, tune: tuneOf(t)}, nil)
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for range 3 {
			if err := tx.EnqueueAll([]model.Message{model.Message{ID: model.NewID(), Handler: "many", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		select {
		case <-in:
		case <-time.After(pgtest.Patience):
			t.Fatal("fewer than three calls in flight")
		}
	}
	closed := make(chan struct{})
	go func() { stop(); close(closed) }()
	for i := 1; i <= 3; i++ {
		select {
		case <-closed:
			t.Fatalf("Close returned with %d calls still in flight", 4-i)
		case <-time.After(100 * time.Millisecond):
		}
		release <- struct{}{}
	}
	select {
	case <-closed:
	case <-time.After(pgtest.Patience):
		t.Fatal("Close did not return after the last call")
	}
}
