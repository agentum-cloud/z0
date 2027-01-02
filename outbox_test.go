// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- cloudevent ----

// cloudEvent is e as json.Marshal writes it, decoded.
func cloudEvent(t *testing.T, e Event) map[string]any {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestAnEventIsACloudEvent: every member of the JSON format of CloudEvents 1.0, the empty ones of data left out and Attempt never in.
func TestAnEventIsACloudEvent(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 4, 9, 30, 0, 5000, time.FixedZone("", 7*3600))
	full := Event{ID: "i", Resource: "refund_request", RecordID: "r", Op: OpPatch, Version: 2, Actor: "ann", At: at,
		Action: "approve", RequestID: "q", InternalBy: "h", Kind: "agent", Via: "bot", Tags: []string{"b", "a", "b"}, Attempt: 3}
	want := map[string]any{"specversion": "1.0", "id": "i", "source": "/refund_request", "type": "refund_request.approve",
		"subject": "r", "time": "2026-12-04T02:30:00.000005Z", "data": map[string]any{"version": 2.0, "actor": "ann",
			"action": "approve", "request_id": "q", "internal_by": "h", "kind": "agent", "via": "bot", "tags": []any{"b", "a", "b"}}}
	if got := cloudEvent(t, full); !reflect.DeepEqual(got, want) {
		t.Errorf("a move: %v", got)
	}
	bare := Event{ID: "i", Resource: "refund_request", RecordID: "r", Op: OpCreate, Version: 1, At: at.UTC()}
	want = map[string]any{"specversion": "1.0", "id": "i", "source": "/refund_request", "type": "refund_request.create",
		"subject": "r", "time": "2026-12-04T02:30:00.000005Z", "data": map[string]any{"version": 1.0}}
	if got := cloudEvent(t, bare); !reflect.DeepEqual(got, want) || bare.Type() != "refund_request.create" {
		t.Errorf("a create: %v %q", got, bare.Type())
	}
	// The default decoder would match "id" to ID and fill nothing else, with no error.
	var back Event
	if err := json.Unmarshal([]byte(`{"specversion":"1.0","id":"i"}`), &back); err == nil || back.ID != "" {
		t.Errorf("read back: %q %v", back.ID, err)
	}
}

// TestADeliveredCreateAndMoveAreCloudEvents: the events a handler gets for a create and a move, on PostgreSQL.
func TestADeliveredCreateAndMoveAreCloudEvents(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Purchase{}}, withHandler(th("h1", s.handle)), quick)
		c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
		var o struct{ ID string }
		if err := json.Unmarshal([]byte(b), &o); err != nil || c != 201 {
			t.Fatalf("create: %d %s %v", c, b, err)
		}
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases/"+o.ID+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("pay: %d %s", c, b)
		}
		got := map[string]map[string]any{}
		for _, e := range waitEvents(t, s, 2) {
			m := cloudEvent(t, e)
			typ, _ := m["type"].(string)
			if typ != e.Type() || m["specversion"] != "1.0" || m["id"] != e.ID || m["source"] != "/purchase" || m["subject"] != o.ID || m["time"] == nil {
				t.Errorf("the event: %v", m)
			}
			got[typ], _ = m["data"].(map[string]any)
		}
		create, pay := got["purchase.create"], got["purchase.pay"]
		if create["version"] != 1.0 || create["action"] != nil || create["request_id"] == nil || pay["version"] != 2.0 || pay["action"] != "pay" {
			t.Errorf("the data: %v", got)
		}
	})
}

// TestAnEventCarriesTheKindAndViaOfItsWriter: the kind and the Via of the actor of a write are in its event and its CloudEvent data, as they are
// kept in the outbox row and read back.
func TestAnEventCarriesTheKindAndViaOfItsWriter(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		a, _ := mk(t, []Interface{Purchase{}}, withHandler(th("h1", s.handle)), quick)
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindAgent, Via: "bot"})))
		}))
		after(t, ts.Close)
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		e := waitEvents(t, s, 1)[0]
		data, _ := cloudEvent(t, e)["data"].(map[string]any)
		if e.Kind != KindAgent || e.Via != "bot" || data["kind"] != "agent" || data["via"] != "bot" {
			t.Errorf("the event: %+v, its data %v", e, data)
		}
	})
}

// ---- handler ----

