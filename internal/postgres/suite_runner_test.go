// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/pgtest"
)

// RunRunner runs the tests of the outbox on top of the Store that mk returns: what the API writes (write_has_message,
// no_message_without_write) and what a Runner does with it (claim_exclusive, retry_bounded, terminates, effect_once_per_id),
// with a clock the test sets. The Store must keep model.OutboxTable.
func RunRunner(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	for name, fn := range map[string]func(*testing.T, model.Store){
		"WriteHasMessage":       emissionOfTheOps,
		"NoMessageWithoutWrite": emissionNone,
		"OnlyTheSet":            emissionSet,
		"RetriedOnce":           emissionRetried,
		"RetryBounded":          runnerRetryBounded,
		"ClaimExclusiveLease":   runnerLease,
		"Terminates":            runnerTerminates,
		"ClaimExclusiveRace":    runnerRace,
		"HandlerFailure":        runnerPanics,
		"RetryAt":               runnerRetryAt,
		"AttemptCountsFailures": runnerAttemptCountsFailures,
		"RetryAtInThePast":      runnerRetryAtInThePast,
		"StaleRetryAt":          runnerWaitFromAStaleRunner,
		"MatchChoosesRows":      matchChoosesRows,
		"MatchSees":             matchSides,
		"MatchFailsTheWrite":    matchFailsTheWrite,
		"MatchIsWriteTime":      matchIsWriteTime,
		"MatchRerun":            matchRerun,
		"MatchTagsAreCopies":    matchTagsAreCopies, "DryRun": dryRun,
	} {
		t.Run(name, func(t *testing.T) { fn(t, running(t, mk)) })
	}
}

// probe lists the messages that are new since its last call. It claims them far in the future, so it must be the only reader.
type probe struct {
	t    *testing.T
	s    model.Store
	seen map[string]bool
	n    int
}

func (p *probe) fresh() (out []model.Message) {
	p.t.Helper()
	p.n++
	now := t0.AddDate(100*p.n, 0, 0)
	for {
		m, ok := claim(p.t, p.s, "probe", now)
		if !ok {
			return out
		}
		if !p.seen[m.ID] {
			p.seen[m.ID] = true
			out = append(out, m)
		}
	}
}

// apiOver is the API of s as alice, with the outbox on for the resources named in only (every one when none).
func apiOver(t *testing.T, s model.Store, only ...string) http.Handler {
	t.Helper()
	rs, err := model.EnableOutbox(Resources(), []model.OutboxHandler{{Name: hd, Resources: only}})
	if err != nil {
		t.Fatal(err)
	}
	h, err := rest.Handler(rs, s)
	if err != nil {
		t.Fatal(err)
	}
	return versioned(as(h, "alice"))
}

// emissionOfTheOps: create, update, patch, delete and restore of one record are five messages, each of the write that made
// it, written pending with no data of the record; a restore of a live record writes nothing and so is no message.
func emissionOfTheOps(t *testing.T, s model.Store) {
	h, p := apiOver(t, s), &probe{t: t, s: s, seen: map[string]bool{}}
	id := mustCreate(t, h, "orders", `{"number":"A","total":1}`).rec["id"].(string)
	steps := []struct{ method, path, body, op string }{
		{"PUT", "", `{"number":"B"}`, "update"}, {"PATCH", "", `{"total":2}`, "patch"}, {"DELETE", "", "", "delete"}, {"POST", "/restore", "", "restore"},
	}
	got := p.fresh()
	for i, st := range steps {
		if len(got) != i+1 {
			t.Fatalf("after %d writes there are %d messages", i+1, len(got))
		}
		if r := call(h, st.method, "/orders/"+id+st.path, st.body); r.code/100 != 2 {
			t.Fatalf("%s: %d %s", st.op, r.code, r.body)
		}
		got = append(got, p.fresh()...)
	}
	if len(got) != 5 {
		t.Fatalf("%d messages after five writes, want 5", len(got))
	}
	for i, op := range []model.Op{model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore} {
		m := got[i]
		if m.Op != op || m.Version != int64(i+1) || m.RecordID != id || m.Resource != "order" || m.Actor != "alice" || m.Attempts != 1 {
			t.Errorf("message %d = %+v, want op %s version %d of %s", i, m, op, i+1, id)
		}
	}
	if r := call(h, "POST", "/orders/"+id+"/restore", ""); r.code != 200 || len(p.fresh()) != 0 {
		t.Errorf("a restore of a live record: %d, and it wrote a message", r.code)
	}
}

