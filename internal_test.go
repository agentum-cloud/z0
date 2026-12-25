// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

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

// internalRows allow a request only when a handler makes them; the spies of internalSpies note each ask (S32).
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
			system++ // the handler's own write-back: AsHandler, no actor and the kind unknown (18.4a: it was a service)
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
	// A10: WithAuthority on the context of the public ServeHTTP changes nothing: it is read by a handler's api only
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

// A3 (L6 hook_writes_inherit): a write a hook asks for through its Writer under a call through the api carries the handler's mark, as under
// its Do (18.4a; it was unmarked), and a question of Allowed asked inside an Internal write is the question of its principal alone.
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