// writeBack patches the record of e through api, with the event's id as the Idempotency-Key, and returns the status.
func writeBack(ctx context.Context, api http.Handler, e Event, body string) int {
	req := httptest.NewRequestWithContext(ctx, "PATCH", "/orders/"+e.RecordID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Idempotency-Key", e.ID)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code
}

// A handler given the name of one resource gets the events of it and of no other.
func TestAHandlerForOneResourceGetsItsEventsOnly(t *testing.T) {
	t.Parallel()
	s := &sink{}
	_, ts := postgresApp(t, []Interface{Order{}, Note{}}, withHandler(th("h1", s.handle, "order")), quick)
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
	t.Parallel()
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for _, names := range [][]string{{"nope"}, {"order", "nope"}, {"orders"}} { // the plural is no name either
		opt := withHandler(th("h2", nop, names...))
		a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "Plugin.Handler") {
			if a != nil {
				a.Close()
			}
			t.Errorf("%v: New: %v", names, err)
		}
		var o, e syncBuffer
		ctx, stop := context.WithTimeout(context.Background(), pgtest.Patience) // a Run that accepts the setup serves until then
		code := run(ctx, nil, pgEnv(t, []Interface{Order{}}), nil, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
		stop()
		if code != 2 || !strings.Contains(e.String(), "Plugin.Handler") {
			t.Errorf("%v: Run exits %d: %q", names, code, e.String())
		}
	}
	if code, _, e := do(t, envOf(), []Interface{Order{}}, "ddl"); code != 0 {
		t.Errorf("ddl: %d %s", code, e)
	}
}

// The handler writes back through api, with the event's id as the key: a redelivery makes no second write, the record ends at version 2,
// the event of the write-back names no actor (the handler's own write), and the middleware of the app, which is for requests from
// outside, does not run for it.
func TestAHandlerWritesBackOnceThroughTheAPIAsItsOwnWrite(t *testing.T) {
	t.Parallel()
	var (
		mu     sync.Mutex
		events []Event
		hits   atomic.Int64
	)
	h := func(ctx context.Context, api http.Handler, e Event) error {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
		if e.Op != OpCreate { // skip its own writes: it would answer them for ever
			return nil
		}
		for range 2 { // a redelivery
			if c := writeBack(ctx, api, e, `{"number":"done"}`); c != 200 {
				t.Errorf("write back: %d", c)
			}
		}
		return nil
	}
	count := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); next.ServeHTTP(w, r) })
	}
	_, ts := postgresApp(t, []Interface{Order{}}, withHandler(th("h3", h)), WithMiddleware(count), quick)
	c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, "")
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(b), &rec)
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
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
	if strings.Join(got, ",") != "create ,patch " {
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

// The authority the handler gives its api (WithAuthority) is the actor the rows judge; WithActor on the context is not read.
func TestAPolicyThatRefusesTheAuthorityOfTheAPIRefusesItsWriteBack(t *testing.T) {
	t.Parallel()
	codes := make(chan [2]int, 4)
	h := func(ctx context.Context, api http.Handler, e Event) error {
		if e.Op != OpCreate {
			return nil
		}
		req := func(actor string) int {
			r := httptest.NewRequestWithContext(WithAuthority(ctx, As(Principal{Actor: actor})), "PATCH", "/wards/"+e.RecordID, strings.NewReader(`{"title":"b"}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("If-Match", `"1"`)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			return w.Code
		}
		codes <- [2]int{req("bot"), req("clerk")}
		return nil
	}
	_, ts := postgresApp(t, []Interface{Ward{}}, withHandler(th("h4", h)), quick)
	if c, b := send(t, "POST", ts.URL+"/wards", `{"title":"a"}`, ""); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	select {
	case got := <-codes:
		if got[0] != 403 || got[1] != 200 {
			t.Errorf("write-back as bot: %d, as clerk: %d, want 403 and 200", got[0], got[1])
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("no event")
	}
}

// ---- internal ----

// Four resources for Request.Handler. Cashbook and Conduit are closed to everyone but the engine's own bookkeeping (their rule allows a
// request only when a handler makes them), Lockbox has no rule so it is closed by default, and Wicket allows everything and only records.

type internalAsk struct {
	Resource      string
	Op            Op
	Internal      bool
	OuterInternal bool
	Actor         string
	Kind          Kind
	Handler       string
	Anonymous     bool
}

var internalAsked struct {
	sync.Mutex
	asks []internalAsk
	err  error // what the question of a hook was answered
	hook *bool // Request.Handler as a hook saw it
}

func noteAsk(resource string, req Request) {
	internalAsked.Lock()
	defer internalAsked.Unlock()
	internalAsked.asks = append(internalAsked.asks, internalAsk{resource, req.Op, req.Handler != "", req.Outer != nil && req.Outer.Handler != "", req.Actor, req.Kind, req.Handler, req.Anonymous})
}

func takeInternalAsks() []internalAsk {
	internalAsked.Lock()
	defer internalAsked.Unlock()
	defer func() { internalAsked.asks = nil }()
	return append([]internalAsk(nil), internalAsked.asks...)
}

// checkAsks fails for a request whose Handler and Internal disagree: Handler is the name of the handler exactly when Internal is set.
func checkAsks(t *testing.T, asks []internalAsk) {
	t.Helper()
	for _, a := range asks {
		if a.Handler != "" != (a.Handler != "") {
			t.Errorf("Internal and Handler disagree: %+v", a)
		}
	}
}

// internalRows allow a request only when a handler makes them; the spies of internalSpies note each ask.
const internalRows = `[{"key":"internal","when":{"field":"$request.handler","eq":{"ref":"$request.handler"}},"then":{"effect":"allow"}}]`

type Cashbook struct{ Schema }

func (Cashbook) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

type Lockbox struct{ Schema }

func (Lockbox) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// wicketSawPrincipal is set when Wicket's table was asked about an Internal request with a token of a request in its context.
var wicketSawPrincipal atomic.Bool

// Wicket's rows allow everything and its spy (wicketSpy) only records.
type Wicket struct{ Schema }

func (Wicket) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// A Conduit is written only by the engine (internalRows); its hook writes a Cashbook row ("nest") or asks Allowed about one ("ask").
type Conduit struct{ Schema }

func (Conduit) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Conduit) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		internalAsked.Lock()
		seen := req.Handler != ""
		internalAsked.hook = &seen
		internalAsked.Unlock()
		switch rec["title"] {
		case "nest":
			_, err := WriterFrom(ctx).Create("cashbook", map[string]any{"title": "inner"})
			return err
		case "ask":
			err := Allowed(ctx, Request{Resource: "cashbook", Op: OpCreate, New: map[string]any{"title": "q"}}, Principal{Actor: "ann", Kind: KindPerson})
			internalAsked.Lock()
			internalAsked.err = err
			internalAsked.Unlock()
		}
		return nil
	}
}

func apiDo(ctx context.Context, api http.Handler, method, path, body string) int {
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code
}

// internalApp is an App whose one handler, on the first write of an Wicket, runs f with the api it is given; it returns once f has.
func internalApp(t *testing.T, f func(ctx context.Context, api http.Handler)) *App {
	t.Helper()
	done := make(chan struct{})
	var once sync.Once
	h := Handler{Name: "h", Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
		once.Do(func() { f(ctx, api); close(done) })
		return nil
	}}
	a, ts := postgresApp(t, []Interface{Cashbook{}, Conduit{}, Lockbox{}, Wicket{}}, withHandler(h))
	takeInternalAsks()
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"wake"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the handler did not run")
	}
	return a
}

// A request through the api of a handler is Internal, whatever principal it runs as, a read included; the rule of a resource that opts in
// lets it through, one that does not still refuses it, and the principal of the call is what it was.
//
//testhygiene:serial writes internalAsked, package state other tests share
func TestARequestThroughAHandlersAPIIsInternal(t *testing.T) {
	var codes []int
	var marked bool
	internalApp(t, func(ctx context.Context, api http.Handler) {
		marked = model.InternalFrom(ctx) != "" // the context of a delivery carries no mark: only the api does
		codes = []int{
			apiDo(ctx, api, "POST", "/cashbooks", `{"title":"a"}`),
			apiDo(ctx, api, "GET", "/cashbooks", ""),
			apiDo(ctx, api, "POST", "/lockboxes", `{"title":"c"}`),
			apiDo(ctx, api, "POST", "/batch", `{"operations":[{"resource":"cashbooks","op":"create","body":{"title":"d"}}]}`),
		}
	})
	if marked {
		t.Error("the context a handler is given for a delivery carries the Internal mark")
	}
	if want := []int{201, 200, 403, 200}; !equalInts(codes, want) {
		t.Fatalf("codes %v, want %v", codes, want)
	}
	var system, reads int
	asks := takeInternalAsks()
	checkAsks(t, asks)
	for _, a := range asks {
		switch {
		case a.Resource == "wicket":
			continue // the write that woke the handler came from the network
		case a.Resource != "cashbook":
			t.Errorf("an ask of %+v", a)
		case a.Handler != "h":
			t.Errorf("a request through the api of the handler h is not Internal with Handler h: %+v", a)
		case a.Op == OpGet || a.Op == OpList:
			reads++
		case a.Actor == "" && a.Kind == KindUnknown:
			system++ // the handler's own write-back: AsHandler, no actor and the kind unknown
		}
	}
	if system < 2 || reads < 1 {
		t.Errorf("asks: system %d, reads %d", system, reads)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Nothing a client or a caller supplies sets Internal: not the HTTP pipeline with every header and field one can think of, not batch, not MCP,
// not a context with WithPrincipal handed to the public ServeHTTP.
//
//testhygiene:serial writes internalAsked, package state other tests share
func TestNothingButAHandlersAPISetsInternal(t *testing.T) {
	a, ts := postgresApp(t, []Interface{Cashbook{}, Conduit{}, Lockbox{}, Wicket{}})
	takeInternalAsks()
	for name, h := range map[string]map[string]string{
		"plain":     nil,
		"header":    {"Internal": "true", "X-Internal": "1", "X-Z0-Internal": "true", "X-Forwarded-For": "127.0.0.1"},
		"principal": {"Authorization": "Bearer internal", "X-Actor": "system"},
	} {
		var hs []string
		for k, v := range h {
			hs = append(hs, k, v)
		}
		for _, path := range []string{"/cashbooks", "/cashbooks?internal=true", "/conduits"} {
			if c, b := send(t, "POST", ts.URL+path, `{"title":"x","internal":true}`, "", hs...); c >= 200 && c < 300 {
				t.Errorf("%s %s: %d %s, want a refusal", name, path, c, b)
			}
		}
	}
	if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"cashbooks","op":"create","body":{"title":"b"}},{"resource":"wickets","op":"create","body":{"title":"b"}}]}`, ""); c == 200 && strings.Contains(b, `"cashbook`) && !strings.Contains(b, "forbidden") {
		t.Errorf("batch: %d %s", c, b)
	}
	// WithAuthority on the context of the public ServeHTTP changes nothing: it is read by a handler's api only
	req := httptest.NewRequestWithContext(WithAuthority(t.Context(), As(Principal{Actor: "pat", Kind: KindPerson})), "POST", "/cashbooks", strings.NewReader(`{"title":"p"}`))
	req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
	if w := httptest.NewRecorder(); func() int { a.ServeHTTP(w, req); return w.Code }() == 201 {
		t.Errorf("WithAuthority on the public ServeHTTP wrote a Cashbook")
	}
	// MCP: a write of an Wicket through run is asked of the rule with Internal false
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/wickets")
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "m"}}); isErr || !strings.Contains(text, `"status":201`) {
		t.Fatalf("mcp create: %v %s", isErr, text)
	}
	asks := takeInternalAsks()
	if len(asks) < 8 {
		t.Fatalf("only %d asks: the test saw too little to prove anything", len(asks))
	}
	var open bool
	for _, a := range asks {
		if a.Handler != "" {
			t.Errorf("a request of the network, batch, MCP or WithPrincipal is Internal: %+v", a)
		}
		open = open || a.Resource == "wicket" && a.Op == OpCreate
	}
	if !open {
		t.Error("the MCP create of an Wicket was not asked")
	}
}

// hook_writes_inherit: a write a hook asks for through its Writer under a call through the api carries the handler's mark, as under
// its Do, and a question of Allowed asked inside an Internal write is the question of its principal alone.
//
//testhygiene:serial writes internalAsked, package state other tests share
func TestAHooksWriteUnderTheAPIIsMarkedAndAQuestionIsNot(t *testing.T) {
	var codes []int
	internalApp(t, func(ctx context.Context, api http.Handler) {
		codes = []int{
			apiDo(ctx, api, "POST", "/conduits", `{"title":"nest"}`),
			apiDo(ctx, api, "POST", "/conduits", `{"title":"ask"}`),
		}
	})
	if codes[0] != 201 || codes[1] != 201 {
		t.Errorf("codes %v: the nested write of a Cashbook carries the mark and is written, the relay with a question is written", codes)
	}
	var nested, conduits bool
	for _, a := range takeInternalAsks() {
		switch {
		case a.Resource == "cashbook" && a.Op == OpCreate && a.Handler == "h" && a.OuterInternal:
			nested = true
		case a.Resource == "cashbook" && a.Handler == "" && a.OuterInternal:
			t.Errorf("a write of a hook under the api lost the mark: %+v", a)
		case a.Resource == "conduit" && a.Op == OpCreate && a.Handler != "":
			conduits = true
		}
	}
	if !nested || !conduits {
		t.Errorf("nested ask seen %v, relay writes seen %v", nested, conduits)
	}
	internalAsked.Lock()
	defer internalAsked.Unlock()
	if !errors.Is(internalAsked.err, ErrForbidden) {
		t.Errorf("Allowed inside an Internal write for another principal answered %v, want ErrForbidden", internalAsked.err)
	}
	if internalAsked.hook == nil || !*internalAsked.hook {
		t.Error("the hook of a handler write does not see Request.Handler")
	}
}

// ---- internal_handlers ----

// A Bond is written only by the handler named "owner": its rows (bondRows) name the handler as well as the mark. A Keeper keeps the
// context of its hook.
type Bond struct{ Schema }

func (Bond) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// bondRows allow a request only when it is Internal and through the handler "owner".
const bondRows = `[{"key":"owner-handler","when":{"all":[{"field":"$request.handler","eq":"owner"}]},"then":{"effect":"allow"}}]`

type Keeper struct{ Schema }

func (Keeper) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

var keptCtx struct {
	sync.Mutex
	ctx context.Context
}

func (Keeper) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		keptCtx.Lock()
		keptCtx.ctx = context.WithoutCancel(ctx) // a context kept past the request, as a careless module might
		keptCtx.Unlock()
		return nil
	}
}

func apiDoKey(ctx context.Context, api http.Handler, path, body, key string) int {
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code
}

