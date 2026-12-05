// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// writeBack patches the record of e through api as actor, with the event's id as the Idempotency-Key, and returns the status.
func writeBack(ctx context.Context, api http.Handler, actor string, e Event, body string) int {
	req := httptest.NewRequestWithContext(WithActor(ctx, actor), "PATCH", "/orders/"+e.RecordID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Idempotency-Key", e.ID)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code
}

// A handler given the name of one resource gets the events of it and of no other.
func TestAHandlerForOneResourceGetsItsEventsOnly(t *testing.T) {
	s := &sink{}
	_, ts := memoryApp(t, []Interface{Order{}, Note{}}, WithHandler(th("h1", s.handle, "order")), quick)
	if c, b := send(t, "POST", ts.URL+"/notes", `{"body":"x"}`, ""); c != 201 {
		t.Fatalf("note: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("order: %d %s", c, b)
	}
	time.Sleep(100 * time.Millisecond) // a wrongly written message of the note would be delivered by now
	if es := s.ops(t, "create"); es[0].Resource != "order" || len(es) != 1 {
		t.Errorf("events %+v, want one of the order", es)
	}
}

// A name that is no resource is refused by New and by Run (exit 2), whatever else is named.
func TestAHandlerNamingNoResourceIsRefused(t *testing.T) {
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for _, names := range [][]string{{"nope"}, {"order", "nope"}, {"orders"}} { // the plural is no name either
		opt := WithHandler(th("h2", nop, names...))
		a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), opt)...)
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "WithHandler") {
			if a != nil {
				a.Close()
			}
			t.Errorf("%v: New: %v", names, err)
		}
		var o, e syncBuffer
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second) // a Run that accepts the setup serves until then
		code := run(ctx, nil, envOf("Z0_STORE", "memory"), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
		stop()
		if code != 2 || !strings.Contains(e.String(), "WithHandler") {
			t.Errorf("%v: Run exits %d: %q", names, code, e.String())
		}
	}
	if code, _, e := do(t, envOf(), []Interface{Order{}}, "ddl"); code != 0 {
		t.Errorf("ddl: %d %s", code, e)
	}
}

// The handler writes back through api as an actor it picks, with the event's id as the key: a redelivery makes no second write, the
// record ends at version 2, the event of the write-back names that actor, and the middleware of the app, which is for requests from
// outside, does not run for it.
func TestAHandlerWritesBackOnceThroughTheAPI(t *testing.T) {
	var (
		mu     sync.Mutex
		events []Event
		hits   atomic.Int64
	)
	h := func(ctx context.Context, api http.Handler, e Event) error {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
		if e.Actor == "bot" || e.Op != OpCreate { // skip its own writes: it would answer them for ever
			return nil
		}
		for range 2 { // a redelivery
			if c := writeBack(ctx, api, "bot", e, `{"number":"done"}`); c != 200 {
				t.Errorf("write back: %d", c)
			}
		}
		return nil
	}
	count := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); next.ServeHTTP(w, r) })
	}
	_, ts := memoryApp(t, []Interface{Order{}}, WithHandler(th("h3", h)), WithMiddleware(count), quick)
	c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, "")
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(b), &rec)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		mu.Lock()
		n := len(events)
		mu.Unlock()
		if n >= 2 {
			break
		}
	}
	time.Sleep(100 * time.Millisecond) // a second write-back would have made a third event
	mu.Lock()
	var got []string
	for _, e := range events {
		got = append(got, string(e.Op)+" "+e.Actor)
	}
	mu.Unlock()
	if strings.Join(got, ",") != "create ,patch bot" {
		t.Fatalf("events %v", got)
	}
	c, b = send(t, "GET", ts.URL+"/orders/"+rec.ID, "", "")
	if !strings.Contains(b, `"version":2`) || !strings.Contains(b, `"number":"done"`) {
		t.Errorf("not written exactly once: %d %s", c, b)
	}
	if n := hits.Load(); n != 2 { // the create and the get of this test
		t.Errorf("the middleware ran %d times, want 2 (the write-back is not a request from outside)", n)
	}
}

// Ward refuses the actor "bot" every write but lets it read: the policy is what decides, the handler has no standing of its
// own. (A rule that refused the reads too would make the write-back a 404: the record is not one bot can get.)
type Ward struct{ Schema }

func (Ward) Fields() []Field { return []Field{String("title").MaxLen(20)} }
func (Ward) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "bot" && req.Op != OpGet && req.Op != OpList {
			return Deny(), nil
		}
		return Allow(), nil
	}
}

func TestAPolicyThatRefusesTheHandlersActorRefusesItsWriteBack(t *testing.T) {
	codes := make(chan [2]int, 4)
	h := func(ctx context.Context, api http.Handler, e Event) error {
		if e.Op != OpCreate {
			return nil
		}
		req := func(actor string) int {
			r := httptest.NewRequestWithContext(WithActor(ctx, actor), "PATCH", "/wards/"+e.RecordID, strings.NewReader(`{"title":"b"}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("If-Match", `"1"`)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			return w.Code
		}
		codes <- [2]int{req("bot"), req("clerk")}
		return nil
	}
	_, ts := memoryApp(t, []Interface{Ward{}}, WithHandler(th("h4", h)), quick)
	if c, b := send(t, "POST", ts.URL+"/wards", `{"title":"a"}`, ""); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	select {
	case got := <-codes:
		if got[0] != 403 || got[1] != 200 {
			t.Errorf("write-back as bot: %d, as clerk: %d, want 403 and 200", got[0], got[1])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no event")
	}
}
