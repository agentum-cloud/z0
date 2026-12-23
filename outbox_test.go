// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

// quick makes every runner of the app poll fast: it sets the runner hook of the app's tuning (the test's, when withTuning came first, as every
// maker of the tests gives it; else one of the app's own), from here on in the test.
func quick(c *config) {
	if c.tune == nil {
		c.tune = new(tuning)
	}
	f := func(r *outbox.Runner) { r.Poll = 5 * time.Millisecond }
	c.tune.tuneOutbox.Store(&f)
}

// tune sets what the runner hook of t's tuning adjusts in each runner an app of t starts from here on; a test keeps tuneOf(t).tuneOutbox.Load()
// and puts it back.
func tune(t testing.TB, f func(*outbox.Runner)) { tuneOf(t).tuneOutbox.Store(&f) }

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

// waitN is the n events the handler gets: PostgreSQL delivers the events of one due instant in no set order, so a test finds them by content.
func (s *sink) waitN(t *testing.T, n int) []Event {
	t.Helper()
	var es []Event
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		es = append([]Event(nil), s.events...)
		s.mu.Unlock()
		if len(es) >= n {
			break
		}
	}
	if len(es) != n {
		t.Fatalf("%d events, want %d", len(es), n)
	}
	return es
}

func (s *sink) ops(t *testing.T, want ...string) []Event {
	t.Helper()
	var got []string
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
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
	t.Parallel()
	s := &sink{}
	_, ts := postgresApp(t, []Interface{Order{}}, withHandler(th("h1", s.handle)), quick)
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

// The outbox and the owner declarations are core's tables, in every app's DDL (core's flow handler is always registered, and a table is
// always in force); a handler of the app adds no table.
func TestTheOutboxAndOwnerTablesAreInEveryDDL(t *testing.T) {
	t.Parallel()
	code, out, _ := do(t, envOf(), []Interface{Order{}}, "ddl")
	for _, want := range []string{`CREATE TABLE "z0_outbox"`, "z0_outbox_due_idx", `CREATE TABLE "z0_outbox_instances"`, `CREATE TABLE "z0_owner"`} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("ddl without a handler of the app: %d, no %q", code, want)
		}
	}
	var o, e syncBuffer
	h := withHandler(th("h2", func(context.Context, http.Handler, Event) error { return nil }))
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Order{}}, h); code != 0 || o.String() != out {
		t.Errorf("ddl with a handler of the app: %d %s, equal to the DDL without: %t", code, e.String(), o.String() == out)
	}
}

func TestCloseWaitsForTheHandlerInFlightButNotLonger(t *testing.T) {
	t.Parallel()
	// in holds one: a handler that starts before the test waits on it is not lost (unbuffered, the send was dropped and both waited forever)
	in, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	tuneOf(t).handlerGrace.Set(100 * time.Millisecond)
	defer tuneOf(t).handlerGrace.Set(0)
	a, ts := postgresApp(t, []Interface{Order{}}, quick, withHandler(th("h3", func(ctx context.Context, _ http.Handler, e Event) error {
		select {
		case in <- struct{}{}:
		default:
		}
		<-release
		return nil
	})))
	if c, _ := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatal(c)
	}
	<-in
	t0 := time.Now()
	a.Close()
	if d := time.Since(t0); d < 90*time.Millisecond || d > 5*time.Second*raceScale { // the handler is released only after Close returns
		t.Errorf("Close took %v with the handler in flight", d)
	}
}

func TestServeOnADatabaseWithoutTheOutboxTableRefusesWhenAHandlerIsRegistered(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops a table
	u := applied(t)
	h := withHandler(th("h4", func(context.Context, http.Handler, Event) error { return nil }))
	var o, e syncBuffer
	exec(t, u, "DROP TABLE z0_outbox CASCADE") // (the view outbox_messages goes with it) // the seeded DDL has it: core's own handler of the flow runs needs it where tables are wired
	code := run(context.Background(), nil, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), h)...)
	if code != 1 || !strings.Contains(e.String(), `table "z0_outbox" is missing`) || !strings.Contains(e.String(), "ddl") {
		t.Fatalf("%d %s", code, e.String())
	}
}

