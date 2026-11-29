// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// quick makes a runner poll fast, for a test.
func quick(c *config) {
	c.tune = func(r *outbox.Runner) { r.Poll = 5 * time.Millisecond }
}

// sink is a handler that keeps what it got.
type sink struct {
	mu     sync.Mutex
	events []Event
	actor  bool
}

func (s *sink) handle(ctx context.Context, _ http.Handler, e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
	if model.ActorFrom(ctx).ID != "" {
		s.actor = true
	}
	return nil
}

func (s *sink) ops(t *testing.T, want ...string) []Event {
	t.Helper()
	var got []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		got = got[:0]
		for _, e := range s.events {
			got = append(got, string(e.Op))
		}
		s.mu.Unlock()
		if strings.Join(got, " ") == strings.Join(want, " ") {
			break
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("events %v, want %v", got, want)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

func TestAHandlerGetsOneEventPerWriteAndNoActor(t *testing.T) {
	s := &sink{}
	_, ts := memoryApp(t, []Interface{Order{}}, WithHandler(s.handle), quick)
	c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, "")
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(b), &rec)
	if c, b := send(t, "PATCH", ts.URL+"/orders/"+rec.ID, `{"number":"A2"}`, "", "If-Match", `"1"`); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	if c, _ := send(t, "POST", ts.URL+"/orders", `{}`, ""); c != 400 { // refused: no event
		t.Fatalf("duplicate: %d", c)
	}
	es := s.ops(t, "create", "patch")
	if es[0].Resource != "order" || es[0].RecordID != rec.ID || es[0].Version != 1 || es[1].Version != 2 || es[0].ID == es[1].ID || es[0].At.IsZero() {
		t.Errorf("events %+v", es)
	}
	if s.actor {
		t.Error("the handler's context has an actor")
	}
}

func TestWithoutAHandlerThereIsNoOutboxTable(t *testing.T) {
	code, out, _ := do(t, envOf(), []Interface{Order{}}, "ddl")
	if code != 0 || strings.Contains(out, "z0_outbox") {
		t.Fatalf("ddl without a handler: %d, has the outbox: %t", code, strings.Contains(out, "z0_outbox"))
	}
	var o, e syncBuffer
	h := WithHandler(func(context.Context, http.Handler, Event) error { return nil })
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Order{}}, h); code != 0 || !strings.Contains(o.String(), `CREATE TABLE "z0_outbox"`) || !strings.Contains(o.String(), "z0_outbox_due_idx") {
		t.Fatalf("ddl with a handler: %d %s", code, e.String())
	}
	if !strings.HasPrefix(o.String(), out) {
		t.Error("the DDL with a handler does not start with the DDL without")
	}
}

func TestCloseWaitsForTheHandlerInFlightButNotLonger(t *testing.T) {
	in, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	old := handlerGrace
	handlerGrace = 100 * time.Millisecond
	defer func() { handlerGrace = old }()
	a, ts := memoryApp(t, []Interface{Order{}}, quick, WithHandler(func(ctx context.Context, _ http.Handler, e Event) error {
		select {
		case in <- struct{}{}:
		default:
		}
		<-release
		return nil
	}))
	if c, _ := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatal(c)
	}
	<-in
	t0 := time.Now()
	a.Close()
	if d := time.Since(t0); d < 90*time.Millisecond || d > 5*time.Second {
		t.Errorf("Close took %v with the handler in flight", d)
	}
}

func TestServeOnADatabaseWithoutTheOutboxTableRefusesWhenAHandlerIsRegistered(t *testing.T) {
	u := applied(t)
	h := WithHandler(func(context.Context, http.Handler, Event) error { return nil })
	var o, e syncBuffer
	code := run(context.Background(), nil, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Order{}}, h)
	if code != 1 || !strings.Contains(e.String(), `table "z0_outbox" is missing`) || !strings.Contains(e.String(), "ddl") {
		t.Fatalf("%d %s", code, e.String())
	}
}

func TestTwoAppsOnOneDatabaseDeliverEachEventOnce(t *testing.T) {
	u := scratch(t)
	var o, e syncBuffer
	nop := WithHandler(func(context.Context, http.Handler, Event) error { return nil })
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Order{}}, nop); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	var mu sync.Mutex
	seen := map[string]int{}
	h := WithHandler(func(_ context.Context, _ http.Handler, ev Event) error {
		mu.Lock()
		seen[ev.ID]++
		mu.Unlock()
		return nil
	})
	t.Setenv("DATABASE_URL", u)
	var urls []string
	for range 2 {
		a, err := New([]Interface{Order{}}, h, quick)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		defer a.Close()
		defer ts.Close()
		urls = append(urls, ts.URL)
	}
	for i := range 40 {
		if c, b := send(t, "POST", urls[i%2]+"/orders", `{"number":"N`+string(rune('a'+i%26))+string(rune('a'+i/26))+`"}`, ""); c != 201 {
			t.Fatalf("%d %s", c, b)
		}
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n == 40 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 40 {
		t.Fatalf("%d events delivered, want 40", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("%s delivered %d times", id, n)
		}
	}
}