// handlersApp is an App with the handlers given, each running f(name, ctx, api) once on the first write of a Wicket (made by the client with
// the headers hdr); it returns after all ran.
func handlersApp(t *testing.T, names []string, f func(name string, ctx context.Context, api http.Handler), hdr ...string) (*App, *httptest.Server) {
	t.Helper()
	var wg sync.WaitGroup
	wg.Add(len(names))
	var opts []Option
	for _, n := range names {
		var once sync.Once
		opts = append(opts, withHandler(Handler{Name: n, Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
			once.Do(func() { f(n, ctx, api); wg.Done() })
			return nil
		}}))
	}
	if !slices.Contains(names, "owner") { // the rows of Bond name the handler "owner": a name no handler has is refused
		opts = append(opts, withHandler(Handler{Name: "owner"}))
	}
	a, ts := postgresApp(t, []Interface{Cashbook{}, Bond{}, Keeper{}, Lockbox{}, Wicket{}}, opts...)
	takeInternalAsks()
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"wake"}`, "", hdr...); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the handlers did not run")
	}
	return a, ts
}

// A rule may name the handler: of two handlers, the one it names writes, the other, though Internal too, is refused.
//
//testhygiene:serial writes internalAsked, package state other tests share; writes keptCtx, package state other tests share
func TestARuleNamesTheHandlerThatMayWrite(t *testing.T) {
	var mu sync.Mutex
	codes := map[string]int{}
	handlersApp(t, []string{"owner", "other"}, func(name string, ctx context.Context, api http.Handler) {
		c := apiDo(ctx, api, "POST", "/bonds", `{"title":"b"}`)
		mu.Lock()
		codes[name] = c
		mu.Unlock()
	})
	if codes["owner"] != 201 || codes["other"] != 403 {
		t.Errorf("codes %v, want owner 201 and other 403", codes)
	}
	asks := takeInternalAsks()
	checkAsks(t, asks)
	var other bool
	for _, a := range asks {
		other = other || a.Resource == "bond" && a.Handler == "other"
	}
	if !other {
		t.Error("the rule never saw the request of the other handler with its name")
	}
}

// WithAuthority(As(p)) sends a request through the api of a handler as p alone: no Internal, no Handler, p's own kind with no narrowing;
// with no authority the request is the handler's own, marked.
//
//testhygiene:serial writes internalAsked, package state other tests share
func TestAsThroughTheAPISendsARequestAsThePrincipalAlone(t *testing.T) {
	var codes []int
	internalApp(t, func(ctx context.Context, api http.Handler) {
		plain := WithAuthority(ctx, As(Principal{Actor: "pat", Kind: KindPerson}))
		codes = []int{
			apiDo(plain, api, "POST", "/wickets", `{"title":"p"}`),
			apiDo(plain, api, "POST", "/cashbooks", `{"title":"p"}`),
			apiDo(ctx, api, "POST", "/cashbooks", `{"title":"i"}`),
		}
	})
	if !equalInts(codes, []int{201, 403, 201}) {
		t.Errorf("codes %v, want 201 403 201", codes)
	}
	var plain, marked int
	asks := takeInternalAsks()
	checkAsks(t, asks)
	for _, a := range asks {
		switch {
		case a.Resource == "wicket" && a.Op == OpCreate && a.Actor == "pat" && a.Kind == KindPerson && a.Handler == "":
			plain++
		case a.Resource == "cashbook" && a.Handler == "h":
			marked++
		case a.Resource == "cashbook" && a.Actor == "pat" && a.Handler == "":
			plain++
		}
	}
	if plain < 2 || marked < 1 {
		t.Errorf("plain %d, marked %d: %+v", plain, marked, asks)
	}
}

// An authenticated context handed to the api (a person's or an agent's, as the authentication of a client's request leaves it, or WithActor's)
// does not act: the request is the handler's own, no actor and the kind unknown.
//
//testhygiene:serial writes internalAsked, package state other tests share
func TestAnAuthenticatedContextThroughTheAPIIsTheHandlersOwn(t *testing.T) {
	internalApp(t, func(ctx context.Context, api http.Handler) {
		for _, p := range []Principal{{Actor: "ann", Kind: KindPerson}, {Actor: "bob", Kind: KindAgent, Via: "key-1"}} {
			apiDo(authConfig{}.into(ctx, p), api, "POST", "/wickets", `{"title":"a"}`)
		}
		apiDo(WithActor(ctx, "cy"), api, "POST", "/wickets", `{"title":"c"}`)
	})
	asks := takeInternalAsks()
	checkAsks(t, asks)
	seen := map[string]Kind{}
	for _, a := range asks {
		if a.Resource == "wicket" && a.Op == OpCreate && a.Handler != "" {
			seen[a.Actor] = a.Kind
			if a.Kind == KindPerson || a.Kind == KindAgent {
				t.Errorf("an Internal request of kind %s: %+v", a.Kind, a)
			}
		}
	}
	if k, ok := seen[""]; !ok || k != KindUnknown || len(seen) != 1 {
		t.Errorf("kinds by actor %v, want no actor, kind unknown, only", seen)
	}
}

// A context kept from an Internal request (the context of a hook) and handed to the public ServeHTTP is not the engine's: the mark is cleared.
//
//testhygiene:serial writes internalAsked, package state other tests share; writes keptCtx, package state other tests share
func TestAKeptInternalContextIsNotTheNetworks(t *testing.T) {
	a, _ := handlersApp(t, []string{"h"}, func(_ string, ctx context.Context, api http.Handler) {
		apiDo(ctx, api, "POST", "/keepers", `{"title":"k"}`)
	})
	keptCtx.Lock()
	ctx := keptCtx.ctx
	keptCtx.Unlock()
	if ctx == nil || model.InternalFrom(ctx) == "" {
		t.Fatal("the hook of an Internal write does not hold the mark: the test proves nothing")
	}
	takeInternalAsks()
	req := httptest.NewRequestWithContext(ctx, "POST", "/cashbooks", strings.NewReader(`{"title":"n"}`))
	req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if w.Code == 201 {
		t.Errorf("the public ServeHTTP wrote a Cashbook on a kept Internal context")
	}
	for _, k := range takeInternalAsks() {
		if k.Handler != "" {
			t.Errorf("a request of the public ServeHTTP is Internal: %+v", k)
		}
	}
}

// The engine's Idempotency-Keys are apart from every client's, the one with no actor included: a key a client planted does not block the
// engine's write, and a client that tries the engine's key is refused by the rule as for any other, with no sign that the key was used.
//
//testhygiene:serial writes internalAsked, package state other tests share; writes keptCtx, package state other tests share
func TestTheEnginesIdempotencyKeysAreApartFromClients(t *testing.T) {
	var planted, own int
	_, ts := handlersApp(t, []string{"h"}, func(_ string, ctx context.Context, api http.Handler) {
		planted = apiDoKey(ctx, api, "/cashbooks", `{"title":"e"}`, "k1") // the client planted k1 on its Wicket
		own = apiDoKey(ctx, api, "/cashbooks", `{"title":"e"}`, "k-engine")
	}, "Idempotency-Key", "k1")
	if planted != 201 || own != 201 {
		t.Errorf("the engine's writes answered %d (under a key a client planted) and %d, want 201", planted, own)
	}
	if c, b := send(t, "POST", ts.URL+"/cashbooks", `{"title":"other body"}`, "", "Idempotency-Key", "k-engine"); c != 403 {
		t.Errorf("a client with the engine's key answered %d %s, want 403 from the rule", c, b)
	}
}

// Two handlers that use the same key for a write of the same body each make their own write: the owner of a key carries the handler's name.
//
//testhygiene:serial writes internalAsked, package state other tests share; writes keptCtx, package state other tests share
func TestTwoHandlersWithOneKeyEachWriteOnce(t *testing.T) {
	var mu sync.Mutex
	ids := map[string]string{}
	handlersApp(t, []string{"h", "g"}, func(name string, ctx context.Context, api http.Handler) {
		req := httptest.NewRequestWithContext(ctx, "POST", "/cashbooks", strings.NewReader(`{"title":"same"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "one-key")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		id, _ := m["id"].(string)
		mu.Lock()
		ids[name] = id
		mu.Unlock()
	})
	if ids["h"] == "" || ids["g"] == "" || ids["h"] == ids["g"] {
		t.Errorf("ids %v: the two handlers share the owner of one key, so the second replayed the first", ids)
	}
}

// A client whose actor, from the app's own authenticator, is exactly the owner the engine's keys are kept under can neither read (replay), nor
// learn of (a 422 for another body), nor poison (a key that blocks the engine's write) the engine's keys.
func TestAClientActorCannotBeTheOwnerOfTheEnginesKeys(t *testing.T) {
	t.Parallel()
	const evil = "\x1fz0:internal:h:" // the engine of the handler h, with no actor
	verify := func(_ context.Context, tok string) (Principal, error) {
		switch tok {
		case "plain":
			return Principal{Actor: "ann", Kind: KindPerson, Audience: bothAud}, nil
		case "evil":
			return Principal{Actor: evil, Kind: KindPerson, Audience: bothAud}, nil
		case "evil2": // another actor that starts with the separator
			return Principal{Actor: "\x1fother", Kind: KindPerson, Audience: bothAud}, nil
		}
		return Principal{}, ErrInvalidToken
	}
	type answer struct {
		code int
		id   string
	}
	do := func(ctx context.Context, h http.Handler, tok, body, key string) answer {
		req := httptest.NewRequestWithContext(ctx, "POST", "/keepers", strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		id, _ := m["id"].(string)
		return answer{w.Code, id}
	}
	release := make(chan struct{})
	var once sync.Once
	var poisoned, kx, kz answer
	engineDone := make(chan struct{})
	engine := Handler{Name: "h", Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
		once.Do(func() {
			<-release
			poisoned = do(ctx, api, "", `{"title":"c"}`, "ky") // a key the client planted before
			kx = do(ctx, api, "", `{"title":"e"}`, "kx")
			kz = do(ctx, api, "", `{"title":"f"}`, "kz")
			close(engineDone)
		})
		return nil
	}}
	f := newAuth(t, verify, []Interface{Keeper{}, Wicket{}}, withHandler(engine))
	if a := do(context.Background(), f.app, "plain", `{"title":"b"}`, "k0"); a.code != 201 {
		t.Fatalf("the client's own write: %d", a.code)
	}
	wake := httptest.NewRequest("POST", "/wickets", strings.NewReader(`{"title":"wake"}`))
	wake.Host = "localhost"
	wake.Header.Set("Content-Type", "application/json")
	wake.Header.Set("Authorization", "Bearer plain")
	if w := httptest.NewRecorder(); func() int { f.app.ServeHTTP(w, wake); return w.Code }() != 201 {
		t.Fatal("the wake write failed")
	}
	if a := do(context.Background(), f.app, "evil", `{"title":"b"}`, "ky"); a.code != 201 { // poison: plants the key the engine will use
		t.Fatalf("the client that plants a key: %d", a.code)
	}
	close(release)
	select {
	case <-engineDone:
	case <-time.After(pgtest.Patience):
		t.Fatal("the engine did not run")
	}
	if poisoned.code != 201 || kx.code != 201 || kz.code != 201 {
		t.Errorf("the engine's writes answered %d %d %d, want 201: a client's key blocked them", poisoned.code, kx.code, kz.code)
	}
	mine := do(context.Background(), f.app, "evil", `{"title":"e"}`, "kx")
	if mine.code != 201 || mine.id == kx.id { // replay of the engine's answer
		t.Errorf("the client with the engine's owner and key got %d id %q (the engine's is %q): its answer was replayed", mine.code, mine.id, kx.id)
	}
	if a := do(context.Background(), f.app, "evil2", `{"title":"e"}`, "kx"); a.code != 201 || a.id == mine.id { // two such actors stay two owners
		t.Errorf("another actor that starts with the separator got %d id %q: it shares the owner of the first (%q)", a.code, a.id, mine.id)
	}
	if a := do(context.Background(), f.app, "evil", `{"title":"g"}`, "kz"); a.code != 201 { // 422 would say the key is used
		t.Errorf("the client with another body under the engine's key got %d, want 201: the key is known to it", a.code)
	}
}

// A client of a signed-in app, whatever its kind, never makes a request Internal: the forgery test of an app whose clients have actors.
//
//testhygiene:serial writes internalAsked, package state other tests share
func TestASignedInClientNeverMakesARequestInternal(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Cashbook{}, Bond{}, Wicket{}}, withHandler(Handler{Name: "owner"}))
	takeInternalAsks()
	for _, tok := range []string{"person", "agent", "service", "unknown", "system", "admin"} {
		for _, path := range []string{"/cashbooks", "/bonds", "/wickets"} {
			req := httptest.NewRequest("POST", path, strings.NewReader(`{"title":"x"}`))
			req.Host = "localhost"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tok)
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, req)
			if (path != "/wickets") == (w.Code == 201) {
				t.Errorf("%s %s: %d", tok, path, w.Code)
			}
		}
	}
	asks := takeInternalAsks()
	checkAsks(t, asks)
	if len(asks) < 10 {
		t.Fatalf("only %d asks: the test saw too little", len(asks))
	}
	for _, a := range asks {
		if a.Handler != "" {
			t.Errorf("a signed-in client makes an Internal request: %+v", a)
		}
	}
}

