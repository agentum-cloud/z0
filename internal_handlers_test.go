// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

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

// WithAuthority(As(p)) sends a request through the api of a handler as p alone: no Internal, no Handler, p's own kind with no narrowing
// (18.4a: WithPrincipal narrowed it to a service); with no authority the request is the handler's own, marked.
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
// does not act: the request is the handler's own, no actor and the kind unknown (18.4a A2, A10: the actor was kept, narrowed to a service).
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
// visible to the rules, and its scopes are not checked: the api acts as a service of that actor, with no token (18.1, one identity value).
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
