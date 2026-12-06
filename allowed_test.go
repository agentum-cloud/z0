// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A Verdict is judged by a rule with the floor of a real policy: only a person, an agent or a service with an actor may do anything, and an
// agent may not delete. The rule keeps what it was asked.
type Verdict struct{ Schema }

func (Verdict) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }

type verdictAsk struct {
	Req Request
	P   Principal
	Has bool
}

// what a rule meets in the context of a question: kept by a body of "keep" (the context) and "write" (what a Writer and a Reader answer)
var kept struct {
	sync.Mutex
	ctx                context.Context
	writerErr, readErr error
}

var verdictLog struct {
	sync.Mutex
	asks []verdictAsk
}

func verdictAsks() []verdictAsk {
	verdictLog.Lock()
	defer verdictLog.Unlock()
	defer func() { verdictLog.asks = nil }()
	return verdictLog.asks
}

// verdictRows are Verdict's floor (S24): an agent never deletes; a person, an agent or a service with an actor may do the rest.
const verdictRows = `[{"key":"agent-no-delete","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"agent"}]},"then":{"effect":"deny"}},` +
	`{"key":"floor","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$request.kind","in":["person","agent","service"]}]},"then":{"effect":"allow"}}]`

// verdictSpy records what Verdict's table is asked and the principal of its context, and what that context offers: kept by a body of
// "keep" (the context) and "write" (what a Writer and a Reader answer). verdictRows answer (S24 ruling 1).
func verdictSpy(ctx context.Context, req Request) {
	p, has := PrincipalFrom(ctx)
	verdictLog.Lock()
	verdictLog.asks = append(verdictLog.asks, verdictAsk{req, p, has})
	verdictLog.Unlock()
	switch req.New["body"] {
	case "keep":
		kept.Lock()
		kept.ctx = ctx
		kept.Unlock()
	case "write":
		_, werr := WriterFrom(ctx).Create("verdict", map[string]any{"body": "injected"})
		_, rerr := ReaderFrom(ctx).List("verdict", 1)
		kept.Lock()
		kept.writerErr, kept.readErr = werr, rerr
		kept.Unlock()
	}
}

// onVerdictRule serves Verdict by the Go rule verdictRule, and Portal by one that lets any actor in, for the tests of the Go Rule API (a
// rule's error, panic, InsufficientScope, a rule that reads and asks, Outer), which S32 deletes with it.
var onVerdictRule = WithRules(func(resource string) Rule {
	switch resource {
	case "verdict":
		return verdictRule()
	case "portal":
		return func(_ context.Context, _ Reader, req Request) (Decision, error) {
			if req.Actor == "" {
				return Deny(), nil
			}
			return Allow(), nil
		}
	}
	return nil
})

func verdictRule() Rule {
	return func(ctx context.Context, rd Reader, req Request) (Decision, error) {
		switch body, _ := req.New["body"].(string); {
		case body == "outer": // a rule that refuses a question made inside the chain of another write
			if req.Outer != nil {
				return Deny(), nil
			}
		case body == "reask": // a rule that reads and then asks, as a policy that judges a second principal does
			if _, err := rd.List("verdict", 1); err != nil {
				return Deny(), err
			}
			if Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}, Principal{Actor: "ann", Kind: KindPerson}) != nil {
				return Deny(), nil
			}
		case body == "read": // a rule that reads through its Reader, as a rule of a policy does
			if _, err := rd.List("verdict", 1); err != nil {
				return Deny(), err
			}
		case body == "boom":
			return Deny(), errors.New("SECRET-RULE-TEXT row 42")
		case body == "panic":
			panic("SECRET-PANIC-TEXT")
		case body == "step-up":
			return Deny(), InsufficientScope("verdicts:more")
		case req.Actor == "" || req.Kind != KindPerson && req.Kind != KindAgent && req.Kind != KindService:
			return Deny(), nil
		case req.Op == OpDelete && req.Kind == KindAgent:
			return Deny(), nil
		}
		return Allow(), nil
	}
}

// A Portal is a resource whose hook asks about a Verdict for a second principal, as a flow step would.
type Portal struct{ Schema }