// The trail: the outbox row of an Internal write names the handler whose api made it, and that of any other write names none, so an audit
// can tell the engine's own rows from a service's.
func TestTheOutboxRowOfAnInternalWriteNamesTheHandler(t *testing.T) {
	t.Parallel()
	type row struct{ resource, by string }
	var mu sync.Mutex
	var rows []row
	var wg sync.WaitGroup
	wg.Add(2)
	audit := Handler{Name: "audit", Resources: []string{"cashbook", "wicket"}, Func: func(_ context.Context, _ http.Handler, e Event) error {
		mu.Lock()
		rows = append(rows, row{e.Resource, e.InternalBy})
		mu.Unlock()
		wg.Done()
		return nil
	}}
	var once sync.Once
	engine := Handler{Name: "engine", Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
		once.Do(func() {
			apiDo(ctx, api, "POST", "/cashbooks", `{"title":"c"}`)
		})
		return nil
	}}
	_, ts := postgresApp(t, []Interface{Cashbook{}, Wicket{}}, withHandler(audit), withHandler(engine))
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"w"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the audit handler did not see both writes")
	}
	mu.Lock()
	defer mu.Unlock()
	got := map[string]string{}
	for _, r := range rows {
		got[r.resource] = r.by
	}
	if got["cashbook"] != "engine" || got["wicket"] != "" || len(got) != 2 {
		t.Errorf("rows %v, want the cashbook written through the api of engine and the wicket by no handler", rows)
	}
}

// The context of a client's request, handed to the api, is not the client's: a visitor mark is cleared and the token of that request is not
// visible to the rules, and its scopes are not checked: the api acts as a service of that actor, with no token (one identity value).
//
//testhygiene:serial writes internalAsked, package state other tests share; writes wicketSawPrincipal, package state other tests share
func TestAnAuthenticatedContextThroughTheAPIKeepsNeitherTheVisitorMarkNorTheToken(t *testing.T) {
	wicketSawPrincipal.Store(false)
	var codes []int
	internalApp(t, func(ctx context.Context, api http.Handler) {
		visitor := model.WithActor(ctx, model.Actor{ID: "cy", Anonymous: true, Kind: KindPerson})
		signed := authConfig{}.into(ctx, Principal{Actor: "dee", Kind: KindPerson})
		scoped := authConfig{}.into(ctx, Principal{Actor: "dee", Kind: KindPerson, Scopes: []string{"nothing:read"}, CheckScopes: true})
		codes = []int{apiDo(visitor, api, "POST", "/wickets", `{"title":"v"}`), apiDo(signed, api, "POST", "/wickets", `{"title":"s"}`), apiDo(scoped, api, "POST", "/wickets", `{"title":"c"}`)}
	})
	if !equalInts(codes, []int{201, 201, 201}) {
		t.Errorf("codes %v, want 201 201 201", codes)
	}
	if wicketSawPrincipal.Load() {
		t.Error("a rule saw the token of a client's request on an engine write")
	}
	for _, a := range takeInternalAsks() {
		if a.Resource == "wicket" && a.Op == OpCreate && a.Anonymous {
			t.Errorf("an Internal request is a visitor's: %+v", a)
		}
	}
}

// ---- outbox ----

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
	for _, want := range []string{`CREATE TABLE "z0_outbox"`, "z0_outbox_due_idx", `CREATE TABLE "z0_outbox_instances"`, `CREATE TABLE "z0_owner"`, `CREATE TABLE "z0_known"`, `CREATE TABLE "z0_flow_triggers"`, "z0_flow_triggers_record_idx"} {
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
		"app":       {{Name: "application", Func: nop}},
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

// ---- outbox_attempts ----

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
	idle := th("idle", nopHandler) // two deliveries at once, none of them called: the one runner of a handler gets the handler's number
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
	if m := max("idle"); len(m) != 1 || m[0] != 5 {
		t.Errorf("Max of the runner of idle: %v, want [5]", m)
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

// ---- outbox_lease ----

type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *syncLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheLeaseWarningNamesTheHandler(t *testing.T) {
	var lg syncLog
	oldLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lg, nil)))
	defer slog.SetDefault(oldLog)
	s := testdb.NewStore(t)
	testdb.Runs(t, s, "slow_charge") // one heartbeat for the two apps of one store
	var calls atomic.Int32
	old := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) { r.Lease, r.Poll = 200*time.Millisecond, 20*time.Millisecond })
	defer tuneOf(t).tuneOutbox.Store(old)
	c := config{tune: tuneOf(t)}
	c.handlers = []Handler{{Name: "slow_charge", Func: func(ctx context.Context, _ http.Handler, _ Event) error {
		if calls.Add(1) == 1 {
			for end := time.Now().Add(pgtest.Patience); calls.Load() < 2 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			} // outlives the lease: until the other runner takes the message (the bound only ends a broken run)
			return ctx.Err()
		}
		return nil
	}}}
	stopA := startOutbox(s, nil, c, nil)
	defer stopA()
	if err := s.Do(context.Background(), func(tx model.Tx) error {
		return tx.EnqueueAll([]model.Message{model.Message{ID: model.NewID(), Handler: "slow_charge", Resource: "x", RecordID: model.NewID(), Op: "create", Version: 1, At: time.Now()}})
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	stopB := startOutbox(s, nil, c, nil)
	defer stopB()
	// The wait outlasts the handler's own bound, so a slow second runner under load still gives the warning before the wait ends.
	for end := time.Now().Add(pgtest.Patience); !strings.Contains(lg.String(), "lease ended") && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	var warn string // the line of the warning itself: the "delivery failed" line of the other runner names the handler too
	for _, l := range strings.Split(lg.String(), "\n") {
		if strings.Contains(l, "lease ended") {
			warn = l
		}
	}
	if !strings.Contains(warn, `err="handler slow_charge: context deadline exceeded"`) {
		t.Errorf("the lease warning does not name the handler and its error: %q", warn)
	}
}

// ---- outbox_match ----

// A Quote is sent and paid by moves; sending it writes a line through the Writer. Its pin is a Secret.
type Quote struct{ Schema }

func (Quote) Fields() []Field {
	return []Field{Enum("status").Values("draft", "sent", "paid").Default("draft"), String("pin").Secret().Optional()}
}
func (Quote) Writers() bool { return true }
func (Quote) Actions() []Action {
	return []Action{Act("send").Sets("status", "sent").From("draft"), Act("pay").Sets("status", "paid").From("sent")}
}
func (Quote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "send" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("quote_line", map[string]any{"memo": "sent", "quote_id": rec["id"]})
		return err
	}
}

type QuoteLine struct{ Schema }

func (QuoteLine) Fields() []Field { return []Field{String("memo").MaxLen(20)} }
func (QuoteLine) Edges() []Edge   { return []Edge{To("quote", Quote{})} }
func (QuoteLine) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		lineHooked = rec
		return nil
	}
}

// lineHooked is the record the last hook of a line was given. A test reads it after the answer of its write.
var lineHooked map[string]any

// matchSeen keeps the requests a Match was given, as copies it may not change.
type matchSeen struct {
	mu   sync.Mutex
	reqs []Request
}

func (s *matchSeen) add(r Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r)
}

func (s *matchSeen) all() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}

// A Match is given the write's own request: the Move of a move, the Old and New records without their Secret, and for a write a hook
// made through the Writer the request of the outer write, copied for each call so that a Match that changes it changes nothing for
// the next. Event.Tags reaches the handler's Func, and the Func's own copy is not the stored row.
//
//testhygiene:serial writes lineHooked, package state other tests share
func TestAMatchSeesTheMoveTheOuterWriteAndNoSecret(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var quotes, lines, after matchSeen
		qs, ls := &sink{}, &sink{}
		tagOf := func(r Request) []string {
			if r.Action == "" {
				return nil // a create: no row
			}
			return []string{"move:" + r.Action}
		}
		verify := func(context.Context, string) (Principal, error) { // an actor, so Quote keeps writers
			return Principal{Actor: "alice", Audience: []string{"http://127.0.0.1"}}, nil
		}
		_, ts := mk(t, []Interface{Quote{}, QuoteLine{}},
			WithAuth("http://127.0.0.1", verify, "https://idp.example.com"),
			withHandler(Handler{Name: "q", Func: qs.handle, Resources: []string{"quote"}, Match: func(_ context.Context, r Request) []string { quotes.add(r); return tagOf(r) }}),
			withHandler(Handler{Name: "lines", Func: ls.handle, Resources: []string{"quote_line"}, Match: func(_ context.Context, r Request) []string {
				lines.add(r)
				if r.Outer != nil {
					r.Outer.Old["status"], r.Outer.Action = "mangled", "mangled"
				}
				r.New["memo"] = "mangled"
				return []string{"line"}
			}}),

			withHandler(Handler{Name: "after", Func: ls.handle, Resources: []string{"quote_line"}, Match: func(_ context.Context, r Request) []string {
				after.add(r)
				return []string{"x"}
			}}),

			quick)
		send := func(method, path, body string, h ...string) (int, http.Header, string) {
			return hdo(t, method, ts.URL+path, body, append(h, "Authorization", "Bearer t")...)
		}
		c, _, b := send("POST", "/quotes", `{"pin":"hunter2"}`)
		var o struct{ ID string }
		if _ = json.Unmarshal([]byte(b), &o); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		for _, mv := range []string{"send", "pay"} {
			if c, _, b := send("POST", "/quotes/"+o.ID+"/"+mv, "", "If-Match", map[string]string{"send": `"1"`, "pay": `"2"`}[mv]); c != 200 {
				t.Fatalf("%s: %d %s", mv, c, b)
			}
		}
		qr := quotes.all()
		if len(qr) != 3 || qr[0].Action != "" || qr[1].Action != "send" || qr[2].Action != "pay" || qr[0].Old != nil || qr[1].Old["status"] != "draft" || qr[1].New["status"] != "sent" {
			t.Fatalf("the quote's Match saw %+v", qr)
		}
		for i, r := range qr {
			if _, has := r.Old["pin"]; has || r.Resource != "quote" || r.Outer != nil || r.New["status"] == nil {
				t.Errorf("call %d: Old %v or the request %+v holds the Secret, an outer write, or lacks the record", i, r.Old, r)
			}
			if _, has := r.New["pin"]; has {
				t.Errorf("call %d: New %v holds the Secret", i, r.New)
			}
		}
		lr, ar := lines.all(), after.all()
		if len(lr) != 1 || len(ar) != 1 || lr[0].Op != OpCreate || lr[0].Action != "" || lr[0].Outer == nil || lr[0].Outer.Resource != "quote" || ar[0].Outer == nil {
			t.Fatalf("the line's Matches saw %+v and %+v", lr, ar)
		}
		if ar[0].Outer.Action != "send" || ar[0].Outer.Old["status"] != "draft" {
			t.Errorf("the Outer of the next Match is %+v: the change of the one before reached it", ar[0].Outer)
		}
		if _, has := ar[0].Outer.Old["pin"]; has {
			t.Errorf("the Outer holds the Secret: %v", ar[0].Outer.Old)
		}
		if _, has := ar[0].Outer.New["pin"]; has || ar[0].Outer.New["status"] != "sent" {
			t.Errorf("the Outer's New is %v: it holds the Secret or is not the record", ar[0].Outer.New)
		}
		if ar[0].New["memo"] != "sent" {
			t.Errorf("the next Match got %v: the change of the one before reached it", ar[0].New)
		}
		if qr[0].Writers != nil || len(qr[1].Writers) != 1 || qr[1].Writers[0].Actor != qr[1].Actor {
			t.Errorf("Writers of the create and the send: %v and %v, want none and the creator", qr[0].Writers, qr[1].Writers)
		}
		for i, r := range qr {
			if _, has := r.Old[model.WritersField]; has || r.New[model.WritersField] != nil {
				t.Errorf("call %d: the writers are in the records: %v %v", i, r.Old, r.New)
			}
		}
		es := qs.ops(t, "patch", "patch")
		if !slices.Equal(es[0].Tags, []string{"move:send"}) || !slices.Equal(es[1].Tags, []string{"move:pay"}) {
			t.Errorf("the tags that reached the handler: %v and %v", es[0].Tags, es[1].Tags)
		}
		ls.ops(t, "create", "create") // the line's row of "lines" and of "after", one each
		if c, _, b := send("POST", "/quote_lines", `{"memo":"direct","quote_id":"`+o.ID+`"}`); c != 201 || !strings.Contains(b, `"direct"`) || strings.Contains(b, "mangled") {
			t.Errorf("the answer to a write whose Match changed its record: %d %s", c, b)
		}
		if lineHooked["memo"] != "direct" {
			t.Errorf("the record the hook was given is %v: a Match changed it", lineHooked)
		}
		// a restore gives the Match the restored record, without the Secret
		_, _, b = send("POST", "/quotes", `{"pin":"p2"}`)
		var gone struct{ ID string }
		_ = json.Unmarshal([]byte(b), &gone)
		if c, _, b := send("DELETE", "/quotes/"+gone.ID, "", "If-Match", `"1"`); c/100 != 2 {
			t.Fatalf("delete: %d %s", c, b)
		}
		if c, _, b := send("POST", "/quotes/"+gone.ID+"/restore", "", "If-Match", `"2"`); c != 200 {
			t.Fatalf("restore: %d %s", c, b)
		}
		last := quotes.all()[len(quotes.all())-1]
		if _, has := last.New["pin"]; has || last.Op != OpRestore || last.New["status"] != "draft" || last.New["deleted_at"] != nil {
			t.Errorf("the Match of a restore got %+v, want the restored record without the Secret", last)
		}
	})
}