// emissionNone: a refused write (a missing version, a clash, a missing record), a batch that fails at its last operation and a
// replay of a request with the same Idempotency-Key write no message; a batch of three writes three, a replayed key one.
func emissionNone(t *testing.T, s model.Store) {
	h, p := apiOver(t, s), &probe{t: t, s: s, seen: map[string]bool{}}
	id := mustCreate(t, h, "orders", `{"number":"A"}`).rec["id"].(string)
	p.fresh()
	prod := `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"A"}`
	call(h, "POST", "/products", prod)
	p.fresh()
	for what, r := range map[string]reply{
		"a clash":         call(h, "POST", "/products", prod),
		"a stale version": call(h, "PATCH", "/orders/"+id, `{"total":1}`, "If-Match", `"9"`),
		"a missing one":   call(h, "PATCH", "/orders/"+unknown, `{"total":1}`),
		"an invalid body": call(h, "POST", "/orders", `{"total":"x"}`),
		"a failed batch": call(h, "POST", "/batch", `{"operations":[{"resource":"orders","op":"create","body":{"number":"D"}},`+
			`{"resource":"orders","op":"create","body":{"number":"E"}},{"resource":"orders","op":"delete","id":"`+unknown+`","if_match":1}]}`),
	} {
		if r.code < 400 {
			t.Errorf("%s: %d", what, r.code)
		}
		if n := len(p.fresh()); n != 0 {
			t.Errorf("%s wrote %d messages", what, n)
		}
	}
	three := `{"resource":"orders","op":"create","body":{"number":"%s"}}`
	if r := call(h, "POST", "/batch", `{"operations":[`+fmt.Sprintf(three, "X")+`,`+fmt.Sprintf(three, "Y")+`,`+fmt.Sprintf(three, "Z")+`]}`); r.code != 200 || len(p.fresh()) != 3 {
		t.Errorf("a batch of three: %d", r.code)
	}
	for range 2 {
		call(h, "POST", "/orders", `{"number":"K"}`, "Idempotency-Key", "k1")
	}
	if n := len(p.fresh()); n != 1 {
		t.Errorf("one request twice with one key wrote %d messages, want 1", n)
	}
	// no handler registered: the API over resources without the outbox writes none
	plain, err := rest.Handler(Resources(), s)
	if err != nil {
		t.Fatal(err)
	}
	if call(plain, "POST", "/orders", `{"number":"P"}`).code != 201 || len(p.fresh()) != 0 {
		t.Error("an API without an outbox wrote a message")
	}
}

// emissionSet: with the outbox on for the order resource only, a write of an order leaves its message and a write of a product, in one
// batch with it or alone, leaves none, whatever the op.
func emissionSet(t *testing.T, s model.Store) {
	h, p := apiOver(t, s, "order"), &probe{t: t, s: s, seen: map[string]bool{}}
	prod := `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"A"}`
	pid := mustCreate(t, h, "products", prod).rec["id"].(string)
	for _, r := range []reply{
		call(h, "PATCH", "/products/"+pid, `{"price":2}`), call(h, "DELETE", "/products/"+pid, ""), call(h, "POST", "/products/"+pid+"/restore", ""),
	} {
		if r.code/100 != 2 {
			t.Fatalf("a write of a product: %d %s", r.code, r.body)
		}
	}
	if n := len(p.fresh()); n != 0 {
		t.Fatalf("four writes of a product left %d messages, want 0", n)
	}
	mustCreate(t, h, "orders", `{"number":"A"}`)
	if got := p.fresh(); len(got) != 1 || got[0].Resource != "order" {
		t.Fatalf("a write of an order left %+v, want one message of order", got)
	}
	if r := call(h, "POST", "/batch", `{"operations":[{"resource":"orders","op":"create","body":{"number":"B"}},{"resource":"products","op":"create","body":`+
		`{"name":"y","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"B"}}]}`); r.code != 200 {
		t.Fatalf("batch: %d %s", r.code, r.body)
	}
	if got := p.fresh(); len(got) != 1 || got[0].Resource != "order" {
		t.Errorf("a batch of an order and a product left %+v, want one message of order", got)
	}
}