func (Portal) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// portalRows let any actor do anything.
const portalRows = `[{"key":"an-actor","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow"}}]`

var portalAnswers struct {
	sync.Mutex
	got map[string]error
	ctx context.Context
}

func (Portal) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		title, _ := rec["title"].(string)
		var p Principal
		switch title {
		case "ann", "read": // a person who holds no scope of the outer token
			p = Principal{Actor: "ann", Kind: KindPerson}
		case "system":
			p = Principal{Actor: "ann", Kind: Kind("system")}
		case "nest": // a write of the hook, whose own hook asks inside the chain
			_, err := WriterFrom(ctx).Create("portal", map[string]any{"title": "inner"})
			return err
		case "inner":
			err := Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "outer"}}, Principal{Actor: "ann", Kind: KindPerson})
			portalAnswers.Lock()
			portalAnswers.got["inner"] = err
			portalAnswers.Unlock()
			return nil
		case "par": // several questions at once, each through a rule that reads, while the hook reads too
			var wg sync.WaitGroup
			var failed atomic.Int32
			for range 4 {
				wg.Go(func() {
					if Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "read"}}, Principal{Actor: "ann", Kind: KindPerson}) != nil {
						failed.Add(1)
					}
					if _, err := ReaderFrom(ctx).List("verdict", 1); err != nil {
						failed.Add(1)
					}
				})
			}
			wg.Wait()
			if failed.Load() != 0 {
				return errors.New("a question failed")
			}
			return nil
		case "writer": // a rule that tries to write through the hook's Writer
			p = Principal{Actor: "ann", Kind: KindPerson}
		default:
			return nil
		}
		body := map[string]any{"body": map[string]string{"writer": "write", "read": "read"}[title]}
		if title == "ann" || title == "system" {
			body["body"] = "x"
		}
		err := Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: body}, p)
		portalAnswers.Lock()
		portalAnswers.got[title], portalAnswers.ctx = err, ctx
		portalAnswers.Unlock()
		return err
	}
}

func verdictPrincipal(tok string) (Principal, error) {
	p := Principal{Actor: "u-" + tok, Scopes: []string{"portals:create"}, Audience: bothAud, Claims: map[string]any{"token_kind": tok}, CheckScopes: tok == "scoped"}
	switch tok {
	case "person":
		p.Kind = KindPerson
	case "agent", "scoped": // scoped is an agent whose token is checked against the names of the schema
		p.Kind = KindAgent
	case "service":
		p.Kind = KindService
	case "delegated":
		p.Kind, p.Via = KindPerson, "bot"
	case "unknown":
	case "system":
		p.Kind = Kind("system")
	default:
		return Principal{}, ErrInvalidToken
	}
	return p, nil
}

func verdictVerifier(_ context.Context, tok string) (Principal, error) { return verdictPrincipal(tok) }