// A handler without a Match and one with it, on one resource: a write the Match selects leaves a row of each and one it does not
// select a row of the first only; each row is delivered once, with its tags or none.
//
//testhygiene:serial writes lineHooked, package state other tests share
func TestAHandlerWithAMatchAndOneWithoutAreEachDeliveredOnce(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		all, sent := &sink{}, &sink{}
		_, ts := mk(t, []Interface{Quote{}, QuoteLine{}},
			withHandler(Handler{Name: "all", Func: all.handle, Resources: []string{"quote"}}),
			withHandler(Handler{Name: "sent", Func: sent.handle, Resources: []string{"quote"}, Match: func(_ context.Context, r Request) []string {
				if r.New["status"] == "sent" {
					return []string{"sent"}
				}
				return nil
			}}),

			quick)
		c, _, b := hdo(t, "POST", ts.URL+"/quotes", `{}`)
		var o struct{ ID string }
		if _ = json.Unmarshal([]byte(b), &o); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		for _, st := range []struct{ mv, version string }{{"send", `"1"`}, {"pay", `"2"`}} {
			if c, _, b := hdo(t, "POST", ts.URL+"/quotes/"+o.ID+"/"+st.mv, "", "If-Match", st.version); c != 200 {
				t.Fatalf("%s: %d %s", st.mv, c, b)
			}
		}
		a := all.ops(t, "create", "patch", "patch") // three writes: three rows
		s := sent.ops(t, "patch")                   // one of them is selected
		time.Sleep(150 * time.Millisecond)          // a delivery that repeats would show by now
		all.ops(t, "create", "patch", "patch")
		sent.ops(t, "patch")
		if a[0].Tags != nil || a[1].Tags != nil || !slices.Equal(s[0].Tags, []string{"sent"}) || s[0].Action != "send" {
			t.Errorf("the tags of the handler without a Match: %v %v, of the one with it: %v (move %q)", a[0].Tags, a[1].Tags, s[0].Tags, s[0].Action)
		}
	})
}

// ---- outbox_message ----

// obFix is an app of core's tables open to every request but the table of outbox_message, which a test gives, over a database it can write.
type obFix struct {
	*apFix
	db *pgxpool.Pool
}

// denyMail is the row of a policy that hides the rows of the handler "mail".
const denyMail = `{"key":"no-mail","when":{"field":"handler","eq":"mail"},"then":{"effect":"deny"}}`

func obApp(t *testing.T, v Verifier, rows string, more ...table) *obFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, v, "https://idp.example.com")}, seedTables(append(append(openTables(), table{outboxMessage{}, rows}), more...)...)...)
	schemas := []Interface{Bare{}}
	for _, m := range more { // the app's own schemas of the test
		schemas = append(schemas, m.of)
	}
	pool := pgStore(t, schemas, opts...)
	c := newConfig(append([]Option{pool}, opts...))
	rs, err := c.resources(schemas) // as New: newEnv lists the schemas alone, and core's outbox_message is joined by config.resources
	if err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t.Context(), rs, os.Getenv, os.Stderr, c)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &obFix{&apFix{t, a}, c.pool}
}

// row writes a row of z0_outbox for handler in status and answers its message_id. A handler this app does not run ("ghost", "mail") has no
// runner that claims it, and its row is an orphan unless another live instance runs it (runs).
func (f *obFix) row(handler, status string) string {
	f.t.Helper()
	var id string
	err := f.db.QueryRow(f.t.Context(), `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at, last_error, message_id)
		VALUES (gen_random_uuid(), $1::text, 'bare', gen_random_uuid(), 'create', 1, now(), $2::text, CASE WHEN $2::text = 'pending' THEN 0 ELSE 3 END, now(),
		CASE WHEN $2::text = 'dead' THEN 'boom' END, gen_random_uuid()) RETURNING message_id::text`, handler, status).Scan(&id)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

// runs writes the entry of another instance of the deployment, live now and running handlers (its heartbeat): no runner of this app takes
// their rows, and the rows are no orphans.
func (f *obFix) runs(handlers ...string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.t.Context(), `INSERT INTO z0_outbox_instances (id, handlers, beat_at) VALUES (gen_random_uuid(), $1::text[], now())`, handlers); err != nil {
		f.t.Fatal(err)
	}
}

// stateOf is the status and attempts of a row, and false when it is gone.
func (f *obFix) stateOf(id string) (status string, attempts int, ok bool) {
	f.t.Helper()
	err := f.db.QueryRow(f.t.Context(), `SELECT status, attempts FROM z0_outbox WHERE message_id = $1::uuid`, id).Scan(&status, &attempts)
	return status, attempts, err == nil
}

func (f *obFix) count(where string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT count(*) FROM z0_outbox WHERE `+where).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A dead row is listed and got as a record. A policy that denies the handler "mail" hides its row: a get and an action are 404, and it is not
// in the list.
func TestOutboxMessageIsReadAndHiddenByThePolicy(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, "["+allowRow+","+denyMail+"]")
	dead, mail := f.row("ghost", "dead"), f.row("mail", "dead")
	code, b := f.do(apAlice, "GET", "/outbox_messages/"+dead, "")
	mustHave(t, "a dead row", code, b, 200, `"handler":"ghost"`, `"status":"dead"`, `"attempts":3`, `"last_error":"boom"`, `"id":"`+dead+`"`)
	if code, b = f.do(apAlice, "GET", "/outbox_messages/"+mail, ""); code != 404 {
		t.Errorf("a hidden row: %d %s, want 404", code, b)
	}
	code, b = f.do(apAlice, "GET", "/outbox_messages", "")
	if code != 200 || !strings.Contains(b, dead) || strings.Contains(b, mail) {
		t.Errorf("the list: %d %s, want the ghost row and not the mail row", code, b)
	}
	for _, act := range []string{"retry", "discard"} {
		if code, b = f.do(apAlice, "POST", "/outbox_messages/"+mail+"/"+act, ""); code != 404 {
			t.Errorf("%s of a hidden row: %d %s, want 404", act, code, b)
		}
	}
	if s, _, ok := f.stateOf(mail); !ok || s != "dead" {
		t.Errorf("the hidden row is %q (there %v), want dead and untouched", s, ok)
	}
}

// With no table in force for the outbox an action on a row is not found, on its route and in a batch alike: the row is hidden first, so neither has a 403 that
// could say that no rule is in force. The list says it.
func TestAnActionOfAClosedOutboxIsNotFound(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead := f.row("ghost", "dead")
	if _, err := testdb.Fixture(t, f.db).Exec(t.Context(), `UPDATE decisions SET active_version_id = NULL WHERE resource = 'outbox_message'`); err != nil {
		t.Fatal(err)
	}
	code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "")
	mustHave(t, "the route", code, b, 404, `"code":"not_found"`)
	code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`"}]}`)
	mustHave(t, "the batch", code, b, 404, `"code":"not_found"`)
	code, b = f.do(apAlice, "GET", "/outbox_messages", "")
	mustHave(t, "the list", code, b, 403, "no rule is in force for outbox_message")
}

// Retry puts a dead row back to pending with no attempt (204); a row that is not dead, and one that is not there, is refused; the action writes
// no outbox row, so no handler hears of it.
func TestRetryPutsADeadRowBack(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead, pending, delivered := f.row("ghost", "dead"), f.row("ghost", "pending"), f.row("z0_flow", "delivered")
	before := f.count("true")
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", ""); code != 204 {
		t.Fatalf("retry of a dead row: %d %s", code, b)
	}
	if s, n, _ := f.stateOf(dead); s != "pending" || n != 0 {
		t.Errorf("after a retry the row is %s with %d attempts, want pending with 0", s, n)
	}
	for _, id := range []string{dead, pending, delivered} { // pending now, pending, delivered
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+id+"/retry", "")
		mustHave(t, "a retry of a row that is not dead", code, b, 409, `"code":"action_refused"`)
	}
	_, b := f.do(apAlice, "GET", "/catalogue.json", "") // the rows that answer it list it
	var cat struct {
		Operations []struct {
			ID     string   `json:"id"`
			Errors []string `json:"errors"`
		} `json:"operations"`
	}
	if err := json.Unmarshal([]byte(b), &cat); err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, o := range cat.Operations {
		if slices.Contains(o.Errors, model.CodeActionRefused) && slices.Contains(o.Errors, model.CodeStale) {
			list = append(list, o.ID)
		}
	}
	slices.Sort(list)
	if want := []string{"batch", "discard_outbox_message", "retry_outbox_message"}; !slices.Equal(list, want) {
		t.Errorf("the rows that list action_refused and stale: %v, want %v", list, want)
	}
	if s, _, _ := f.stateOf(delivered); s != "delivered" {
		t.Errorf("a refused retry changed the row to %s", s)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/00000000-0000-4000-8000-000000000001/retry", ""); code != 404 {
		t.Errorf("retry of no row: %d %s, want 404", code, b)
	}
	if f.count("resource = 'outbox_message'") != 0 || f.count("true") != before {
		t.Errorf("an outbox row was written by a retry: %d rows of %d", f.count("true"), before)
	}
}