// Instances must 1: the registry of the instances is core's beside the outbox, and the start check refuses a database without it.
func TestServeOnADatabaseWithoutTheRegistryOfTheInstancesRefuses(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops a table
	u := applied(t)
	var o, e syncBuffer
	exec(t, u, "DROP TABLE z0_outbox_instances")
	code := run(context.Background(), nil, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if code != 1 || !strings.Contains(e.String(), `table "z0_outbox_instances" is missing`) {
		t.Fatalf("%d %s", code, e.String())
	}
}

func TestTwoAppsOnOneDatabaseDeliverEachEventOnce(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	var o, e syncBuffer
	nop := withHandler(th("h5", func(context.Context, http.Handler, Event) error { return nil }))
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), nop)...); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	var mu sync.Mutex
	seen := map[string]int{}
	h := withHandler(th("h6", func(_ context.Context, _ http.Handler, ev Event) error {
		mu.Lock()
		seen[ev.ID]++
		mu.Unlock()
		return nil
	}))
	var urls []string
	for range 2 {
		a, err := newEnv(envOf("DATABASE_URL", u), []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), h, quick)...)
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
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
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
	t.Parallel()
	u := scratch(t)
	var o, e syncBuffer
	nop := withHandler(th("h7", func(context.Context, http.Handler, Event) error { return nil }))
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), nop)...); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	tuneOf(t).handlerGrace.Set(100 * time.Millisecond)
	defer tuneOf(t).handlerGrace.Set(0)
	oldTune := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) { r.Poll, r.Lease = 5*time.Millisecond, 400*time.Millisecond })
	defer tuneOf(t).tuneOutbox.Store(oldTune)
	in, release := make(chan string, 1), make(chan struct{})
	defer close(release)
	a, err := newEnv(envOf("DATABASE_URL", u), []Interface{Order{}}, append([]Option{withTuning(tuneOf(t))}, append(allowAllSeed([]Interface{Order{}}), withHandler(th("h8", func(_ context.Context, _ http.Handler, ev Event) error {
		in <- ev.ID
		<-release
		return nil
	})))...)...)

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
	b, err := newEnv(envOf("DATABASE_URL", u), []Interface{Order{}}, append([]Option{withTuning(tuneOf(t))}, append(allowAllSeed([]Interface{Order{}}), withHandler(th("h8", func(_ context.Context, _ http.Handler, ev Event) error { got <- ev.ID; return nil })))...)...) // the same handler: the row is its
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	select {
	case id := <-got:
		if id != first {
			t.Errorf("redelivered as %s, first delivery %s", id, first)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("the message was not delivered again after its lease")
	}
}

func TestMigrateDiffAndCheckKnowTheOutboxWithOrWithoutAHandler(t *testing.T) {
	t.Parallel()
	g := envOf("Z0_DEV_DATABASE_URL", scratch(t))
	dir := t.TempDir() + "/migrations"
	h := withHandler(th("h10", func(context.Context, http.Handler, Event) error { return nil }))
	mig := func(opts []Option, args ...string) (int, string) {
		var o, e syncBuffer
		code := run(context.Background(), append([]string{"migrate"}, args...), g, nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
		return code, o.String() + e.String()
	}
	if code, out := mig([]Option{h}, "diff", "-dir", dir, "a_create"); code != 0 {
		t.Fatalf("diff: %d %s", code, out)
	}
	if code, out := mig([]Option{h}, "check", "-dir", dir); code != 0 {
		t.Errorf("check with the handler: %d %s", code, out)
	}
	var o, e syncBuffer // core's flow handler is in every app: the outbox is every app's, so a check with none of the app's own handlers agrees
	if code := run(context.Background(), []string{"migrate", "check", "-dir", dir}, g, nil, &o, &e, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...); code != 0 {
		t.Errorf("check without a handler of the app: %d %s %s", code, o.String(), e.String())
	}
	if code, out := mig([]Option{h}, "lint", "-dir", dir); code != 0 {
		t.Errorf("lint: %d %s", code, out)
	}
}

// Event, Request and Principal are not comparable, so adding a slice or a map member to one is no Breaking change: a test that
// fails if one becomes comparable (docs/outbox.md, docs/stability.md).
func TestTheValueTypesOfTheAPIAreNotComparable(t *testing.T) {
	t.Parallel()
	for _, v := range []any{Event{}, Request{}, Principal{}} {
		if reflect.TypeOf(v).Comparable() {
			t.Errorf("%T is comparable: a later slice or map member would be a Breaking change", v)
		}
	}
}

// order records the calls of several handlers: "name:event id".
type order struct {
	mu    sync.Mutex
	calls []string
}

func (o *order) handler(name string, fail func(attempt int) error) func(context.Context, http.Handler, Event) error {
	attempts := map[string]int{}
	return func(_ context.Context, _ http.Handler, e Event) error {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.calls = append(o.calls, name+":"+e.Resource)
		attempts[e.ID]++
		if fail != nil {
			return fail(attempts[e.ID])
		}
		return nil
	}
}

func (o *order) wait(t *testing.T, n int) []string {
	t.Helper()
	snapshot := func() []string {
		o.mu.Lock()
		defer o.mu.Unlock()
		return append([]string(nil), o.calls...)
	}
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline) && len(snapshot()) < n; time.Sleep(10 * time.Millisecond) {
	}
	return snapshot()
}

