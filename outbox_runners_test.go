// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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
		"1024 runners":     {Handler{Runners: 1024}, ""},
		"1025":             {Handler{Runners: 1025}, "Runners 1025"},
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
	// the slow calls hold until free() below, so a fast handler they delayed would wait past any bound: the bound only ends the wait
	for time.Since(start) < 3*time.Second*raceScale && fast.Load() < 20 {
		time.Sleep(10 * time.Millisecond)
	}
	if fast.Load() != 20 {
		t.Errorf("the fast handler delivered %d of 20 in %s: the slow one delayed it", fast.Load(), time.Since(start))
	}
	eventually(t, "four slow calls at once", func() bool { return inflight.Load() == 4 })
	free()
	// the four runners are the check above; once freed each call returns at once
	for time.Since(start) < 15*time.Second*raceScale && slow.Load() < 20 {
		time.Sleep(50 * time.Millisecond)
	}
	if slow.Load() != 20 || time.Since(start) >= 15*time.Second*raceScale {
		t.Errorf("the slow handler with 4 runners delivered %d of 20 in %s, want 20 in under %s", slow.Load(), time.Since(start), 15*time.Second*raceScale)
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

// One runner of the app forgets the delivered rows, whatever the handlers and their Runners; a handler has one runner (its claim loop) with
// its Runners as the deliveries at once (1 for 0).
func TestOnlyOneRunnerOfTheAppPurges(t *testing.T) {
	t.Parallel()
	var all atomic.Int32
	var mu sync.Mutex
	slots := map[string]int{}
	var purging []string
	old := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) {
		all.Add(1)
		mu.Lock()
		if r.Purge {
			purging = append(purging, r.Handler)
		}
		slots[r.Handler] = r.Runners
		mu.Unlock()
	})

	defer tuneOf(t).tuneOutbox.Store(old)
	a, b, c := th("a", nil), th("b", nil), th("c", nil)
	a.Runners, b.Runners = 3, 1024
	stop := startOutbox(testdb.NewStore(t), http.NotFoundHandler(), config{handlers: []Handler{a, b, c}, tune: tuneOf(t)}, nil)
	stop()
	mu.Lock()
	defer mu.Unlock()
	if all.Load() != 3 || !slices.Equal(purging, []string{"a"}) || slots["a"] != 3 || slots["b"] != 1024 || slots["c"] != 1 {
		t.Errorf("%d runners, the purging ones %v, slots %v: want 3, the first handler's alone, and a 3, b 1024, c 1", all.Load(), purging, slots)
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

// W6-OB Go-must 10 (Instances must 4): Close stops the claim loop, waits for every delivery and its end, then leaves the registry. While three
// calls are held, Close does not return and the instance's entry is there; once they end, Close returns with no call running, every row
// delivered (no end commits after it) and the entry gone.
func TestCloseEndsEveryDeliveryBeforeItLeaves(t *testing.T) {
	t.Parallel()
	in, release := make(chan struct{}, 3), make(chan struct{})
	var running atomic.Int32
	h := th("many", func(context.Context, http.Handler, Event) error {
		running.Add(1)
		defer running.Add(-1)
		in <- struct{}{}
		<-release
		return nil
	})
	h.Runners = 3
	schemas := []Interface{Order{}}
	opts := append(allowAllSeed(schemas), withHandler(h), quick)
	pg := pgStore(t, schemas, opts...)
	pool := newConfig([]Option{pg}).pool // WithPool's: it stays open after Close
	a, err := newEnv(ownedEnv(os.Getenv, opts), schemas, append([]Option{withTuning(tuneOf(t)), pg}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	defer ts.Close()
	for i := range 3 {
		if c, b := send(t, "POST", ts.URL+"/orders", fmt.Sprintf(`{"number":"C%d"}`, i), ""); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
	}
	for range 3 {
		select {
		case <-in:
		case <-time.After(pgtest.Patience):
			t.Fatal("fewer than three calls in flight")
		}
	}
	closed := make(chan struct{})
	go func() { a.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned with three calls in flight")
	case <-time.After(200 * time.Millisecond):
	}
	if n := len(entries(t, pool)); n != 1 {
		t.Errorf("%d entries of the instance while its deliveries run, want 1", n)
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(pgtest.Patience):
		t.Fatal("Close did not return after the calls ended")
	}
	var open int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = 'many' AND status <> 'delivered'`).Scan(&open); err != nil {
		t.Fatal(err)
	}
	if running.Load() != 0 || open != 0 || len(entries(t, pool)) != 0 {
		t.Errorf("after Close: %d calls running, %d rows not delivered, %d entries; want none of each", running.Load(), open, len(entries(t, pool)))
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