// Discard deletes a dead row; a row of a handler this app runs that is not dead is 409 and stays; so is a pending row of a handler that another
// live instance runs (no orphan).
func TestDiscardDeletesADeadRowOnly(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	f.runs("ghost")
	dead, pending, delivered := f.row("ghost", "dead"), f.row("ghost", "pending"), f.row("z0_flow", "delivered")
	before := f.count("true")
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/discard", ""); code != 204 {
		t.Fatalf("discard of a dead row: %d %s", code, b)
	}
	if code, b := f.do(apAlice, "GET", "/outbox_messages/"+dead, ""); code != 404 {
		t.Errorf("get after a discard: %d %s, want 404", code, b)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", ""); code != 404 {
		t.Errorf("retry after a discard: %d %s, want 404", code, b)
	}
	for _, id := range []string{pending, delivered} {
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+id+"/discard", "")
		mustHave(t, "a discard of a live row", code, b, 409, `"code":"action_refused"`)
		if _, _, ok := f.stateOf(id); !ok {
			t.Errorf("a refused discard deleted the row %s", id)
		}
	}
	if f.count("true") != before-1 || f.count("resource = 'outbox_message'") != 0 {
		t.Errorf("%d rows after a discard of one of %d, or an outbox row was written", f.count("true"), before)
	}
}

// Each operation has its own scope: a token that holds the scope of one is refused the other (403 insufficient_scope), and the one it holds
// runs; a batch item of each is held to the same scope.
func TestEachOutboxActionHasItsOwnScope(t *testing.T) {
	t.Parallel()
	scoped := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: restAud, Scopes: []string{"outbox_messages:" + tok}, CheckScopes: true}, nil
	}
	f := obApp(t, scoped, allowAll())
	for _, c := range []struct{ tok, run, other string }{{"get", "", "retry"}, {"retry", "retry", "discard"}, {"discard", "discard", "retry"}} {
		id := f.row("ghost", "dead")
		code, b := f.do(c.tok, "POST", "/outbox_messages/"+id+"/"+c.other, "")
		mustHave(t, "the other action", code, b, 403, "insufficient_scope", "outbox_messages:"+c.other)
		if s, _, ok := f.stateOf(id); !ok || s != "dead" {
			t.Errorf("token %s: a refused %s changed the row to %q (there %v)", c.tok, c.other, s, ok)
		}
		if c.run != "" {
			if code, b = f.do(c.tok, "POST", "/outbox_messages/"+id+"/"+c.run, ""); code != 204 {
				t.Errorf("token %s: %s: %d %s, want 204", c.tok, c.run, code, b)
			}
		}
	}
	// A batch runs each action as its route does, held to its own scope
	id := f.row("ghost", "dead")
	code, b := f.do("retry", "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"discard","id":"`+id+`"}]}`)
	mustHave(t, "a batch of discard with the retry's scope", code, b, 403, "insufficient_scope", "outbox_messages:discard")
	if s, _, ok := f.stateOf(id); !ok || s != "dead" {
		t.Errorf("a refused batch changed the row to %q (there %v)", s, ok)
	}
	code, b = f.do("retry", "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+id+`","if_match":1}]}`)
	mustHave(t, "a batch of retry with its scope", code, b, 200)
	if s, _, _ := f.stateOf(id); s != "pending" {
		t.Errorf("a batch of retry left the row %q, want pending", s)
	}
}

// RFC 9110 13.1.1: an outbox action evaluates the If-Match it is sent, on its route and as a batch item's if_match: another
// revision, or a validator z0 did not issue, is 412 and the row stays; the row's own runs; none runs as before.
func TestAnOutboxMoveHonoursIfMatch(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead := f.row("ghost", "dead")
	for _, tag := range []string{`"2"`, `W/"1"`, `"x"`, ""} { // an empty If-Match is a list no row's tag is in (never 428: the route needs no If-Match)
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "If-Match", tag)
		mustHave(t, "a retry with If-Match "+strconv.Quote(tag), code, b, 412, "precondition_failed")
	}
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`","if_match":2}]}`)
	mustHave(t, "a batch retry with if_match 2", code, b, 412, "precondition_failed", `"index":0`)
	if s, _, _ := f.stateOf(dead); s != "dead" {
		t.Fatalf("a refused action left the row %s", s)
	}
	if code, b = f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "If-Match", `"1.z0"`); code != 204 {
		t.Fatalf("a retry with the row's own ETag: %d %s", code, b)
	}
	other := f.row("ghost", "dead")
	if code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"discard","id":"`+other+`","if_match":1}]}`); code != 200 {
		t.Errorf("a batch discard with the row's if_match: %d %s", code, b)
	}
	// RFC 9110 13.1.1: * is true for a row that exists, so no condition (not 428: the route needs no If-Match); a row that is not there is 404
	third := f.row("ghost", "dead")
	if code, b = f.do(apAlice, "POST", "/outbox_messages/"+third+"/discard", "", "If-Match", "*"); code != 204 {
		t.Errorf("a discard with If-Match *: %d %s, want 204", code, b)
	}
	if _, _, ok := f.stateOf(third); ok {
		t.Error("a discard with If-Match * left the row")
	}
	code, b = f.do(apAlice, "POST", "/outbox_messages/"+third+"/discard", "", "If-Match", "*")
	mustHave(t, "a discard with If-Match * of a row that is gone", code, b, 404, "not_found")
	fourth := f.row("ghost", "dead")
	if code, b = f.do(apAlice, "POST", "/outbox_messages/"+fourth+"/discard", ""); code != 204 {
		t.Errorf("a discard with no If-Match: %d %s", code, b)
	}
}

// RFC 9110 13.2.1, a server ignores the preconditions of a request it would refuse: a policy that allows the get and denies
// retry answers 403 to a retry with a wrong If-Match, on the route and as a /batch item, as it does with none; the row stays dead. An item that
// cites an approval_request is asked first too (BindOutside), and its 412 rolls the binding back: the request stays unused.
func TestAnOutboxMoveRefusedByThePolicyIsNever412(t *testing.T) {
	t.Parallel()
	noRetry := `{"key":"no-retry","when":{"field":"$request.action","eq":"retry"},"then":{"effect":"deny"}}`
	f := obApp(t, apVerify, "["+noRetry+","+allowRow+"]")
	dead := f.row("ghost", "dead")
	for _, tag := range []string{"", `"2"`, `W/"1"`, `"1.z0"`} {
		var hdr []string
		if tag != "" {
			hdr = []string{"If-Match", tag}
		}
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "", hdr...)
		mustHave(t, "a retry the policy denies, If-Match "+tag, code, b, 403, `"code":"forbidden"`)
	}
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`","if_match":2}]}`)
	mustHave(t, "a batch retry the policy denies, if_match 2", code, b, 403, `"index":0`)
	if s, _, _ := f.stateOf(dead); s != "dead" {
		t.Fatalf("a refused retry left the row %s", s)
	}
	// the policy allows it, and the If-Match is wrong: 412, as before
	g := obApp(t, apVerify, allowAll())
	row := g.row("ghost", "dead")
	code, b = g.do(apAlice, "POST", "/outbox_messages/"+row+"/retry", "", "If-Match", `"2"`)
	mustHave(t, "a retry the policy allows, If-Match 2", code, b, 412, "precondition_failed")
}

// An action's route answers an error as /batch answers the item (rest.Refuse is the one writer): contention is 409
// contention, a write past its time 503 timeout with its Retry-After, a commit whose connection was lost 503 outcome_unknown; none of those
// and no client that went away logs an Error line; any other error is the server's 500 and an Error line.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAnOutboxMoveAnswersAnErrorAsEveryRoute(t *testing.T) {
	logs := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	serial := &pgconn.PgError{Code: "40001"}
	for _, c := range []struct {
		err        error
		code       int
		want       string
		retryAfter bool
		error      bool
	}{
		{fmt.Errorf("%w: %w", model.ErrContention, serial), 409, `"code":"contention"`, false, false},
		{fmt.Errorf("%w: %w", model.ErrTimeout, serial), 503, `"code":"timeout"`, true, false},
		{fmt.Errorf("%w: %w", model.ErrContention, model.ErrTimeout), 503, `"code":"timeout"`, true, false},
		{fmt.Errorf("commit: %w", model.ErrOutcomeUnknown), 503, `"code":"outcome_unknown"`, false, false},
		{context.Canceled, 500, `"code":"internal_error"`, false, false},
		{errors.New("boom"), 500, `"code":"internal_error"`, false, true},
	} {
		before := strings.Count(logs.String(), "level=ERROR")
		w := httptest.NewRecorder()
		rest.Refuse(w, httptest.NewRequest("POST", "/outbox_messages/x/retry", nil), model.ResOutboxMessage, c.err)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) || (w.Header().Get("Retry-After") != "") != c.retryAfter {
			t.Errorf("%v: %d %s (Retry-After %q), want %d %s, Retry-After %v", c.err, w.Code, w.Body.String(), w.Header().Get("Retry-After"), c.code, c.want, c.retryAfter)
		}
		if errs := strings.Count(logs.String(), "level=ERROR") - before; (errs > 0) != c.error {
			t.Errorf("%v: %d Error lines, want any: %v", c.err, errs, c.error)
		}
	}
}

// The OpenAPI row of each action is the override's: its operationId, its path and its two conflicts.
func TestTheOutboxActionsAreInTheOpenAPIDocument(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	mustHave(t, "the document", code, b, 200, `"retry_outbox_message"`, `"discard_outbox_message"`, `/outbox_messages/{id}/retry`, `/outbox_messages/{id}/discard`, "action_refused",
		"the row changed since the If-Match version")
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	type param struct {
		Name     string `json:"name"`
		Required bool   `json:"required"`
	}
	for _, action := range []string{"retry", "discard"} { // If-Match is taken when it is sent, never needed
		var op struct{ Parameters []param }
		if err := json.Unmarshal(doc.Paths["/outbox_messages/{id}/"+action]["post"], &op); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(op.Parameters, param{"If-Match", false}) {
			t.Errorf("%s: the parameters %+v have no If-Match that is not required", action, op.Parameters)
		}
	}
}

