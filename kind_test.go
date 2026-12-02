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

	"github.com/agentum-cloud/z0/internal/model"
)

// Deal is a resource whose rule allows everything and records who asked: the kind, the agent behind and the actor of each write.
type Deal struct{ Schema }

func (Deal) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

type dealAsk struct {
	Op                string
	Kind              Kind
	Via, Actor, Title string
}

var dealAsked struct {
	sync.Mutex
	asks []dealAsk
}

func (Deal) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op != OpGet && req.Op != OpList {
			dealAsked.Lock()
			t, _ := req.New["title"].(string)
			dealAsked.asks = append(dealAsked.asks, dealAsk{string(req.Op), req.Kind, req.Via, req.Actor, t})
			dealAsked.Unlock()
		}
		return Allow(), nil
	}
}

func takeAsks() []dealAsk {
	dealAsked.Lock()
	defer dealAsked.Unlock()
	defer func() { dealAsked.asks = nil }()
	return append([]dealAsk(nil), dealAsked.asks...)
}

func kindVerifier(_ context.Context, tok string) (Principal, error) {
	p := Principal{Actor: "u-" + tok, Scopes: []string{"deals:read", "deals:write"}, Audience: bothAud}
	switch tok {
	case "person":
		p.Kind = KindPerson
	case "agent":
		p.Kind, p.Via = KindAgent, "key-1"
	case "service":
		p.Kind = KindService
	case "unknown": // a verifier that says nothing
	default:
		k, odd := oddKinds[tok]
		if !odd {
			return Principal{}, ErrInvalidToken
		}
		p.Kind = k
	}
	return p, nil
}

// oddKinds are words a verifier may return that are not one of the four kinds: z0 reads each as unknown, never passes it on.
var oddKinds = map[string]Kind{"Person": "Person", "PERSON": "PERSON", "admin": "admin", "padded": "person "}

func (f *authFixture) post(t *testing.T, path, body, tok string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatalf("%s: %d %s", tok, w.Code, w.Body)
	}
}

// A Rule reads the kind of the principal, and the agent behind the write, as Request.Kind and Request.Via; a verifier that says nothing
// is unknown, never a person.
func TestARuleReadsTheKindAndTheAgentOfTheRequest(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	for tok, want := range map[string]dealAsk{
		"person":  {"create", KindPerson, "", "u-person", ""},
		"agent":   {"create", KindAgent, "key-1", "u-agent", ""},
		"service": {"create", KindService, "", "u-service", ""},
		"unknown": {"create", KindUnknown, "", "u-unknown", ""},
	} {
		takeAsks()
		f.post(t, "/deals", `{}`, tok)
		if got := takeAsks(); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %+v, want %+v", tok, got, want)
		}
	}
}

