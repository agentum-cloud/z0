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
)

// Four resources for Request.Internal. Cashbook and Conduit are closed to everyone but the engine's own bookkeeping (their rule allows a
// request only when Internal is set), Lockbox has no rule so it is closed by default, and Wicket allows everything and only records.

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
	hook *bool // Request.Internal as a hook saw it
}

func noteAsk(resource string, req Request) {
	internalAsked.Lock()
	defer internalAsked.Unlock()
	internalAsked.asks = append(internalAsked.asks, internalAsk{resource, req.Op, req.Internal, req.Outer != nil && req.Outer.Internal, req.Actor, req.Kind, req.Handler, req.Anonymous})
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
		if a.Internal != (a.Handler != "") {
			t.Errorf("Internal and Handler disagree: %+v", a)
		}
	}
}

func onlyInternal(resource string) Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		noteAsk(resource, req)
		if req.Internal {
			return Allow(), nil
		}
		return Deny(), nil
	}
}

type Cashbook struct{ Schema }

func (Cashbook) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Cashbook) Policy() Rule    { return onlyInternal("cashbook") }

type Lockbox struct{ Schema }

func (Lockbox) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// wicketSawPrincipal is set when the Rule of a Wicket was asked about an Internal request with a token of a request in its context.
var wicketSawPrincipal atomic.Bool

type Wicket struct{ Schema }

func (Wicket) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Wicket) Policy() Rule {
	return func(ctx context.Context, _ Reader, req Request) (Decision, error) {
		noteAsk("wicket", req)
		if _, ok := PrincipalFrom(ctx); ok && req.Internal && req.New["title"] == "s" { // the one write of that test whose context carries a token
			wicketSawPrincipal.Store(true)
		}
		return Allow(), nil
	}
}

// A Conduit is written only by the engine; its hook writes a Cashbook row ("nest") or asks Allowed about one ("ask").
type Conduit struct{ Schema }

func (Conduit) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Conduit) Policy() Rule    { return onlyInternal("conduit") }
func (Conduit) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		internalAsked.Lock()
		seen := req.Internal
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
	a, ts := memoryApp(t, []Interface{Cashbook{}, Conduit{}, Lockbox{}, Wicket{}}, WithHandler(h))
	takeInternalAsks()
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"wake"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not run")
	}
	return a
}

// A request through the api of a handler is Internal, whatever principal it runs as, a read included; the rule of a resource that opts in
// lets it through, one that does not still refuses it, and the principal of the call is what it was.
func TestARequestThroughAHandlersAPIIsInternal(t *testing.T) {
	var codes []int
	var marked bool
	internalApp(t, func(ctx context.Context, api http.Handler) {
		marked = model.InternalFrom(ctx) != "" // the context of a delivery carries no mark: only the api does
		pat := WithPrincipal(ctx, Principal{Actor: "pat", Kind: KindPerson})
		codes = []int{
			apiDo(ctx, api, "POST", "/cashbooks", `{"title":"a"}`),
			apiDo(pat, api, "POST", "/cashbooks", `{"title":"b"}`),
			apiDo(ctx, api, "GET", "/cashbooks", ""),
			apiDo(ctx, api, "POST", "/lockboxes", `{"title":"c"}`),
			apiDo(ctx, api, "POST", "/batch", `{"operations":[{"resource":"cashbooks","op":"create","body":{"title":"d"}}]}`),
		}
	})
	if marked {
		t.Error("the context a handler is given for a delivery carries the Internal mark")
	}
	if want := []int{201, 201, 200, 403, 200}; !equalInts(codes, want) {
		t.Fatalf("codes %v, want %v", codes, want)
	}
	var system, pat, reads int
	asks := takeInternalAsks()
	checkAsks(t, asks)
	for _, a := range asks {
		switch {
		case a.Resource == "wicket":
			continue // the write that woke the handler came from the network
		case a.Resource != "cashbook":
			t.Errorf("an ask of %+v", a)
		case !a.Internal || a.Handler != "h":
			t.Errorf("a request through the api of the handler h is not Internal with Handler h: %+v", a)
		case a.Op == OpGet || a.Op == OpList:
			reads++
		case a.Actor == "pat" && a.Kind == KindService:
			pat++ // the principal of WithPrincipal, narrowed to a service as before
		case a.Actor == "" && a.Kind == KindService:
			system++ // the handler's own write-back: a service with no actor
		}
	}
	if system < 2 || pat < 1 || reads < 1 {
		t.Errorf("asks: system %d, pat %d, reads %d", system, pat, reads)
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
func TestNothingButAHandlersAPISetsInternal(t *testing.T) {
	a, ts := memoryApp(t, []Interface{Cashbook{}, Conduit{}, Lockbox{}, Wicket{}})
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
	// WithPrincipal on the context of the public ServeHTTP changes nothing: it is read by a handler's api only
	req := httptest.NewRequestWithContext(WithPrincipal(t.Context(), Principal{Actor: "pat", Kind: KindPerson}), "POST", "/cashbooks", strings.NewReader(`{"title":"p"}`))
	req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
	if w := httptest.NewRecorder(); func() int { a.ServeHTTP(w, req); return w.Code }() == 201 {
		t.Errorf("WithPrincipal on the public ServeHTTP wrote a Cashbook")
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
		if a.Internal {
			t.Errorf("a request of the network, batch, MCP or WithPrincipal is Internal: %+v", a)
		}
		open = open || a.Resource == "wicket" && a.Op == OpCreate
	}
	if !open {
		t.Error("the MCP create of an Wicket was not asked")
	}
}

// A write a hook asks for through its Writer is not a call through the api: its Request is not Internal, though its Outer (the write it
// belongs to) is, and a question of Allowed asked inside an Internal write is the question of its principal alone.
func TestAHooksWriteAndAQuestionAreNotInternal(t *testing.T) {
	var codes []int
	internalApp(t, func(ctx context.Context, api http.Handler) {
		codes = []int{
			apiDo(ctx, api, "POST", "/conduits", `{"title":"nest"}`),
			apiDo(ctx, api, "POST", "/conduits", `{"title":"ask"}`),
		}
	})
	if codes[0] == 201 || codes[1] != 201 {
		t.Errorf("codes %v: the nested write of a Cashbook must be refused, the relay with a question must be written", codes)
	}
	var nested, conduits bool
	for _, a := range takeInternalAsks() {
		switch {
		case a.Resource == "cashbook" && a.Op == OpCreate && !a.Internal && a.OuterInternal:
			nested = true
		case a.Resource == "cashbook" && a.Internal:
			t.Errorf("a write of a hook, or a question, is Internal: %+v", a)
		case a.Resource == "conduit" && a.Op == OpCreate && a.Internal:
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
		t.Error("the hook of an Internal write does not see Request.Internal")
	}
}