// Several handlers each see every event once when all succeed, one after another in the order given.
func TestSeveralHandlersEachSeeEveryEventOnceInOrder(t *testing.T) {
	t.Parallel()
	var o order
	_, ts := postgresApp(t, []Interface{Order{}}, withHandler(th("h14", o.handler("a", nil))), withHandler(th("h15", o.handler("b", nil))), withHandler(th("h16", o.handler("c", nil))), quick)
	for i := range 3 {
		if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A`+string(rune('1'+i))+`"}`, ""); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
	}
	o.wait(t, 9)
	time.Sleep(100 * time.Millisecond) // a delivery that repeats would show by now
	got := o.wait(t, 9)
	slices.Sort(got) // each handler has its own runner: the order between handlers is not fixed
	if want := "a:order a:order a:order b:order b:order b:order c:order c:order c:order"; strings.Join(got, " ") != want {
		t.Errorf("calls %v, want %s", got, want)
	}
}

// A failing handler is called again and its sibling is not, whichever of them fails: each has its own row; a panic is a failure.
func TestAFailingHandlerIsCalledAgainAndItsSiblingIsNot(t *testing.T) {
	t.Parallel()
	failures := map[string]func(int) error{
		"error": func(n int) error {
			if n == 1 {
				return errors.New("no")
			}
			return nil
		},
		"panic": func(n int) error {
			if n == 1 {
				panic("boom")
			}
			return nil
		},
	}
	for name, fail := range failures {
		for _, second := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s second=%t", name, second), func(t *testing.T) {
				var o order
				a, b := o.handler("a", fail), o.handler("b", nil)
				if second { // the first succeeds and the second fails: still both again
					a, b = o.handler("a", nil), o.handler("b", fail)
				}
				_, ts := postgresApp(t, []Interface{Order{}}, withHandler(th("h17", a)), withHandler(th("h18", b)), quick)
				if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
					t.Fatalf("create: %d %s", c, b)
				}
				o.wait(t, 3)
				time.Sleep(100 * time.Millisecond) // a repeat of the sibling would show by now
				got := o.wait(t, 3)
				slices.Sort(got)
				want := "a:order a:order b:order" // only the handler that failed is called again: the other has its own row
				if second {
					want = "a:order b:order b:order"
				}
				if strings.Join(got, " ") != want {
					t.Errorf("calls %v, want %s", got, want)
				}
			})
		}
	}
}

// A message whose handler keeps failing does not stop the handlers from getting the messages that follow it.
func TestAFailingMessageDoesNotStopTheNextOnes(t *testing.T) {
	t.Parallel()
	var o order
	bad := func(n int) error { return errors.New("always") }
	var seen sync.Map
	_, ts := postgresApp(t, []Interface{Order{}, Note{}}, withHandler(th("h19", o.handler("a", bad), "order")), withHandler(th("h20", func(_ context.Context, _ http.Handler, e Event) error {
		seen.Store(e.Resource, true)
		return nil
	}, "note")),
		quick)
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/notes", `{"body":"x"}`, ""); c != 201 {
		t.Fatalf("note: %d %s", c, b)
	}
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, ok := seen.Load("note"); ok {
			return
		}
	}
	t.Error("the note was never delivered behind the failing order")
}