// emissionRetried: a transaction that the Store runs twice (the first run rolled back, as on a serialization failure) leaves
// the message of the second only.
func emissionRetried(t *testing.T, s model.Store) {
	p := &probe{t: t, s: s, seen: map[string]bool{}}
	h := apiOver(t, Rerun(s))
	mustCreate(t, h, "orders", `{"number":"A"}`)
	if n := len(p.fresh()); n != 1 {
		t.Errorf("a write run twice left %d messages, want 1", n)
	}
}

// clock is a time the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// runnerOf is a runner of hd on the clock c; each of its claims has a fresh claim id.
func runnerOf(s model.Store, c *clock, h outbox.Handler) *outbox.Runner {
	r := outbox.New(s, hd, h)
	r.Now = c.Now
	return r
}

func step(t *testing.T, r *outbox.Runner) bool {
	t.Helper()
	worked, err := r.Step(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return worked
}

// jittered says d is the back-off wait, 10 % more or less (practice D2), within the microsecond PostgreSQL keeps.
func jittered(d, wait time.Duration) bool {
	return d >= wait*9/10-time.Microsecond && d <= wait*11/10
}

// runnerRetryBounded: a handler that always fails is called Max times, at the back-off times attempts^4 seconds (10 % more or less), and then
// the message is dead and never claimed again.
func runnerRetryBounded(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	c, calls := &clock{t: t0}, 0
	r := runnerOf(s, c, func(context.Context, model.Message) error { calls++; return errors.New("provider down") })
	r.Max = 3
	for attempt, wait := range []time.Duration{time.Second, 16 * time.Second} {
		if !step(t, r) {
			t.Fatalf("attempt %d: nothing claimed", attempt+1)
		}
		got := peek(t, s, m.ID)
		if got.Status != model.MsgPending || got.Attempts != attempt+1 || !jittered(got.Due.Sub(c.Now()), wait) || got.LastError != "provider down" {
			t.Fatalf("after attempt %d: %+v, want pending due in %s, 10 %% more or less", attempt+1, got, wait)
		}
		if c.Add(got.Due.Sub(c.Now()) - time.Nanosecond); step(t, r) {
			t.Fatalf("attempt %d: the message was claimed before it was due", attempt+2)
		}
		c.Add(time.Nanosecond)
	}
	if !step(t, r) {
		t.Fatal("attempt 3: nothing claimed")
	}
	if got := peek(t, s, m.ID); got.Status != model.MsgDead || got.Attempts != 3 || calls != 3 {
		t.Fatalf("after 3 attempts: %+v, %d calls, want dead", got, calls)
	}
	c.Add(1000 * time.Hour)
	if step(t, r) || calls != 3 {
		t.Error("a dead message was claimed again")
	}
}

// runnerLease: while a claim is held no other runner gets the message; once its lease ends another does, and the first one
// learns it no longer holds it (it is delivered twice: at least once).
func runnerLease(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	c := &clock{t: t0}
	var seen []string
	b := runnerOf(s, c, func(_ context.Context, m model.Message) error { seen = append(seen, "b"+m.ID); return nil })
	a := runnerOf(s, c, func(ctx context.Context, m model.Message) error {
		seen = append(seen, "a"+m.ID)
		if dl, ok := ctx.Deadline(); !ok || dl.After(time.Now().Add(outbox.Lease)) || model.ActorFrom(ctx).ID != "" {
			t.Errorf("the handler's context: deadline %v %v, actor %q", dl, ok, model.ActorFrom(ctx).ID)
		}
		if step(t, b) {
			t.Error("a runner took a message another one holds")
		}
		c.Add(outbox.Lease)
		if !step(t, b) {
			t.Error("the lease ended and nobody took the message")
		}
		return nil
	})

	if !step(t, a) {
		t.Fatal("nothing claimed")
	}
	if got := peek(t, s, m.ID); got.Status != model.MsgDelivered || got.Attempts != 2 || strings.Join(seen, " ") != "a"+m.ID+" b"+m.ID {
		t.Errorf("message %+v, delivered to %v", got, seen)
	}
}

// runnerTerminates: with a handler that fails twice for each message and one that never succeeds, the runners stop with every
// message delivered or dead, after a bounded number of steps.
func runnerTerminates(t *testing.T, s model.Store) {
	const n, max = 20, 4
	var ms []model.Message
	for range n {
		ms = append(ms, message("create", t0))
	}
	enqueue(t, s, ms...)
	c, tries := &clock{t: t0}, map[string]int{}
	r := runnerOf(s, c, func(_ context.Context, m model.Message) error {
		if tries[m.ID]++; m.ID == ms[0].ID || tries[m.ID] <= 2 {
			return errors.New("no")
		}
		return nil
	})

	r.Max = max
	steps := 0
	for ; steps < n*max+1; steps++ {
		if !step(t, r) {
			if c.Add(time.Hour); !step(t, r) { // nothing is due even an hour later
				break
			}
		}
	}
	if steps > n*max {
		t.Fatalf("still delivering after %d steps", steps)
	}
	for i, m := range ms {
		got := peek(t, s, m.ID)
		if want := map[bool]string{true: model.MsgDead, false: model.MsgDelivered}[i == 0]; got.Status != want {
			t.Errorf("message %d is %s, want %s", i, got.Status, want)
		}
	}
	if tries[ms[0].ID] != max || tries[ms[1].ID] != 3 {
		t.Errorf("tries %d and %d, want %d and 3", tries[ms[0].ID], tries[ms[1].ID], max)
	}
}

// runnerRace: eight runners take 200 messages, and a handler that counts the ids it gets sees every id once (each message
// is held by one runner), as a handler that deduplicates by id would under repeated delivery. A claim that PostgreSQL could not
// serialize in 10 tries answers model.ErrContention with worked false and the message still pending: Runner.Run logs it and asks again, and so does
// this test (8 runners at one index head clash often enough to use all 10 tries in one run of five). Any other error fails it.
func runnerRace(t *testing.T, s model.Store) {
	const total = 200
	var ms []model.Message
	for range total {
		ms = append(ms, message("create", t0))
	}
	enqueue(t, s, ms...)
	var (
		mu    sync.Mutex
		calls int
		once  = map[string]int{} // the effect of a handler that deduplicates by Event.ID
		wg    sync.WaitGroup
	)
	c := &clock{t: t0}
	ctx := postgres.WithBudget(t.Context(), pgtest.Patience) // the deadlocks of 8 runners cost a second each on a loaded machine: a Done must not run out of its budget
	for range 8 {
		r := runnerOf(s, c, func(_ context.Context, m model.Message) error {
			mu.Lock()
			defer mu.Unlock()
			calls++
			once[m.ID]++
			return nil
		})

		wg.Go(func() {
			for {
				worked, err := r.Step(ctx)
				if errors.Is(err, model.ErrContention) && !worked { // a Done that ran out of tries has delivered and left the message claimed: a failure
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				if !worked {
					return
				}
			}
		})
	}
	wg.Wait()
	if calls != total || len(once) != total {
		t.Errorf("%d deliveries of %d distinct messages, want %d of %d", calls, len(once), total, total)
	}
	for _, m := range ms {
		if once[m.ID] != 1 || peek(t, s, m.ID).Status != model.MsgDelivered {
			t.Errorf("message %s delivered %d times, status %s", m.ID, once[m.ID], peek(t, s, m.ID).Status)
		}
	}
}

// runnerPanics: a handler that panics is a failure of the delivery, stored with the type of the panic and never its value
// (the value may hold the app's data, and last_error is read and logged), and the runner goes on.
func runnerPanics(t *testing.T, s model.Store) {
	m := message("create", t0)
	enqueue(t, s, m)
	r := runnerOf(s, &clock{t: t0}, func(context.Context, model.Message) error { panic("boom") })
	if !step(t, r) {
		t.Fatal("nothing claimed")
	}
	if got := peek(t, s, m.ID); got.Status != model.MsgPending || strings.Contains(got.LastError, "boom") || !strings.Contains(got.LastError, "string") {
		t.Errorf("message %+v", got)
	}
}