// The answer of Allowed is the answer of the real request of the same principal, whatever its shape, and the rule is asked the same request
// with the same principal: the one builder, no second path.
func TestAllowedAnswersAsTheRealRequestWould(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	for _, tok := range []string{"person", "agent", "service", "delegated", "unknown", "system", "scoped"} {
		for _, op := range []Op{OpCreate, OpDelete} {
			p, _ := verdictPrincipal(tok)
			verdictAsks()
			var real int
			id, tag := "00000000-0000-4000-8000-000000000001", ""
			call := func(as, method, path, body, match string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer " + as}, "Content-Type": {"application/json"}}
				if match != "" {
					req.Header.Set("If-Match", match)
				}
				w := httptest.NewRecorder()
				f.app.ServeHTTP(w, req)
				return w
			}
			if op == OpDelete { // a stored record to delete, made by a person
				w := call("person", "POST", "/verdicts", `{"body":"x"}`, "")
				var rec struct{ ID string }
				_ = json.Unmarshal(w.Body.Bytes(), &rec)
				id, tag = rec.ID, w.Header().Get("ETag")
			}
			rq := Request{Resource: "verdict", Op: op, ID: "x"}
			if op == OpCreate {
				rq.New = map[string]any{"body": "x"}
			} else {
				rq.Old = map[string]any{"body": "x", "id": id}
			}
			verdictAsks()                                   // forget the asks of the record made above
			err := Allowed(f.app.carry(t.Context()), rq, p) // asked first: once deleted, the record is not found
			ours := verdictAsks()
			if op == OpCreate {
				real = call(tok, "POST", "/verdicts", `{"body":"x"}`, "").Code
			} else {
				real = call(tok, "DELETE", "/verdicts/"+id, "", tag).Code
			}
			realAsks := verdictAsks()
			if real == 204 && !errors.Is(Allowed(f.app.carry(t.Context()), rq, p), ErrForbidden) {
				t.Errorf("%s: a deleted record can still be asked about", tok)
			}
			verdictAsks()
			if refused := real == 403 || real == 404; refused != errors.Is(err, ErrForbidden) || real != 201 && real != 204 && !refused {
				t.Errorf("%s %s: the real request answered %d, Allowed %v", tok, op, real, err)
			}
			if len(ours) == 0 {
				t.Fatalf("%s %s: the rule was not asked", tok, op)
			}
			if len(realAsks) == 0 {
				continue // a delete of an absent id never reaches the rule: nothing to compare
			}
			a, b := realAsks[0], ours[0]
			if a.Req.Kind != b.Req.Kind || a.Req.Actor != b.Req.Actor || a.Req.Via != b.Req.Via || a.Req.Anonymous != b.Req.Anonymous || a.Req.Op != b.Req.Op ||
				a.Req.Resource != b.Req.Resource || !reflect.DeepEqual(a.P.Scopes, b.P.Scopes) || !reflect.DeepEqual(a.P.Claims, b.P.Claims) ||
				!reflect.DeepEqual(a.P.Audience, b.P.Audience) || a.Has != b.Has {
				t.Errorf("%s %s: the rule met %+v by the API and %+v by Allowed", tok, op, a, b)
			}
		}
	}
}

// The floor: a kind no token has, an unknown one, an empty actor and an invalid one are refused; a kind wider than the principal's cannot be
// claimed in the request, and an actor named in it is not the principal.
func TestAllowedKeepsTheFloorAndNeverWidens(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	ctx := f.app.carry(t.Context())
	ask := Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}
	for name, p := range map[string]Principal{
		"system":        {Actor: "a", Kind: Kind("system")},
		"unknown":       {Actor: "a"},
		"a made-up one": {Actor: "a", Kind: "admin"},
		"empty actor":   {Kind: KindPerson},
		"nul in actor":  {Actor: "a\x00", Kind: KindPerson},
		"bad utf8":      {Actor: "a\xff", Kind: KindPerson},
		"bad via":       {Actor: "a", Via: "b\x00", Kind: KindPerson},
	} {
		if err := Allowed(ctx, ask, p); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
	verdictAsks()
	wide := ask
	wide.Kind, wide.Actor, wide.Via, wide.Anonymous = KindPerson, "root", "other", true
	if err := Allowed(ctx, wide, Principal{Actor: "a", Kind: KindAgent}); err != nil {
		t.Fatalf("an agent creating a verdict: %v", err)
	}
	if got := verdictAsks()[0].Req; got.Kind != KindAgent || got.Actor != "a" || got.Via != "" || got.Anonymous {
		t.Errorf("the rule met %+v, want the kind, the actor and the agent of the principal", got)
	}
	// closed: a context with no app, an unknown resource, a resource with no rule
	if err := Allowed(context.Background(), ask, Principal{Actor: "a", Kind: KindPerson}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no app: %v", err)
	}
	if err := Allowed(ctx, Request{Resource: "nothing", Op: OpGet}, Principal{Actor: "a", Kind: KindPerson}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no such resource: %v", err)
	}
	// the context the caller holds carries no principal after the call, and the answer is all it returns
	if _, ok := PrincipalFrom(ctx); ok {
		t.Error("the caller's context carries a principal")
	}
}