// A runner that dies holding a message (here: one whose handler never returns) is recovered by the lease: another app delivers the same
// message, with the same id.
func TestAMessageHeldByAStuckRunnerIsDeliveredAgainAfterTheLease(t *testing.T) {
	u := scratch(t)
	var o, e syncBuffer
	nop := WithHandler(func(context.Context, http.Handler, Event) error { return nil })
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Order{}}, nop); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	old := handlerGrace
	handlerGrace = 100 * time.Millisecond
	defer func() { handlerGrace = old }()
	t.Setenv("DATABASE_URL", u)
	short := func(c *config) {
		c.tune = func(r *outbox.Runner) { r.Poll, r.Lease = 5*time.Millisecond, 400*time.Millisecond }
	}
	in, release := make(chan string, 1), make(chan struct{})
	defer close(release)
	a, err := New([]Interface{Order{}}, short, WithHandler(func(_ context.Context, _ http.Handler, ev Event) error {
		in <- ev.ID
		<-release // the runner "dies": its handler never ends
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts := httptest.NewServer(a)
	defer ts.Close()
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	first := <-in
	got := make(chan string, 1)
	b, err := New([]Interface{Order{}}, short, WithHandler(func(_ context.Context, _ http.Handler, ev Event) error { got <- ev.ID; return nil }))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	select {
	case id := <-got:
		if id != first {
			t.Errorf("redelivered as %s, first delivery %s", id, first)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the message was not delivered again after its lease")
	}
}

func TestMigrateDiffAndCheckKnowTheOutboxOnlyWithAHandler(t *testing.T) {
	g := envOf("Z0_DEV_DATABASE_URL", scratch(t))
	dir := t.TempDir() + "/migrations"
	h := WithHandler(func(context.Context, http.Handler, Event) error { return nil })
	mig := func(opts []Option, args ...string) (int, string) {
		var o, e syncBuffer
		code := run(context.Background(), append([]string{"migrate"}, args...), g, nil, &o, &e, []Interface{Order{}}, opts...)
		return code, o.String() + e.String()
	}
	if code, out := mig([]Option{h}, "diff", "-dir", dir, "a_create"); code != 0 {
		t.Fatalf("diff: %d %s", code, out)
	}
	if code, out := mig([]Option{h}, "check", "-dir", dir); code != 0 {
		t.Errorf("check with the handler: %d %s", code, out)
	}
	if code, out := mig(nil, "check", "-dir", dir); code != 1 || !strings.Contains(out, "z0_outbox") {
		t.Errorf("check without the handler: %d %s", code, out)
	}
	if code, out := mig([]Option{h}, "lint", "-dir", dir); code != 0 {
		t.Errorf("lint: %d %s", code, out)
	}
}

// A second WithHandler, or a nil one, is refused by New and by Run (exit 2), never a handler silently replaced or none.
func TestWithHandlerTwiceOrNilIsRefused(t *testing.T) {
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for name, opts := range map[string][]Option{
		"twice": {WithHandler(nop), WithHandler(nop)},
		"nil":   {WithHandler(nil)},
	} {
		if a, err := New([]Interface{Order{}}, append([]Option{InMemory()}, opts...)...); err == nil || exitCode(err) != 2 {
			if a != nil {
				a.Close()
			}
			t.Errorf("%s: New: %v", name, err)
		}
		var o, e syncBuffer
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second) // a Run that accepts the setup serves until then
		code := run(ctx, nil, envOf("Z0_STORE", "memory"), nil, &o, &e, []Interface{Order{}}, opts...)
		stop()
		if code != 2 || !strings.Contains(e.String(), "WithHandler") {
			t.Errorf("%s: Run exits %d: %q", name, code, e.String())
		}
	}
}

// Event, Request and Principal are not comparable, so adding a slice or a map member to one is no Breaking change: a test that
// fails if one becomes comparable (docs/outbox.md, docs/stability.md).
func TestTheValueTypesOfTheAPIAreNotComparable(t *testing.T) {
	for _, v := range []any{Event{}, Request{}, Principal{}} {
		if reflect.TypeOf(v).Comparable() {
			t.Errorf("%T is comparable: a later slice or map member would be a Breaking change", v)
		}
	}
}