// A handler is for its own resources, and the outbox holds the events of all of them: the events of a resource nobody named are not made.
func TestSeveralHandlersGetTheEventsOfTheirOwnResources(t *testing.T) {
	t.Parallel()
	var o order
	_, ts := postgresApp(t, []Interface{Order{}, Note{}}, withHandler(th("h21", o.handler("a", nil), "order")), withHandler(th("h22", o.handler("b", nil), "note")), withHandler(th("h23", o.handler("all", nil))), quick)
	if c, b := send(t, "POST", ts.URL+"/notes", `{"body":"x"}`, ""); c != 201 {
		t.Fatalf("note: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("order: %d %s", c, b)
	}
	o.wait(t, 4)
	time.Sleep(100 * time.Millisecond)
	got := o.wait(t, 4)
	slices.Sort(got) // each handler has its own runner: the order between handlers is not fixed
	if want := "a:order all:note all:order b:note"; strings.Join(got, " ") != want {
		t.Errorf("calls %v, want %s", got, want)
	}
}

// With handlers for named resources only, the others leave no event.
func TestTheOutboxHoldsTheEventsOfTheNamedResourcesOfAllHandlers(t *testing.T) {
	t.Parallel()
	c := config{}
	for _, o := range []Option{withHandler(th("h24", nopHandler, "order")), withHandler(th("h25", nopHandler, "note"))} {
		o(&c)
	}
	want := []model.OutboxHandler{{Name: "h24", Resources: []string{"order"}}, {Name: "h25", Resources: []string{"note"}}}
	if got := c.outboxHandlers(); !slices.EqualFunc(got, want, func(a, b model.OutboxHandler) bool { return a.Name == b.Name && slices.Equal(a.Resources, b.Resources) }) {
		t.Errorf("handlers %v, want %v", got, want)
	}
	withHandler(th("h26", nopHandler))(&c)
	if got := c.outboxHandlers(); len(got) != 3 || len(got[2].Resources) != 0 {
		t.Errorf("a handler for every resource: %v", got)
	}
}

func nopHandler(context.Context, http.Handler, Event) error { return nil }

// Close waits for the handler in flight of any of them.
func TestCloseWaitsForEveryHandlerInFlight(t *testing.T) {
	t.Parallel()
	in, release := make(chan struct{}, 1), make(chan struct{})
	tuneOf(t).handlerGrace.Set(5 * time.Second)
	defer tuneOf(t).handlerGrace.Set(0)
	var second atomic.Bool
	a, ts := postgresApp(t, []Interface{Order{}}, quick, withHandler(th("h27", nopHandler)), withHandler(th("h28", func(context.Context, http.Handler, Event) error {
		in <- struct{}{}
		<-release
		second.Store(true)
		return nil
	})))
	if c, _ := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatal(c)
	}
	<-in
	go func() { time.Sleep(150 * time.Millisecond); close(release) }()
	a.Close()
	if !second.Load() {
		t.Error("Close returned while the second handler was in flight")
	}
}

// th is a Handler of a test: name, function, and the resources it is for. A handler for every resource does not see the events of the
// start's seeds (the decision tables put in force): the test counts its own events.
func th(name string, f func(context.Context, http.Handler, Event) error, resources ...string) Handler {
	if f != nil && len(resources) == 0 {
		inner := f
		f = func(ctx context.Context, api http.Handler, e Event) error {
			if strings.HasPrefix(e.Resource, "decision") {
				return nil
			}
			return inner(ctx, api, e)
		}
	}
	return Handler{Name: name, Func: f, Resources: resources}
}

// withHandler is the Option of a plugin with the Handler h alone, for a test that has no use for the Handler it returns.
func withHandler(h Handler) Option {
	_, o := plugHandler(h)
	return o
}