// A refusal says no more than the real request's: no rule text, no panic text, no row; a scope step-up keeps its scopes.
func TestAllowedRefusalHoldsNoRuleText(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}}, onVerdictRule)
	ctx := f.app.carry(t.Context())
	p := Principal{Actor: "a", Kind: KindPerson}
	for _, body := range []string{"boom", "panic"} {
		err := Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": body}}, p)
		if !errors.Is(err, ErrForbidden) || strings.Contains(err.Error(), "SECRET") || errors.Unwrap(err) != nil {
			t.Errorf("%s: %q", body, err)
		}
	}
	err := Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "step-up"}}, p)
	if ref, ok := errors.AsType[*model.Refusal](err); !ok || !reflect.DeepEqual(ref.Scopes, []string{"verdicts:more"}) {
		t.Errorf("step-up: %v", err)
	}
}

// Inside a Hook it answers about a second principal; the outer request's own token (and its scope check) is not the second principal's, and
// the question asked after the hook has returned is refused.
func TestAllowedInsideAHook(t *testing.T) {
	portalAnswers.got = map[string]error{}
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	post := func(title, tok string) int {
		req := httptest.NewRequest("POST", "/portals", strings.NewReader(`{"title":"`+title+`"}`))
		req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer " + tok}, "Content-Type": {"application/json"}}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		return w.Code
	}
	// the outer token is an agent whose scope check would refuse a verdict (it holds only portals:create)
	if c := post("ann", "scoped"); c != 201 {
		t.Errorf("a hook that asks for a person: %d, want 201 (the outer token's scopes are not ann's)", c)
	}
	// a rule asked inside the hook gets no Writer and no Reader of it: it cannot write as the hook's actor
	if c := post("writer", "scoped"); c != 201 {
		t.Errorf("a hook that asks with a rule that writes: %d", c)
	}
	kept.Lock()
	if !errors.Is(kept.writerErr, ErrNoWriter) || !errors.Is(kept.readErr, model.ErrNoReader) {
		t.Errorf("the rule of a question met a Writer (%v) or a Reader (%v)", kept.writerErr, kept.readErr)
	}
	kept.Unlock()
	if c := post("system", "scoped"); c != 422 {
		t.Errorf("a hook that asks for the system: %d, want 422", c)
	}
	portalAnswers.Lock()
	defer portalAnswers.Unlock()
	if portalAnswers.got["ann"] != nil || !errors.Is(portalAnswers.got["system"], ErrForbidden) {
		t.Errorf("answers %v", portalAnswers.got)
	}
	if err := Allowed(portalAnswers.ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}, Principal{Actor: "a", Kind: KindPerson}); err == nil {
		t.Error("a question asked with the context of a hook that has returned was answered yes")
	}
}

// A Handler of the app asks as well, outside any request.
func TestAllowedInAHandler(t *testing.T) {
	got := make(chan error, 1)
	h := Handler{Name: "asker", Resources: []string{"portal"}, Func: func(ctx context.Context, _ http.Handler, _ Event) error {
		select {
		case got <- Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}, Principal{Actor: "ann", Kind: KindPerson}):
		default:
		}
		return nil
	}}
	a, err := New([]Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), InMemory(), WithHandler(h))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if c, b := asUser(a, "ann", "POST", "/portals", `{"title":"t"}`); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("the handler's question: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the handler did not run")
	}
}

