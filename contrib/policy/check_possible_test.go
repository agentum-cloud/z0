// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy/internal/fixture"
)

// The system request is a request z0 sends (a handler's write-back through its api, the stdio mcp command with no actor): kind system, no
// actor, no token, not anonymous. A search that walks the whole grid is a proof, so the grid must hold it, or a change only the system sees
// reads pass or narrows.

func TestCheckWidenASystemOnlyWideningIsAWidening(t *testing.T) {
	get := func(extra string) string { return `{"action":{"eq":"get"}` + extra + `}` }
	cases := map[string]struct{ draft, active string }{
		"an allow row for every actor becomes one for the system": {
			docW(rowL("a", get(`,"kind":{"eq":"system"}`), "allow")),
			docW(rowL("a", get(`,"present":{"eq":true}`), "allow")),
		},
		"a deny of the system is narrowed to the system with an actor": {
			docW(rowL("a", get(""), "allow"), rowL("d", `{"kind":{"eq":"system"},"present":{"eq":true}}`, "deny")),
			docW(rowL("a", get(""), "allow"), rowL("d", `{"kind":{"eq":"system"}}`, "deny")),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := widensWith(t, c.draft, c.active)
			if f.Witness["kind"] != "system" || f.Witness["actor"] != nil && f.Witness["actor"] != "" {
				t.Fatalf("the witness is the system request: %v", f.Witness)
			}
		})
	}
}

// The classes the search refuses are requests z0 never sends.
func TestPossibleRefusesOnlyWhatZ0NeverSends(t *testing.T) {
	never := map[string]wit{
		"the system with an actor":              {action: "get", kind: "system", actor: "u1", writers: 1},
		"a visitor with a kind":                 {action: "get", kind: "person", anonymous: true, writers: 1},
		"the system as a visitor":               {action: "get", kind: "system", anonymous: true, writers: 1},
		"a person with no actor":                {action: "get", kind: "person", writers: 1},
		"an agent behind no actor and no token": {action: "get", via: "bot", writers: 1},
		"a person's token held by no actor":     {action: "get", kind: "person", tokenOnly: true, writers: 1},
		"the system holding a token":            {action: "get", kind: "system", tokenOnly: true, writers: 1},
		"a visitor holding a token":             {action: "get", anonymous: true, tokenOnly: true, writers: 1},
		"an actor's token held by no actor":     {action: "get", kind: "service", actor: "u1", tokenOnly: true, writers: 1},
		"an actor that is a visitor":            {action: "get", kind: "person", actor: "u1", anonymous: true, writers: 1},
		"no action":                             {writers: 1},
		"a field changed by a delete":           {action: "delete", kind: "person", actor: "u1", changed: []string{"note"}, writers: 1},
	}
	for name, w := range never {
		if w.possible() {
			t.Errorf("%s is a request z0 never sends, and the search tries it", name)
		}
	}
}

// requests z0 sends, by door: each is read from the rule of a real app, so the grid's model of it is the one the engine builds.
type sent struct {
	req z0.Request
	cr  Credential
}

var (
	sentMu sync.Mutex
	sentBy = map[string]sent{}
)

func sentRule(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
	return z0.Allow(), nil
}

func doorVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: "u-" + tok, Kind: z0.KindPerson, Audience: []string{itemAud},
		Scopes: []string{"items:read", "items:create", "items:update", "items:delete", "items:submit"}, CheckScopes: true}
	switch tok {
	case "person":
	case "agent":
		p.Kind = z0.KindAgent
	case "service":
		p.Kind = z0.KindService
	case "nokind": // a verifier that says nothing
		p.Kind = z0.KindUnknown
	case "delegated": // a person through an agent
		p.Via = "bot"
	case "system": // a verifier that gives the kind of the system: z0 lowers it
		p.Kind = z0.KindSystem
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// doorCases are the requests TestPossibleAdmitsEveryRequestZ0Sends plays, each under its name.
var doorCases = []string{"token person", "token agent", "token service", "token nokind", "token delegated", "token system", "visitor", "no sign-in", "system",
	"handler actor", "handler principal", "empty principal", "empty principal via", "empty principal none"}

// requestSiteCases are the cases of doorCases that play each place of testdata/request_sites.txt that builds an authenticated request: the REST
// door, the batch, the HTTP and the stdio mcp door and the inner write of a Hook all reach z0 through the one builder `request`, so every case
// of a token or a visitor stands for them; the handler's write-back and the outbox handler's api are the `handlerAPI` cases; the start probe sends none.
var requestSiteCases = map[string][]string{
	"internal/engine/policy.go:request": {"token person", "token agent", "token service", "token nokind", "token delegated", "token system", "visitor", "no sign-in"},
	"app.go:handlerAPI":                 {"system", "handler actor", "handler principal", "empty principal", "empty principal via", "empty principal none"},
}

func TestPossibleAdmitsEveryRequestZ0Sends(t *testing.T) {
	// a create names its class in its label; the one list is the visitor's
	fixture.Set(func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		name, _ := req.New["label"].(string)
		if req.Op == z0.OpList {
			name = "visitor"
		}
		if name != "" {
			sentMu.Lock()
			sentBy[name] = sent{req, CredentialFrom(ctx)}
			sentMu.Unlock()
		}
		return z0.Allow(), nil
	})
	t.Cleanup(func() { fixture.Set(sentRule) })
	sentMu.Lock()
	clear(sentBy)
	sentMu.Unlock()

	// the handler plays one write-back per class, each asked under its own name
	steps := []struct {
		name string
		ctx  func(context.Context) context.Context
	}{
		{"system", func(c context.Context) context.Context { return c }},
		{"handler actor", func(c context.Context) context.Context { return z0.WithActor(c, "ann") }},
		{"handler principal", func(c context.Context) context.Context {
			return z0.WithPrincipal(c, z0.Principal{Actor: "ann", Via: "bot", Kind: z0.KindPerson, Scopes: []string{"items:create"}})
		}},
		// a Principal with an empty Actor is a token held by no actor: Kind service (a person is lowered to it), and an agent behind it
		{"empty principal", func(c context.Context) context.Context {
			return z0.WithPrincipal(c, z0.Principal{Kind: z0.KindPerson, Scopes: []string{"items:create"}})
		}},
		{"empty principal via", func(c context.Context) context.Context {
			return z0.WithPrincipal(c, z0.Principal{Via: "bot", Kind: z0.KindService, Scopes: []string{"items:create"}})
		}},
		{"empty principal none", func(c context.Context) context.Context { return z0.WithPrincipal(c, z0.Principal{}) }},
	}
	var first atomic.Bool
	done := make(chan struct{})
	h := z0.Handler{Name: "doors", Resources: []string{"item"}, Func: func(ctx context.Context, api http.Handler, _ z0.Event) error {
		if !first.CompareAndSwap(false, true) {
			return nil
		}
		for _, s := range steps {
			req := httptest.NewRequestWithContext(s.ctx(ctx), "POST", "/items", strings.NewReader(`{"label":"`+s.name+`"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			if w.Code != 201 {
				t.Errorf("%s: write-back answered %d", s.name, w.Code)
			}
		}
		close(done)
		return nil
	}}
	app, err := z0.New([]z0.Interface{fixture.Item{}}, z0.InMemory(), z0.WithAuth(itemAud, doorVerify, "https://idp.test"), z0.WithAnonymous(), z0.WithHandler(h))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	call := func(base, name, method, path, tok string) {
		t.Helper()
		r, _ := http.NewRequest(method, base+path, strings.NewReader(`{"label":"`+name+`"}`))
		r.Header.Set("Content-Type", "application/json")
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			t.Fatalf("%s: %s %s answered %d", name, method, path, resp.StatusCode)
		}
	}
	// the doors of HTTP: a token of every kind, a delegation, a visitor; the first create also starts the handler
	for _, tok := range []string{"agent", "service", "nokind", "delegated", "system"} {
		call(srv.URL, "token "+tok, "POST", "/items", tok)
	}
	call(srv.URL, "visitor", "GET", "/items", "")
	call(srv.URL, "token person", "POST", "/items", "person")
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the handler did not finish")
	}
	// no sign-in: an app with no WithAuth
	open, err := z0.New([]z0.Interface{fixture.Item{}}, z0.InMemory())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(open.Close)
	osrv := httptest.NewServer(open)
	t.Cleanup(osrv.Close)
	call(osrv.URL, "no sign-in", "POST", "/items", "")

	sentMu.Lock()
	defer sentMu.Unlock()
	for _, name := range doorCases {
		s, ok := sentBy[name]
		if !ok {
			t.Errorf("%s: no request reached the rule", name)
			continue
		}
		w := witnessOf(s.req, s.cr)
		if !w.possible() {
			t.Errorf("%s: z0 sends %+v and the search refuses it", name, s.req)
		}
		// the witness stands for the request: the facts a row reads are the same
		got, real := w.facts(Resource{}), factsOf(s.req, Resource{}, s.cr)
		got.at, real.at = time.Time{}, time.Time{}
		if !reflect.DeepEqual(got, real) {
			t.Errorf("%s: the grid's request reads %+v, z0's %+v", name, got, real)
		}
	}
	if s := sentBy["system"]; s.req.Kind != z0.KindSystem || s.req.Actor != "" || s.req.Via != "" || s.req.Anonymous || s.cr.Held {
		t.Errorf("the system request is not what the grid models: %+v %+v", s.req, s.cr)
	}
	if s := sentBy["token system"]; s.req.Kind == z0.KindSystem {
		t.Errorf("a token's kind system reached the rule: %+v", s.req)
	}
}

// witnessOf is the grid's candidate for a request: the one a search would build, spelled as the search spells it (an actor with no kind
// holds the kind unknown).
func witnessOf(req z0.Request, cr Credential) *wit {
	w := &wit{action: cmp.Or(req.Move, string(req.Op)), kind: string(req.Kind), actor: req.Actor, via: req.Via, anonymous: req.Anonymous, internal: req.Internal, handler: req.Handler, at: fixedAt,
		rec: map[string]any{}, exs: map[string]bool{}, writers: 1}
	if req.Actor != "" {
		w.kind, w.token, w.scopes, w.noToken = cmp.Or(w.kind, "unknown"), cr.Kind, slices.Clone(cr.Scopes), !cr.Held
	} else if cr.Held { // a token held by no actor
		w.token, w.scopes, w.tokenOnly = cr.Kind, slices.Clone(cr.Scopes), true
	}
	return w
}

// An actor that holds no token (a handler's write-back under WithActor, Z0_ACTOR over stdio) has NULL scopes, as a visitor does: a deny row
// that fires only on NULL scopes and a present actor is the one thing standing between it and the rows that admit it.
func TestCheckWidenAnActorWithNoTokenIsARequest(t *testing.T) {
	cs := strings.Replace(colsW, `{"key":"via","title":"Via","source":"$actor","field":"via"},`, `{"key":"scopes2","title":"Scopes","source":"$request","field":"scopes"},`, 1)
	doc := func(rows ...string) string {
		return lintDoc(tbl("orders", "order", cs, "["+strings.Join(rows, ",")+"]"))
	}
	allow := rowL("a", `{"action":{"eq":"get"}}`, "allow")
	// for a request with a token the two cells contradict each other: only a NULL set fires the deny
	deny := rowL("d", `{"present":{"eq":true},"scopes":{"has":"orders:read"},"scopes2":{"lacks":"orders:read"}}`, "deny")
	f := widensWith(t, doc(allow), doc(allow, deny))
	if f.Witness["no_token"] != true || f.Witness["actor"] == nil {
		t.Fatalf("the witness is an actor with no token: %v", f.Witness)
	}
	passes(t, doc(allow, deny), doc(allow, deny))
}

// A token held by no actor (WithPrincipal given an empty Actor: kind service or unknown, its scopes and its agent) is a request z0 sends,
// though a Principal's Actor is documented never empty: the handler's api does not check it. A deny row that fires only for it, once taken
// out, is a widening the search must see.
func TestCheckWidenATokenHeldByNoActorIsARequest(t *testing.T) {
	cs := strings.Replace(colsW, `{"key":"via","title":"Via","source":"$actor","field":"via"},`, `{"key":"scopes2","title":"Scopes","source":"$request","field":"scopes"},`, 1)
	doc := func(rows ...string) string {
		return lintDoc(tbl("orders", "order", cs, "["+strings.Join(rows, ",")+"]"))
	}
	allow := rowL("a", `{"action":{"eq":"get"}}`, "allow")
	deny := rowL("d", `{"kind":{"eq":"service"},"present":{"eq":false},"scopes":{"has":"orders:read"}}`, "deny")
	f := widensWith(t, doc(allow), doc(allow, deny))
	if f.Witness["token_without_actor"] != true || f.Witness["kind"] != "service" || f.Witness["actor"] != nil && f.Witness["actor"] != "" {
		t.Fatalf("the witness is a token held by no actor: %v", f.Witness)
	}
	passes(t, doc(allow, deny), doc(allow, deny))
}