// A request with no Principal (no WithAuth) is unknown.
func TestARequestWithNoPrincipalIsUnknown(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Deal{}})
	takeAsks()
	if c, b := send(t, "POST", ts.URL+"/deals", `{}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	if got := takeAsks(); len(got) != 1 || got[0].Kind != KindUnknown {
		t.Errorf("%+v", got)
	}
}

// MCP over HTTP carries the kind of the token.
func TestMCPCarriesTheKindOfTheToken(t *testing.T) {
	var created bool // the probe that draws the controls asks the rule as well: every ask carries the kind
	for _, k := range mcpCreateAsks(t, "agent") {
		if k.Kind != KindAgent || k.Via != "key-1" {
			t.Errorf("%+v", k)
		}
		created = created || k.Op == "create" && k.Title == "x"
	}
	if !created {
		t.Error("the create was not asked")
	}
}

// mcpCreateAsks creates a deal over MCP with the token and returns what the rule was asked.
func mcpCreateAsks(t *testing.T, tok string) []dealAsk {
	t.Helper()
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, tok)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	takeAsks()
	href := hrefOf(t, cs, "/deals")
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "x"}}); isErr {
		t.Fatal(text)
	}
	return takeAsks()
}

// Filer's hook writes a deal through the Writer: the inner write carries the kind of the outer one, unchanged.
type Filer struct{ Schema }

func (Filer) Fields() []Field { return []Field{String("title").MaxLen(20)} }
func (Filer) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
func (Filer) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		_, err := WriterFrom(ctx).Create("deal", map[string]any{"title": rec["title"]})
		return err
	}
}

func TestAWritersInnerWriteCarriesTheKind(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}, Filer{}})
	for _, tok := range []string{"person", "agent", "service", "unknown"} {
		takeAsks()
		f.post(t, "/filers", `{"title":"w"}`, tok)
		got := takeAsks()
		if len(got) != 1 || got[0].Op != "create" || got[0].Title != "w" || got[0].Actor != "u-"+tok || got[0].Kind != kindOf(tok) {
			t.Errorf("%s: %+v", tok, got)
		}
	}
}

func kindOf(tok string) Kind { p, _ := kindVerifier(context.Background(), tok); return p.Kind }

// apiCall is one request a handler sends through its api, as p when p is set.
type apiCall struct {
	p                  *Principal
	method, path, body string
}

// inAHandler sends the calls through the api of a handler, once, and returns their status codes in order.
func inAHandler(t *testing.T, calls []apiCall) []int {
	t.Helper()
	done := make(chan []int, 1)
	var first atomic.Bool
	h := Handler{Name: "h", Resources: []string{"deal"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
		if !first.CompareAndSwap(false, true) { // the handler's own writes are events too
			return nil
		}
		var codes []int
		for _, c := range calls {
			cx := ctx
			if c.p != nil {
				cx = WithPrincipal(ctx, *c.p)
			}
			req := httptest.NewRequestWithContext(cx, c.method, c.path, strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			codes = append(codes, w.Code)
		}
		done <- codes
		return nil
	}}
	a, err := New([]Interface{Deal{}}, InMemory(), WithHandler(h))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	takeAsks()
	if c, b := send(t, "POST", ts.URL+"/deals", `{"title":"seed"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case codes := <-done:
		return codes
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not finish")
	}
	return nil
}

func dealPost(p *Principal, title string) apiCall {
	return apiCall{p, "POST", "/deals", `{"title":"` + title + `"}`}
}

// A handler's api: a request with WithPrincipal runs as p, its kind lowered to a service at most and never raised (unknown stays
// unknown, and so does a word that is not a kind); one without runs as no one.
func TestAHandlerAPIRunsAsTheWithPrincipalPrincipalAtMostAService(t *testing.T) {
	calls := []apiCall{
		dealPost(&Principal{Actor: "pat", Kind: KindPerson, Via: "bot"}, "p"),
		dealPost(&Principal{Actor: "pat", Kind: KindUnknown}, "u"),
		dealPost(nil, "none"),
	}
	want := map[string]dealAsk{
		"p":    {"create", KindService, "bot", "pat", "p"},
		"u":    {"create", KindUnknown, "", "pat", "u"},
		"none": {"create", KindUnknown, "", "", "none"},
	}
	for w := range oddKinds {
		title := "odd-" + w
		calls = append(calls, dealPost(&Principal{Actor: "pat", Kind: oddKinds[w]}, title))
		want[title] = dealAsk{"create", KindUnknown, "", "pat", title}
	}
	for i, c := range inAHandler(t, calls) {
		if c != 201 {
			t.Fatalf("call %d: %d", i, c)
		}
	}
	asks := map[string]dealAsk{}
	for _, k := range takeAsks() {
		asks[k.Title] = k
	}
	for title, w := range want {
		if asks[title] != w {
			t.Errorf("%s: %+v, want %+v", title, asks[title], w)
		}
	}
}