// portalServer serves Verdict and Portal on a scratch PostgreSQL.
func portalServer(t *testing.T) (http.Handler, *pgxpool.Pool) {
	t.Helper()
	portalAnswers.got = map[string]error{}
	schemas := []Interface{Verdict{}, Portal{}}
	pool, err := pgxpool.New(t.Context(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(t.Context(), seededDDL(t, schemas)); err != nil {
		t.Fatal(err)
	}
	a, err := New(schemas, append(allowAllSeed(schemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, pool
}

func createPortal(h http.Handler, title string) int {
	req := httptest.NewRequest("POST", "/portals", strings.NewReader(`{"title":"`+title+`"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "u", Kind: KindPerson}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code
}

// On PostgreSQL a Hook that asks about 1,000 requests at once, each inside its SERIALIZABLE transaction, writes nothing (no verdict row) and
// fails none; pg_locks is sampled DURING each run: the question takes no lock beyond what the plain create takes (no waiting lock, no
// relation lock stronger than a write's, no tuple or advisory lock), and the time with and without it is logged.
func TestAllowedInAHookWritesNothingOnPostgres(t *testing.T) {
	h, pool := portalServer(t)
	var bad atomic.Int32
	run := func(title string) (d time.Duration, strong, waiting, siread, samples int) {
		stop := make(chan struct{})
		sampled := make(chan struct{})
		conn, err := pgx.Connect(t.Context(), pool.Config().ConnString()) // its own connection: the pool is busy with the creates
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(context.Background()) }()
		go func() { // the other backends' locks, every few milliseconds
			defer close(sampled)
			for {
				var s, w, r int
				err := conn.QueryRow(t.Context(), `select
				  count(*) filter (where locktype in ('relation','tuple','advisory') and mode not in ('AccessShareLock','RowShareLock','RowExclusiveLock','SIReadLock')),
				  count(*) filter (where not granted),
				  count(*) filter (where mode = 'SIReadLock')
				  from pg_locks l join pg_database d on d.oid = l.database where d.datname = current_database() and l.pid <> pg_backend_pid()`).Scan(&s, &w, &r)
				if err != nil {
					t.Errorf("the lock sample: %v", err)
					return
				}
				strong, waiting, siread = max(strong, s), max(waiting, w), max(siread, r)
				samples++
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
				}
			}
		}()
		start := time.Now()
		var wg sync.WaitGroup
		for range 1000 {
			wg.Go(func() {
				if createPortal(h, title) != 201 {
					bad.Add(1)
				}
			})
		}
		wg.Wait()
		d = time.Since(start)
		close(stop)
		<-sampled
		return d, strong, waiting, siread, samples
	}
	d0, strong0, wait0, sir0, n0 := run("plain")
	d1, strong1, wait1, sir1, n1 := run("read")
	if bad.Load() != 0 {
		t.Fatalf("%d of 2000 creates failed", bad.Load())
	}
	var verdicts, portals int
	if err := pool.QueryRow(t.Context(), `select (select count(*) from verdicts), (select count(*) from portals)`).Scan(&verdicts, &portals); err != nil {
		t.Fatal(err)
	}
	if verdicts != 0 || portals != 2000 {
		t.Errorf("verdicts %d (want 0), portals %d (want 2000): the question wrote", verdicts, portals)
	}
	if strong1 > strong0 || strong1 > 0 {
		t.Errorf("the question held a lock stronger than a write's: %d, without it %d", strong1, strong0)
	}
	t.Logf("1000 concurrent creates without the question %v, with it %v; strong locks %d/%d, waiting %d/%d, SIRead %d/%d (without/with), %d/%d samples",
		d0, d1, strong0, strong1, wait0, wait1, sir0, sir1, n0, n1)
}

// A Hook that asks from several goroutines at once, through a rule that reads, shares the one connection of its transaction: the questions
// and the hook's own reads go one at a time (run under -race: no data race, no "conn busy").
func TestAllowedFromSeveralGoroutinesOfAHook(t *testing.T) {
	h, _ := portalServer(t)
	var wg sync.WaitGroup
	var bad atomic.Int32
	for range 20 {
		wg.Go(func() {
			if createPortal(h, "par") != 201 {
				bad.Add(1)
			}
		})
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Errorf("%d of 20 creates failed", bad.Load())
	}
}

// The MCP door, which reaches the API in this process, refuses the context of a question as well.
func TestTheContextOfAQuestionDoesNotActThroughMCP(t *testing.T) {
	a, err := New([]Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err := Allowed(a.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "keep"}}, Principal{Actor: "ceo", Kind: KindPerson}); err != nil {
		t.Fatal(err)
	}
	kept.Lock()
	k := kept.ctx
	kept.Unlock()
	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run","arguments":{"href":"","control":"batch","input":{"operations":[{"resource":"verdicts","op":"create","body":{"body":"x"}}]}}}}`
	post := func(ctx context.Context) string {
		req := httptest.NewRequestWithContext(ctx, "POST", "/mcp", strings.NewReader(rpc))
		req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		return w.Body.String()
	}
	if got := post(model.WithActor(t.Context(), model.Actor{ID: "ceo", Kind: KindPerson})); !strings.Contains(got, `201`) {
		t.Fatalf("the probe does not reach the API through /mcp with an ordinary context: %s", got)
	}
	if got := post(k); strings.Contains(got, `"status":201`) || !strings.Contains(got, `403`) {
		t.Errorf("a request from the context of a question through /mcp: %s", got)
	}
}

// A rule that keeps the context of a question cannot make a request from it as the principal of the question: not through ServeHTTP of an
// app with no authentication, which would trust the actor of the context, and not through the api of a handler.
func TestTheContextOfAQuestionNeverActs(t *testing.T) {
	var apiCode atomic.Int32
	h := Handler{Name: "acts", Resources: []string{"portal"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
		kept.Lock()
		k := kept.ctx
		kept.Unlock()
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequestWithContext(k, "POST", "/verdicts", strings.NewReader(`{"body":"x"}`)))
		apiCode.Store(int32(w.Code))
		return nil
	}}
	a, err := New([]Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), InMemory(), WithHandler(h))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ceo := Principal{Actor: "ceo", Kind: KindPerson}
	if err := Allowed(a.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "keep"}}, ceo); err != nil {
		t.Fatal(err)
	}
	kept.Lock()
	k := kept.ctx
	kept.Unlock()
	req := httptest.NewRequestWithContext(k, "POST", "/verdicts", strings.NewReader(`{"body":"x"}`))
	req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Errorf("a request made from the context of a question answered %d %s, want 403", w.Code, w.Body)
	}
	if c, b := asUser(a, "ann", "POST", "/portals", `{"title":"t"}`); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	until(t, "the handler to run", func() bool { return apiCode.Load() != 0 })
	if apiCode.Load() != 403 {
		t.Errorf("the api of a handler took the context of a question: %d", apiCode.Load())
	}
}

// A question has the shape of a real request of its operation: a rule's scope with no record to test is not a yes.
func TestAllowedRefusesWhatNoRealRequestIs(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	ctx := f.app.carry(t.Context())
	p := Principal{Actor: "a", Kind: KindPerson}
	rec := map[string]any{"body": "x"}
	q := func(op Op, old, new map[string]any) Request {
		return Request{Resource: "verdict", Op: op, Old: old, New: new}
	}
	for name, c := range map[string]struct {
		req Request
		ok  bool
	}{
		"get":                      {q(OpGet, rec, nil), true},
		"update":                   {q(OpUpdate, rec, rec), true},
		"patch":                    {q(OpPatch, rec, rec), true},
		"delete":                   {q(OpDelete, rec, nil), true},
		"restore":                  {q(OpRestore, rec, nil), true},
		"create":                   {q(OpCreate, nil, rec), true},
		"list":                     {q(OpList, nil, nil), true},
		"get of no record":         {q(OpGet, nil, nil), false},
		"delete of no record":      {q(OpDelete, nil, nil), false},
		"restore of no record":     {q(OpRestore, nil, nil), false},
		"update of no old":         {q(OpUpdate, nil, rec), false},
		"update of no new":         {q(OpUpdate, rec, nil), false},
		"patch of no new":          {q(OpPatch, rec, nil), false},
		"create with an old":       {q(OpCreate, rec, rec), false},
		"create of no new":         {q(OpCreate, nil, nil), false},
		"list with an old":         {q(OpList, rec, nil), false},
		"list with a new":          {q(OpList, nil, rec), false},
		"get with a new":           {q(OpGet, rec, rec), false},
		"delete with a new":        {q(OpDelete, rec, rec), false},
		"a move on a create":       {Request{Resource: "verdict", Op: OpCreate, New: rec, Move: "m"}, false},
		"deleted ones on a delete": {Request{Resource: "verdict", Op: OpDelete, Old: rec, IncludeDeleted: true}, false},
		"writers on a create":      {Request{Resource: "verdict", Op: OpCreate, New: rec, Writers: []Author{{Actor: "a"}}}, false},
		"writers on a list":        {Request{Resource: "verdict", Op: OpList, Writers: []Author{{Actor: "a"}}}, false},
		"an outer chain":           {Request{Resource: "verdict", Op: OpCreate, New: rec, Outer: &Request{Actor: "boss", Kind: KindPerson}}, false},
		"an internal mark":         {Request{Resource: "verdict", Op: OpCreate, New: rec, Internal: true}, false},
		"a handler name":           {Request{Resource: "verdict", Op: OpCreate, New: rec, Handler: "h"}, false},
		"an unknown op":            {Request{Resource: "verdict", Op: "frob", Old: rec, New: rec}, false},
	} {
		if err := Allowed(ctx, c.req, p); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", name, err, c.ok)
		}
	}
}

// A question asked inside the chain of another write (the hook of a write a hook made) is the question of p alone: the rule sees no Outer,
// as it would outside any request.
func TestAllowedInsideAChainHasNoOuter(t *testing.T) {
	portalAnswers.got = map[string]error{}
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}}, onVerdictRule)
	req := httptest.NewRequest("POST", "/portals", strings.NewReader(`{"title":"nest"}`))
	req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer person"}, "Content-Type": {"application/json"}}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	portalAnswers.Lock()
	defer portalAnswers.Unlock()
	if err, ran := portalAnswers.got["inner"]; !ran || err != nil {
		t.Errorf("the question inside the chain: ran %v, answer %v, want yes (no Outer)", ran, err)
	}
	if err := Allowed(f.app.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "outer"}}, Principal{Actor: "ann", Kind: KindPerson}); err != nil {
		t.Errorf("the same question outside any request: %v", err)
	}
}