// hearAll is a handler of every write that does nothing: the start's writes leave rows for it.
func hearAll() Option {
	_, opt := plugHandler(Handler{Name: "hear_all", Func: func(context.Context, http.Handler, Event) error { return nil }})
	return opt
}

// regApp is an app with the handler hear_all over a database whose z0_outbox refuses a row written while z0_outbox_instances is empty; it
// answers the app, its config, the pool and what the app wrote on stderr. tune is the test seams of the app (its heartbeat).
func regApp(t *testing.T, tune *tuning) (*App, config, *pgxpool.Pool, *syncBuffer) {
	t.Helper()

	pgtest.Own(t) // the test adds a trigger
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com"), hearAll(), withTuning(tune)}, seedTables(append(openTables(), table{outboxMessage{}, allowAll()})...)...)
	schemas := []Interface{Bare{}}
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	probe := `CREATE FUNCTION no_instance() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM z0_outbox_instances) THEN RAISE EXCEPTION 'an outbox row before the first heartbeat'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER no_instance BEFORE INSERT ON z0_outbox FOR EACH ROW EXECUTE FUNCTION no_instance()`
	if testdb.Protected() {
		// Check the same order from the first heartbeat. A trigger on the closed
		// outbox would make control run the migrator's code.
		probe = `CREATE FUNCTION no_message() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 IF NOT EXISTS (SELECT FROM z0_outbox_instances) AND EXISTS(SELECT FROM z0_outbox) THEN RAISE EXCEPTION 'an outbox row before the first heartbeat'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER no_message BEFORE INSERT ON z0_outbox_instances FOR EACH ROW EXECUTE FUNCTION no_message()`
	}
	if _, err := testdb.Migrator(t, c.pool).Exec(t.Context(), probe); err != nil {
		t.Fatal(err)
	}
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	a, err := newApp(t.Context(), rs, os.Getenv, &stderr, c)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a, c, c.pool, &stderr
}

// entries is the handlers of each entry of z0_outbox_instances.
func entries(t *testing.T, pool *pgxpool.Pool) (out [][]string) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT handlers FROM z0_outbox_instances`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var hs []string
		if err := rows.Scan(&hs); err != nil {
			t.Fatal(err)
		}
		out = append(out, hs)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Must 3 (Instances.live_instance_keeps_row with the first heartbeat): the start beats once before its first write that can enqueue, so
// every row the start writes finds the instance's entry (the trigger of regApp refuses one that does not, and the start writes rows of hear_all);
// after it the registry holds the one entry of the instance, with exactly the names of the app's handlers.
func TestTheInstanceBeatsBeforeTheStartWrites(t *testing.T) {
	t.Parallel()
	_, c, pool, _ := regApp(t, tuneOf(t))
	var names []string
	for _, h := range c.outboxHandlers() {
		names = append(names, h.Name)
	}
	if got := entries(t, pool); len(got) != 1 || !slices.Equal(got[0], names) {
		t.Errorf("the registry after the start: %v, want one entry %v", got, names)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = 'hear_all'`).Scan(&n); err != nil || n == 0 {
		t.Errorf("the start wrote %d rows of hear_all (%v): the trigger saw no write", n, err)
	}
}

// Must 4 (Instances.restart_changed_set): Close stops the heartbeat, then deletes the instance's entry, and no beat puts it back; a pending
// row of a handler only that instance ran, 409 before, is then an orphan at once (a beat in flight at Close is let finish, never cancelled: a
// cancelled one could commit after the leave). A heartbeat and a leave that succeed write nothing on stderr.
func TestCloseLeavesTheRegistry(t *testing.T) {
	t.Parallel()
	tune := tuneOf(t)
	tune.instanceBeat.Set(5 * time.Millisecond)
	a, _, pool, stderr := regApp(t, tune)
	var id string
	if err := pool.QueryRow(t.Context(), `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at)
		VALUES (gen_random_uuid(), 'hear_all', 'bare', gen_random_uuid(), 'create', 1, now(), 'pending', 0, now() + interval '1 day') RETURNING message_id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	st, err := postgres.New(t.Context(), pool, nil, model.OutboxTable, model.OutboxInstancesTable) // another process's store, which serves the discard
	if err != nil {
		t.Fatal(err)
	}
	judged := func() postgres.OutboxJudged {
		j, due := postgres.OutboxJudged{MessageID: id}, time.Time{}
		if err := pool.QueryRow(t.Context(), `SELECT status, attempts, last_error, due_at, revision FROM z0_outbox WHERE message_id = $1::uuid`, id).Scan(&j.Status, &j.Attempts, &j.LastError, &due, &j.Revision); err != nil {
			t.Fatal(err)
		}
		j.Due = model.TimeText(due)
		return j
	}
	if err := st.Discard(t.Context(), judged()); !errors.Is(err, postgres.ErrOutboxNotDead) {
		t.Fatalf("discard of a pending row of hear_all while the app runs: %v, want ErrOutboxNotDead", err)
	}
	j := judged()
	time.Sleep(30 * time.Millisecond) // a few heartbeats of the app
	a.Close()
	if got := entries(t, pool); len(got) != 0 {
		t.Fatalf("the registry after Close: %v, want no entry", got)
	}
	time.Sleep(50 * time.Millisecond) // ten periods of the heartbeat
	if got := entries(t, pool); len(got) != 0 {
		t.Fatalf("a heartbeat after Close put back %v", got)
	}
	if err := st.Discard(t.Context(), j); err != nil {
		t.Errorf("discard of the pending row of hear_all after Close: %v, want it deleted", err)
	}
	if s := stderr.String(); strings.Contains(s, "<nil>") { // (a beat slower than its bound under load is a true line, with its error)
		t.Errorf("a heartbeat or the leave that succeeded wrote on stderr:\n%s", s)
	}
}

// Instances must 4 on a start that fails after its first heartbeat (here the backfill of the folded text, which a trigger refuses): the start stops
// the heartbeat and leaves the registry as Close does, so a process that never served leaves no entry that keeps its handlers' rows for B.
func TestAStartThatFailsAfterItsFirstHeartbeatLeaves(t *testing.T) {
	t.Parallel()

	pgtest.Own(t) // the test adds a trigger
	tune := tuneOf(t)
	tune.instanceBeat.Set(5 * time.Millisecond)
	schemas := []Interface{Mug{}}
	opts := append([]Option{hearAll(), withTuning(tune)}, allowAllSeed(schemas)...)
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	if _, err := testdb.Migrator(t, c.pool).Exec(t.Context(), `INSERT INTO mugs (id, version, created_at, updated_at, name, rank) VALUES (gen_random_uuid(), 1, now(), now(), 'old', 1);
		CREATE FUNCTION no_fold() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no fold'; END $$;
		CREATE TRIGGER no_fold BEFORE UPDATE ON mugs FOR EACH ROW EXECUTE FUNCTION no_fold()`); err != nil {
		t.Fatal(err)
	}
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	if a, err := newApp(t.Context(), rs, os.Getenv, &stderr, c); err == nil || !strings.Contains(err.Error(), "folded text") {
		if a != nil {
			a.Close()
		}
		t.Fatalf("a start whose backfill the trigger refuses: %v, want its error", err)
	}
	if got := entries(t, c.pool); len(got) != 0 {
		t.Fatalf("the registry after the failed start: %v, want no entry", got)
	}
	time.Sleep(50 * time.Millisecond) // ten periods of the heartbeat
	if got := entries(t, c.pool); len(got) != 0 {
		t.Fatalf("a heartbeat after the failed start put back %v", got)
	}
}

// The start sets every field of the Store before its first heartbeat and before the heartbeat goroutine starts, which reads them (a
// field written after it raced each beat, under -race). A trigger records the idle timeout of each beat's transaction, in order: the first beat,
// then the beats of the goroutine, carry the app's.
func TestEveryHeartbeatRunsWithTheAppsIdleTimeout(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a table and a trigger
	tune := tuneOf(t)
	tune.instanceBeat.Set(time.Millisecond)
	schemas := []Interface{Bare{}}
	opts := append([]Option{hearAll(), withTuning(tune), WithIdleInTransactionTimeout(7 * time.Second)}, allowAllSeed(schemas)...)
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	if _, err := testdb.Migrator(t, c.pool).Exec(t.Context(), `CREATE TABLE beat_idles (n bigserial PRIMARY KEY, idle text NOT NULL);
		CREATE FUNCTION idle_of_beat() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		INSERT INTO beat_idles (idle) VALUES (current_setting('idle_in_transaction_session_timeout')); RETURN NEW; END $$;
		CREATE TRIGGER idle_of_beat BEFORE INSERT ON z0_outbox_instances FOR EACH ROW EXECUTE FUNCTION idle_of_beat()`); err != nil {
		t.Fatal(err)
	}
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	a, err := newApp(t.Context(), rs, os.Getenv, &stderr, c)
	if err != nil {
		t.Fatalf("the start (its first beat): %v", err)
	}
	after(t, a.Close)
	var idles []string
	for deadline := time.Now().Add(10 * time.Second); len(idles) < 3; time.Sleep(5 * time.Millisecond) { // the first beat and two of the goroutine
		if time.Now().After(deadline) {
			t.Fatalf("the beats in 10 s: %v, want three; stderr:\n%s", idles, stderr.String())
		}
		if err := c.pool.QueryRow(t.Context(), `SELECT coalesce(array_agg(idle ORDER BY n), '{}') FROM beat_idles`).Scan(&idles); err != nil {
			t.Fatal(err)
		}
	}
	if idles[0] != "7s" {
		t.Errorf("the first beat ran at idle_in_transaction_session_timeout %s, want the app's 7s", idles[0])
	}
	if i := slices.IndexFunc(idles[1:], func(s string) bool { return s != "7s" }); i >= 0 {
		t.Errorf("a beat of the goroutine ran at idle_in_transaction_session_timeout %s, want the app's 7s (all: %v)", idles[1+i], idles)
	}
}

// ---- outbox_message_rules ----

// OutboxPeek is an app resource whose Hook reads outbox_message in the transaction of its own write.
type OutboxPeek struct{ Schema }

func (OutboxPeek) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (OutboxPeek) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		_, err := ReaderFrom(ctx).List("outbox_message", 1)
		return err
	}
}

// siLocks counts the predicate locks that open SERIALIZABLE transactions hold on z0_outbox, in the database of f.
func (f *obFix) siLocks() (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE l.mode = 'SIReadLock' AND c.relname LIKE 'z0_outbox%' AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// No SERIALIZABLE transaction reads z0_outbox. A z0.Do's Get and List, and the Reader of a Hook (a flow's step is a
// Do), are refused for outbox_message with no predicate lock, while another SERIALIZABLE transaction is open; the REST get, in a View, still reads it.
func TestOutboxMessageIsNotReadInAWrite(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll(), table{OutboxPeek{}, allowAll()})
	id := f.row("ghost", "dead")
	app, err := f.db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Rollback(t.Context()) }()
	if _, err := app.Exec(t.Context(), `SELECT txid_current()`); err != nil { // a snapshot and a read-write transaction, so the locks of the others stay
		t.Fatal(err)
	}
	ctx, as := f.a.Context(t.Context()), As(Principal{Actor: "n-alice", Kind: KindPerson})
	for name, read := range map[string]func(tx Tx) error{
		"Tx.Get":          func(tx Tx) error { _, _, err := tx.Get("outbox_message", id); return err },
		"Tx.List":         func(tx Tx) error { _, err := tx.List("outbox_message", 5); return err },
		"a Hook's Reader": func(tx Tx) error { _, err := tx.Create("outbox_peek", map[string]any{"n": "x"}); return err },
	} {
		if err := Do(ctx, as, read); err == nil || !strings.Contains(err.Error(), "SERIALIZABLE") {
			t.Errorf("%s of outbox_message in a Do: %v, want the refusal that names SERIALIZABLE", name, err)
		}
		if n := f.siLocks(); n != 0 {
			t.Fatalf("%d predicate locks on z0_outbox after %s", n, name)
		}
	}
	if n := f.count("true"); n != 1 {
		t.Errorf("%d rows in z0_outbox, want the one written by hand: a refused read wrote one", n)
	}
	if code, b := f.do(apAlice, "GET", "/outbox_messages/"+id, ""); code != 200 {
		t.Errorf("the REST get (a View): %d %s, want 200", code, b)
	}
	if n := f.siLocks(); n != 0 {
		t.Errorf("%d predicate locks after the REST get", n)
	}
	// the registry z0_outbox_instances (the pattern of siLocks matches it): the instance's heartbeat, and a discard, which reads it
	if err := f.a.store.(*postgres.Store).Beat(t.Context(), entries(t, f.db)[0]); err != nil {
		t.Fatal(err)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+f.row("ghost", "pending")+"/discard", ""); code != 204 {
		t.Errorf("the discard of an orphan: %d %s, want 204", code, b)
	}
	if n := f.siLocks(); n != 0 {
		t.Errorf("%d predicate locks after a heartbeat and a discard", n)
	}
}

// A permission table whose aggregate names outbox_message is refused when it is made (the seed of an app is made at its start); the same
// aggregate over another resource starts.
func TestAPolicyThatCountsTheOutboxIsRefusedAtTheStart(t *testing.T) {
	t.Parallel()
	start := func(resource string) error {
		tb := tableOf("[" + allowRow + `,{"key":"r","when":{"field":"$input.n","gt":99},"then":{"effect":"deny"}}]`)
		tb["inputs"] = json.RawMessage(`[{"name":"n","value":{"count":{"resource":"` + resource + `"}}}]`)
		seed, _ := json.Marshal([]map[string]any{{"name": "allow-bare", "resource": "bare", "table": tb}})
		opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), FixtureTables(seed)}
		schemas := []Interface{Bare{}}
		c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
		rs, err := c.resources(schemas) // as New: core's outbox_message is a resource of the app, so a table may name it
		if err != nil {
			t.Fatal(err)
		}
		a, err := newApp(t.Context(), rs, os.Getenv, os.Stderr, c)
		if err == nil {
			a.Close()
		}
		return err
	}
	if err := start("bare"); err != nil {
		t.Fatalf("a count of bare: %v", err)
	}
	if err := start("outbox_message"); err == nil || !strings.Contains(err.Error(), "outbox") {
		t.Errorf("a count of outbox_message: %v, want a refusal that names the outbox", err)
	}
}

// z0.Scopes lists the four scopes of outbox_message, the list a module that mints tokens cuts them to, and a checked token that holds
// outbox_messages:retry from that list runs a retry (no copy of the names).
func TestScopesListsTheOutboxMessageScopes(t *testing.T) {
	t.Parallel()
	scopes, err := Scopes([]Interface{Bare{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"read", "list", "retry", "discard"} {
		if !slices.Contains(scopes, "outbox_messages:"+op) {
			t.Errorf("Scopes has no outbox_messages:%s: %v", op, scopes)
		}
	}
	held := func(_ context.Context, tok string) (Principal, error) { // the token names the operation; the scope it holds is the one the list has
		i := slices.IndexFunc(scopes, func(s string) bool { return strings.HasPrefix(s, "outbox_messages:") && strings.HasSuffix(s, ":"+tok) })
		var have []string
		if i >= 0 {
			have = []string{scopes[i]}
		}
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: restAud, Scopes: have, CheckScopes: true}, nil
	}
	f := obApp(t, held, allowAll())
	id := f.row("ghost", "dead")
	if code, b := f.do("retry", "POST", "/outbox_messages/"+id+"/retry", ""); code != 204 {
		t.Errorf("a retry with outbox_messages:retry from Scopes: %d %s, want 204", code, b)
	}
	if s, _, _ := f.stateOf(id); s != "pending" {
		t.Errorf("the row is %s after the retry, want pending", s)
	}
}

// The ETag of an outbox row changes with a retry; the version is the row's revision, which never repeats, so the tag is strong.
func TestTheETagOfAnOutboxRowChangesWithARetry(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	id := f.row("ghost", "dead")
	etag := func() string {
		req := httptest.NewRequest("GET", "/outbox_messages/"+id, nil)
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+apAlice)
		w := httptest.NewRecorder()
		f.a.ServeHTTP(w, req)
		return w.Header().Get("ETag")
	}
	before := etag()
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+id+"/retry", ""); code != 204 {
		t.Fatalf("retry: %d %s", code, b)
	}
	if after := etag(); before == "" || after == "" || after == before {
		t.Errorf("the ETag is %s before and %s after a retry, want two different ones", before, after)
	}
	if !strings.HasPrefix(before, `"`) {
		t.Errorf("the ETag of an outbox row is %s, want a strong one", before)
	}
}