// The Scopes and CheckScopes of WithPrincipal reach the handler's api: a read-only principal reads and cannot write, one with the create
// scope creates, and none of them gets more than it holds.
func TestAHandlerAPIChecksTheScopesOfWithPrincipal(t *testing.T) {
	read := &Principal{Actor: "pat", Scopes: []string{"deals:read"}, CheckScopes: true}
	write := &Principal{Actor: "pat", Scopes: []string{"deals:create"}, CheckScopes: true}
	none := &Principal{Actor: "pat", CheckScopes: true}
	unchecked := &Principal{Actor: "pat"}
	get := func(p *Principal) apiCall { return apiCall{p, "GET", "/deals", ""} }
	calls := []apiCall{get(read), dealPost(read, "r"), dealPost(write, "w"), get(none), dealPost(none, "n"), dealPost(unchecked, "c")}
	want := []int{200, 403, 201, 403, 403, 201}
	for i, c := range inAHandler(t, calls) {
		if c != want[i] {
			t.Errorf("call %d: %d, want %d", i, c, want[i])
		}
	}
}

// A word that is not one of the four kinds is unknown on every route a principal takes: REST, /batch, MCP over HTTP and stdio.
func TestAWordThatIsNotAKindIsUnknown(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	a := authConfig{resource: authRes, verify: kindVerifier}
	for tok := range oddKinds {
		takeAsks()
		f.post(t, "/deals", `{}`, tok)
		if w := f.send(t, "/batch", `{"operations":[{"resource":"deals","op":"create","body":{}}]}`, bearerOf(tok)...); w.Code != 200 {
			t.Fatalf("%s: /batch %d %s", tok, w.Code, w.Body)
		}
		asks := takeAsks()
		if len(asks) != 2 {
			t.Errorf("%s: %+v", tok, asks)
		}
		for _, k := range append(asks, mcpCreateAsks(t, tok)...) {
			if k.Kind != KindUnknown {
				t.Errorf("%s: %+v", tok, k)
			}
		}
		if p, err := a.stdio(context.Background(), tok); err != nil || p.Kind != KindUnknown {
			t.Errorf("%s over stdio: %q %v", tok, p.Kind, err)
		}
	}
}

// The public ServeHTTP reads no WithPrincipal: the request runs with no actor and no kind.
func TestWithPrincipalIsIgnoredByServeHTTP(t *testing.T) {
	a, err := New([]Interface{Deal{}}, InMemory())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ctx := WithPrincipal(context.Background(), Principal{Actor: "pat", Kind: KindPerson})
	req := httptest.NewRequestWithContext(ctx, "POST", "/deals", strings.NewReader(`{}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	takeAsks()
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	var o struct {
		CreatedBy string `json:"created_by"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if got := takeAsks(); w.Code != 201 || o.CreatedBy != "" || len(got) != 1 || got[0].Kind != KindUnknown || got[0].Actor != "" {
		t.Errorf("%d %s %+v", w.Code, w.Body, got)
	}
}

// z0 mcp over stdio: the principal of Z0_TOKEN is an agent at most.
func TestStdioNarrowsAPersonToAnAgent(t *testing.T) {
	a := authConfig{resource: authRes, verify: kindVerifier}
	for tok, want := range map[string]Kind{"person": KindAgent, "agent": KindAgent, "service": KindService, "unknown": KindUnknown} {
		p, err := a.stdio(context.Background(), tok)
		if err != nil || p.Kind != want {
			t.Errorf("%s: %v %v", tok, p.Kind, err)
		}
	}
}

// A kind never rises: narrowing is a minimum, with unknown the lowest, and the zero Principal is unknown.
func TestAKindNeverRises(t *testing.T) {
	ks := []Kind{KindPerson, KindAgent, KindService, KindUnknown}
	for i, k := range ks {
		for j, c := range ks {
			if got, want := model.NarrowKind(k, c), ks[max(i, j)]; got != want {
				t.Errorf("%q narrowed to %q: %q", k, c, got)
			}
		}
	}
	if (Principal{}).Kind != KindUnknown {
		t.Error("the zero Principal is not unknown")
	}
	// the words are wire values: the key column, the claim of oidc and the body of a mint
	if KindPerson != "person" || KindAgent != "agent" || KindService != "service" || KindUnknown != "" {
		t.Errorf("the kind words changed: %q %q %q %q", KindPerson, KindAgent, KindService, KindUnknown)
	}
}