// A rule of a real request that reads and then asks, and a rule of a question, take no second connection: with a pool smaller than the
// callers every request is answered (a View of its own would wait for a connection the request holds).
func TestAllowedFromARuleTakesNoSecondConnection(t *testing.T) {
	rs, err := resources([]Interface{Verdict{}, Portal{}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	a, err := New([]Interface{Verdict{}, Portal{}}, WithPool(pool), onVerdictRule) // reask: a rule that reads, then asks (S32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	var wg sync.WaitGroup
	var bad atomic.Int32
	for range 16 { // 4 times the pool
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(model.WithActor(t.Context(), model.Actor{ID: "u", Kind: KindPerson}), 10*time.Second)
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, "POST", "/verdicts", strings.NewReader(`{"body":"reask"}`))
			req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
			w := httptest.NewRecorder()
			a.ServeHTTP(w, req)
			if w.Code != 201 {
				bad.Add(1)
			}
		})
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Errorf("%d of 16 requests that ask from their rule were not answered 201 (pool of 4)", bad.Load())
	}
}

// The context a rule kept from a question reaches no code of the app that reads a principal: not the middleware (which a module's
// password, e-mail and key paths are), not a public handler, on an app with or without WithAuth and WithAnonymous. App.ServeHTTP refuses it
// first; the visitor and the public paths drop the principal as well, which a call that skips ServeHTTP shows.
func TestTheContextOfAQuestionReachesNoMiddleware(t *testing.T) {
	seen := make(chan string, 8)
	probe := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			seen <- map[bool]string{true: p.Actor, false: ""}[ok]
			next.ServeHTTP(w, r)
		})
	}
	public := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		seen <- map[bool]string{true: "public:" + p.Actor, false: ""}[ok]
	})
	ceo := Principal{Actor: "ceo", Kind: KindPerson, Scopes: []string{"identity:keys"}, Claims: map[string]any{"token_id": "forged"}}
	for name, opts := range map[string][]Option{
		"no auth":            {WithMiddleware(probe), WithPublic(public, "/pub")},
		"auth and anonymous": {WithAuth(authRes, verdictVerifier, "https://idp.example.com"), WithAnonymous(), WithMiddleware(probe), WithPublic(public, "/pub")},
		"auth, no anonymous": {WithAuth(authRes, verdictVerifier, "https://idp.example.com"), WithMiddleware(probe), WithPublic(public, "/pub")},
	} {
		t.Run(name, func(t *testing.T) {
			// the tables of Verdict and Portal; Article (its Public() lets WithAnonymous start) has none, so it is closed
			a, err := New([]Interface{Verdict{}, Portal{}, Article{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), append([]Option{InMemory()}, opts...)...)...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)
			if err := Allowed(a.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "keep"}}, ceo); err != nil {
				t.Fatal(err)
			}
			kept.Lock()
			k := kept.ctx
			kept.Unlock()
			for len(seen) > 0 {
				<-seen
			}
			for _, path := range []string{"/verdicts", "/pub"} {
				for _, entry := range []struct {
					name string
					h    http.Handler
					want int
				}{{"ServeHTTP", a, 403}, {"the chain", a.h, 0}} {
					if entry.want == 0 && name == "no auth" {
						continue // with no authentication the chain trusts the context it is given; only ServeHTTP, the one public entry, stands before it
					}
					req := httptest.NewRequestWithContext(k, "GET", path, nil)
					req.Host = "localhost"
					w := httptest.NewRecorder()
					entry.h.ServeHTTP(w, req)
					if entry.want != 0 && w.Code != entry.want {
						t.Errorf("%s %s: %d, want %d", entry.name, path, w.Code, entry.want)
					}
					if entry.want != 0 && len(seen) != 0 {
						t.Errorf("%s %s: the middleware ran for a question's context", entry.name, path)
					}
					// a call that skips ServeHTTP: no code that reads a principal sees p (the chain answers 401 where it needs a token)
					for len(seen) > 0 {
						if got := <-seen; got != "" && got != "public:" {
							t.Errorf("%s %s: the app's code saw the principal %q", entry.name, path, got)
						}
					}
				}
			}
		})
	}
}