// snap is the whole row as JSON ("" when it is gone): a refusal leaves it as it was (claimed_by, attempts and claimed_until included).
func (f *obFix) snap(id string) string {
	f.t.Helper()
	var s string
	if err := f.db.QueryRow(f.t.Context(), `SELECT coalesce((SELECT to_jsonb(o)::text FROM z0_outbox o WHERE message_id = $1::uuid), '')`, id).Scan(&s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

// At the API: the claimed row of a handler that no live instance runs, whose lease ran out, is discarded (204) and is then 404,
// though it was written after the app started (the start guard is gone: Instances.start_guard_never_orphan); it is not retried (409 action_refused).
// One whose lease is live is 409, and so is an expired one of a handler another live instance runs; a refusal leaves the whole row as it was.
func TestAnOrphanWhoseLeaseRanOutIsDiscarded(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	f.runs("mail") // another instance, live, runs mail
	// the rows are written after the start of the app, all claimed by a runner that is gone
	claimed := func(handler, lease string) string {
		id := f.row(handler, "claimed")
		if _, err := f.db.Exec(t.Context(), `UPDATE z0_outbox SET claimed_by = 'gone', claimed_until = now() `+lease+` WHERE message_id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const past, future = "- interval '1 day'", "+ interval '1 hour'"
	// (an expired claim of a handler this app runs is the store's test: the app's own runner takes such a row back at once)
	held, expired, ran := claimed("ghost", future), claimed("ghost", past), claimed("mail", past)
	for _, c := range []struct{ id, action string }{{held, "discard"}, {ran, "discard"}, {expired, "retry"}} {
		was := f.snap(c.id)
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+c.id+"/"+c.action, "")
		mustHave(t, c.action+" of "+was, code, b, 409, `"code":"action_refused"`)
		if f.snap(c.id) != was {
			t.Errorf("the refused %s changed the row %s into %s", c.action, was, f.snap(c.id))
		}
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+expired+"/discard", ""); code != 204 {
		t.Errorf("discard of an orphan whose lease ran out: %d %s, want 204", code, b)
	}
	if code, b := f.do(apAlice, "GET", "/outbox_messages/"+expired, ""); code != 404 {
		t.Errorf("get after the discard: %d %s, want 404", code, b)
	}
	if _, _, ok := f.stateOf(expired); ok {
		t.Errorf("the row is still there")
	}
}

// A retry and a discard leave one log line with the actor, the action and the message_id (no audit row, no outbox row).
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARetryAndADiscardAreLogged(t *testing.T) {
	f := obApp(t, apVerify, allowAll())
	retried, discarded := f.row("ghost", "dead"), f.row("ghost", "dead")
	logs := &logSink{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+retried+"/retry", ""); code != 204 {
		t.Fatalf("retry: %d %s", code, b)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+discarded+"/discard", ""); code != 204 {
		t.Fatalf("discard: %d %s", code, b)
	}
	out := logs.String()
	for _, want := range []string{"action=retry", "message_id=" + retried, "action=discard", "message_id=" + discarded, "actor=n-alice"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log has no %q:\n%s", want, out)
		}
	}
}

// MCP's run reaches the same override as REST (an override is served by its REST handler, which judges the
// scope and the policy as for any request), so a retry and a discard by MCP are made as REST makes them.
func TestMCPRunsTheOutboxMovesThroughTheRESTHandler(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		aud := restAud
		if tok == "mcp" {
			aud = []string{authRes + "/mcp"}
		}
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: aud}, nil
	}
	f := obApp(t, verify, allowAll())
	ts := httptest.NewServer(f.a)
	after(t, ts.Close)
	cs, err := mcpWithToken(ts, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	list := hrefOf(t, cs, "/outbox_messages")
	for action, after := range map[string]string{"retry": "pending", "discard": ""} {
		id := f.row("ghost", "dead")
		opened, isErr := tool(t, cs, "open", map[string]any{"href": list + "/" + id})
		var rec struct{ ETag string }
		if err := json.Unmarshal([]byte(opened), &rec); isErr || err != nil {
			t.Fatalf("open the row: %v %v %s", isErr, err, opened)
		}
		text, isErr := tool(t, cs, "run", map[string]any{"href": list + "/" + id, "control": action, "version": rec.ETag})
		if isErr || !strings.Contains(text, `"status":204`) {
			t.Errorf("MCP %s: %v %s, want 204 as REST answers", action, isErr, text)
		}
		if s, _, ok := f.stateOf(id); s != after || ok != (after != "") {
			t.Errorf("after MCP's %s the row is %q (there %v), want %q", action, s, ok, after)
		}
	}
}

// ---- outbox_runners ----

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

// Close stops the claim loop, waits for every delivery and its end, then leaves the registry. While three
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
	after(t, a.Close)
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