// A Name that is empty, not of the form [a-z][a-z0-9_]* with at most 40 characters, or given twice is refused by New and by Run (exit 2).
func TestWithHandlerNameIsRefused(t *testing.T) {
	t.Parallel()
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for name, hs := range map[string][]Handler{
		"empty":     {{Func: nop}},
		"upper":     {{Name: "Charge", Func: nop}},
		"digit":     {{Name: "1a", Func: nop}},
		"upper in":  {{Name: "cHarge", Func: nop}},
		"underline": {{Name: "_a", Func: nop}},
		"dash":      {{Name: "a-b", Func: nop}},
		"too long":  {{Name: "a" + strings.Repeat("b", 40), Func: nop}},
		"duplicate": {{Name: "a", Func: nop}, {Name: "a", Func: nop}},
		"far twin":  {{Name: "a", Func: nop}, {Name: "b", Func: nop}, {Name: "a", Func: nop}},
	} {
		opts := []Option{}
		for _, h := range hs {
			opts = append(opts, withHandler(h))
		}
		if a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...); err == nil || exitCode(err) != 2 {
			if a != nil {
				a.Close()
			}
			t.Errorf("%s: New: %v", name, err)
		}
		var o, e syncBuffer
		ctx, stop := context.WithTimeout(context.Background(), pgtest.Patience)
		code := run(ctx, nil, pgEnv(t, []Interface{Order{}}), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
		stop()
		if code != 2 || !strings.Contains(e.String(), "Plugin.Name") {
			t.Errorf("%s: Run exits %d: %q", name, code, e.String())
		}
	}
	for _, n := range []string{"a", "a_1", "a" + strings.Repeat("b", 39)} { // one character, digit and underscore, 40 characters
		a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), withHandler(Handler{Name: n, Func: nop}))...)
		if err != nil {
			t.Fatalf("the Name %q: %v", n, err)
		}
		a.Close()
	}
	_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), withHandler(Handler{Func: nop}))...)
	if err == nil || !strings.Contains(err.Error(), "of plugin 1 is required") {
		t.Errorf("an empty Name: %v", err)
	}
	_, err = pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), withHandler(Handler{Name: "a", Func: nop}), withHandler(Handler{Name: "Ab", Func: nop}))...)
	if err == nil || !strings.Contains(err.Error(), `"Ab" of plugin 2 must match`) {
		t.Errorf("a Name of a wrong form says which plugin has it: %v", err)
	}
	_, err = pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), withHandler(Handler{}))...)
	if err == nil || !strings.Contains(err.Error(), "plugin 1") {
		t.Errorf("a Handler with no Name and no Func names its position: %v", err)
	}
}

// A nil Func is no refusal: it is a Func-less Handler, only an authority, a mark with no outbox (TestAHandlerWithNoFuncHasNoOutbox), alone or
// beside a good one. What it declares for an outbox is refused (TestAFunclessHandlerWithAnOutboxMemberIsRefused), and Run exits 2 for that.
func TestAFunclessHandlerIsOnlyAnAuthority(t *testing.T) {
	t.Parallel()
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for name, opts := range map[string][]Option{
		"nil":          {withHandler(th("h11", nil))},
		"nil after ok": {withHandler(th("h12", nop)), withHandler(th("h13", nil))},
	} {
		a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
		if err != nil {
			t.Errorf("%s: New: %v", name, err)
			continue
		}
		a.Close()
	}
	var o, e syncBuffer
	ctx, stop := context.WithTimeout(context.Background(), pgtest.Patience)
	defer stop()
	if code := run(ctx, nil, pgEnv(t, []Interface{Order{}}), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), withHandler(th("h14", nil, "order")))...); code != 2 || !strings.Contains(e.String(), "Plugin.Handler") {
		t.Errorf("a Func-less Handler that declares Resources: Run exits %d: %q", code, e.String())
	}
}

// The error of a failing delivery, which the runner logs, names the handler, for an error and for a panic.
func TestAFailingHandlerIsNamedInItsError(t *testing.T) {
	t.Parallel()
	for what, f := range map[string]func(context.Context, http.Handler, Event) error{
		"error": func(context.Context, http.Handler, Event) error { return errors.New("boom") },
		"panic": func(context.Context, http.Handler, Event) error { panic("boom") },
	} {
		err := callHandler(context.Background(), Handler{Name: "charge", Func: f}, nil, Event{})
		if err == nil || !strings.Contains(err.Error(), "handler charge:") || (what == "error" && !strings.Contains(err.Error(), "boom")) { // a panic names its type, not its value: TestAHandlerPanicNamesTheTypeNotTheValue
			t.Errorf("%s: %v", what, err)
		}
	}
	err := callHandler(context.Background(), Handler{Name: "charge", Func: func(context.Context, http.Handler, Event) error { return fs.ErrNotExist }}, nil, Event{})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the wrap hides the cause: %v", err)
	}
}