// A question asked from the rule of a question is refused, whatever the rule does with the answer.
func TestAQuestionInsideAQuestionIsRefused(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}}, onVerdictRule)
	if err := Allowed(f.app.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "reask"}}, Principal{Actor: "a", Kind: KindPerson}); err == nil {
		t.Error("a question whose rule asks again was answered yes")
	}
}

// A context that carries a principal (and is no question's) reaches no middleware and no public handler on a public path: z0's own public
// paths (/healthz, /_explorer, the metadata), under WithAuth, and the paths of WithPublic, with and without it. A path of the API keeps
// the principal it is given only through the authentication that made it. A principal a middleware puts in the context does not reach the
// public handler either.
func TestAPublicPathSeesNoPrincipalOfTheContext(t *testing.T) {
	seen := make(chan string, 8)
	name := func(ctx context.Context) string {
		if p, ok := PrincipalFrom(ctx); ok {
			return p.Actor
		}
		return "-"
	}
	probe := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen <- "middleware:" + name(r.Context())
			if r.URL.Path == "/pub" { // a middleware that authenticates by its own means and puts a principal in the context
				r = r.WithContext(authConfig{}.into(r.Context(), Principal{Actor: "mw", Kind: KindPerson}))
			}
			next.ServeHTTP(w, r)
		})
	}
	public := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- "public:" + name(r.Context()) })
	for _, withAuth := range []bool{false, true} {
		opts := []Option{InMemory(), WithMiddleware(probe), WithPublic(public, "/pub")}
		paths := []string{"/pub"}
		if withAuth {
			opts = append(opts, WithAuth(authRes, verdictVerifier, "https://idp.example.com"))
			paths = append(paths, "/healthz", "/_explorer", "/.well-known/oauth-protected-resource")
		}
		a, err := New([]Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		for _, path := range paths {
			ctx := authConfig{}.into(t.Context(), Principal{Actor: "ceo", Kind: KindPerson, Scopes: []string{"identity:keys"}, Claims: map[string]any{"token_id": "forged"}})
			req := httptest.NewRequestWithContext(ctx, "GET", path, nil)
			req.Host = "localhost"
			a.ServeHTTP(httptest.NewRecorder(), req)
			for len(seen) > 0 {
				if got := <-seen; got == "middleware:ceo" || got == "public:ceo" || got == "public:mw" {
					t.Errorf("auth %v, %s: %s saw the principal of the context", withAuth, path, got)
				}
			}
		}
	}
}
