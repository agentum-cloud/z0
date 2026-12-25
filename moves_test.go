// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// Purchase is the schema of the lifecycle: new, paid, shipped, cancelled, and a reopen from anywhere.
type Purchase struct{ Schema }

func (Purchase) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "paid", "shipped", "cancelled").Default("new"),
		String("cancel_reason").MaxLen(50).Optional(),
		String("note").MaxLen(50).Optional(),
	}
}

// Scopes declares billing:audit, a name no operation of the purchase names (scopes_auto_test).
func (Purchase) Scopes() []string { return []string{"billing:audit"} }

func (Purchase) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("new"),
		Act("ship").Sets("status", "shipped").From("paid"),
		Act("cancel").Sets("status", "cancelled").From("new", "paid").Input("cancel_reason").HighImpact(),
		Act("reopen").Sets("status"),
	}
}

var orderSeen struct {
	sync.Mutex
	asked []string // "op/move" of every write the rule was asked about
}

// purchaseSpy records what Purchase's table is asked (S24 ruling 1); its rows, allow-all unless a test activates others, answer.
func purchaseSpy(_ context.Context, req Request) {
	orderSeen.Lock()
	defer orderSeen.Unlock()
	if req.Op != OpGet && req.Op != OpList {
		orderSeen.asked = append(orderSeen.asked, string(req.Op)+"/"+req.Action)
	}
}

func askedSince() []string {
	orderSeen.Lock()
	defer orderSeen.Unlock()
	defer func() { orderSeen.asked = nil }()
	return append([]string(nil), orderSeen.asked...)
}

// do is one request; it returns the status, the answer headers and the body.
func hdo(t *testing.T, method, url, body string, h ...string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, r.Header, string(b)
}

func orderStatus(t *testing.T, body string) (status string, version string) {
	t.Helper()
	var o struct {
		Status  string `json:"status"`
		Version json.Number
	}
	if err := json.Unmarshal([]byte(body), &o); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return o.Status, o.Version.String()
}

// TestTheOrderLifecycleIsMoves: the moves over REST, a raw PATCH on an edge as the move for the rule and the outbox, the batch, the
// controls, the request id, and the refusals of a move from the wrong state.
//
//testhygiene:serial writes orderSeen, package state other tests share
func TestTheOrderLifecycleIsMoves(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Purchase{}}, withHandler(th("h1", s.handle)), quick)
		url := ts.URL + "/purchases"
		c, _, b := hdo(t, "POST", url, `{}`)
		var o struct{ ID string }
		_ = json.Unmarshal([]byte(b), &o)
		one := url + "/" + o.ID
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		askedSince()

		// a new order offers pay, cancel and reopen, not ship
		if got := controlNamesOf(t, one); strings.Join(got, " ") != "cancel delete patch pay reopen update" {
			t.Errorf("the controls of a new order: %v", got)
		}
		askedSince()
		// If-Match is required
		if c, _, b := hdo(t, "POST", one+"/pay", ""); c != 428 {
			t.Errorf("pay without If-Match: %d %s", c, b)
		}
		c, h, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`)
		if st, v := orderStatus(t, b); c != 200 || st != "paid" || v != "2" || h.Get("X-Request-Id") == "" {
			t.Fatalf("pay: %d %v %s", c, h, b)
		}
		if got := askedSince(); got[len(got)-1] != "patch/pay" {
			t.Errorf("the rule was asked %v for POST pay", got)
		}
		// a stale version is 412; the wrong state is a 400 action_refused, not offered either
		if c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`); c != 412 {
			t.Errorf("a stale pay: %d %s", c, b)
		}
		c, _, b = hdo(t, "POST", one+"/pay", "", "If-Match", `"2"`)
		if c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("pay from paid: %d %s", c, b)
		}
		if got := controlNamesOf(t, one); strings.Contains(strings.Join(got, " "), "pay") && !strings.Contains(strings.Join(got, " "), "ship") {
			t.Errorf("the controls of a paid order: %v", got)
		}
		// a body member that is no input is refused
		if c, _, b := hdo(t, "POST", one+"/cancel", `{"note":"x"}`, "If-Match", `"2"`); c != 400 || !strings.Contains(b, "unknown_field") {
			t.Errorf("cancel with a field that is no input: %d %s", c, b)
		}
		// a raw PATCH that makes the edge is the move: for the rule, and for the outbox
		askedSince()
		if c, _, b := hdo(t, "PATCH", one, `{"status":"shipped"}`, "If-Match", `"2"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("patch: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/ship" {
			t.Errorf("the rule was asked %v for a PATCH that ships", got)
		}
		// a PATCH that is no declared edge is no move, and a field that is a field stays one
		if c, _, b := hdo(t, "PATCH", one, `{"note":"x"}`, "If-Match", `"3"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Errorf("a patch of a plain field: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/" {
			t.Errorf("the rule was asked %v for a plain patch", got)
		}
		// cancel from shipped is refused with its input named; reopen takes any state
		if c, _, b := hdo(t, "POST", one+"/cancel", `{"cancel_reason":"late"}`, "If-Match", `"4"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("cancel from shipped: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"shipped"}`, "If-Match", `"4"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("reopen to the same value: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"new"}`, "If-Match", `"4"`); c != 200 {
			t.Errorf("reopen: %d %s", c, b)
		}
		// the batch takes a move by name
		if c, _, b := send2(t, ts.URL+"/batch", `{"operations":[{"resource":"purchases","op":"cancel","id":"`+o.ID+`","if_match":5,"body":{"cancel_reason":"changed my mind"}}]}`); c != 200 || !strings.Contains(b, `"cancelled"`) {
			t.Errorf("batch cancel: %d %s", c, b)
		}
		// the outbox says the move and the request id
		ev := waitEvents(t, s, 6)
		var actions []string
		for _, e := range ev {
			actions = append(actions, e.Action)
			if e.RequestID == "" && e.Op != OpCreate {
				t.Errorf("an event with no request id: %+v", e)
			}
		}
		if got := strings.Join(actions, ","); got != ",pay,ship,,reopen,cancel" {
			t.Errorf("the actions of the events: %q", got)
		}
	})
}

func send2(t *testing.T, url, body string) (int, http.Header, string) {
	return hdo(t, "POST", url, body)
}

// TestARuleThatDeniesAMoveRefusesItAndHidesItsControl: the control and the write ask the rule the same Move.
func TestARuleThatDeniesAMoveRefusesItAndHidesItsControl(t *testing.T) {
	t.Parallel()
	a, ts := postgresApp(t, []Interface{Purchase{}}, owned)
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/purchases/" + o.ID
	activate(t, a, "", Purchase{}, denyAction("cancel"))
	if got := strings.Join(controlNamesOf(t, one), " "); strings.Contains(got, "cancel") || !strings.Contains(got, "pay") {
		t.Errorf("the controls with cancel denied: %s", got)
	}
	if c, _, b := hdo(t, "POST", one+"/cancel", `{}`, "If-Match", `"1"`); c != 403 {
		t.Errorf("a denied cancel: %d %s", c, b)
	}
	// a PATCH that makes the denied edge is denied too
	if c, _, b := hdo(t, "PATCH", one, `{"status":"cancelled"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 403 {
		t.Errorf("a raw patch of the denied edge: %d %s", c, b)
	}
}

// TestTheRequestIDIsOneForTheRequest: the header of the answer, an id taken from a proxy only when the option is on and it is a UUID
// v4, and a replay that answers with the id of the first request.
func TestTheRequestIDIsOneForTheRequest(t *testing.T) {
	t.Parallel()
	good := "0b9c8f6e-1d2a-4c3b-8a4d-5e6f70819a2b"
	for _, on := range []bool{false, true} {
		opts := []Option{}
		if on {
			opts = append(opts, WithRequestIDHeader())
		}
		_, ts := postgresApp(t, []Interface{Purchase{}}, opts...)
		_, h, _ := hdo(t, "GET", ts.URL+"/purchases", "", "X-Request-Id", good)
		if got := h.Get("X-Request-Id"); (got == good) != on || got == "" {
			t.Errorf("option %v: the id of a request that sent %s is %q", on, good, got)
		}
		_, h, _ = hdo(t, "GET", ts.URL+"/purchases", "", "X-Request-Id", "not-a-uuid")
		if got := h.Get("X-Request-Id"); got == "" || got == "not-a-uuid" {
			t.Errorf("option %v: a bad id was kept: %q", on, got)
		}
	}
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, h1, b := hdo(t, "POST", ts.URL+"/purchases", `{}`, "Idempotency-Key", "k1")
	_, h2, b2 := hdo(t, "POST", ts.URL+"/purchases", `{}`, "Idempotency-Key", "k1")
	if h2.Get("Idempotent-Replayed") != "true" || b != b2 || h1.Get("X-Request-Id") == "" || h1.Get("X-Request-Id") != h2.Get("X-Request-Id") {
		t.Errorf("a replay: %q then %q, replayed %q", h1.Get("X-Request-Id"), h2.Get("X-Request-Id"), h2.Get("Idempotent-Replayed"))
	}
}

// TestTwoRacingMovesHaveOneWinner: two pays with one version: one 200 and one 412.
func TestTwoRacingMovesHaveOneWinner(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Purchase{}})
		_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
		var o struct{ ID string }
		_ = json.Unmarshal([]byte(b), &o)
		codes := make(chan int, 2)
		for range 2 {
			go func() { c, _, _ := hdo(t, "POST", ts.URL+"/purchases/"+o.ID+"/pay", "", "If-Match", `"1"`); codes <- c }()
		}
		a, b2 := <-codes, <-codes
		if (a != 200 || b2 != 412) && (a != 412 || b2 != 200) {
			t.Errorf("two racing pays answered %d and %d", a, b2)
		}
	})
}

// Wrong declares moves that must be refused at start.
type Wrong struct{ Schema }

func (Wrong) Fields() []Field {
	return []Field{Enum("s").Values("a", "b").Default("a"), String("n").MaxLen(5).Optional(), String("free").MaxLen(5).Optional().Immutable(), String("gen").MaxLen(5).Generated(), Enum("fixed").Values("a", "b").Default("a").Immutable(), Enum("t").Values("a", "b").Default("a")}
}

var wrongMoves []Action

func (Wrong) Actions() []Action { return wrongMoves }

//testhygiene:serial writes wrongMoves, package state other tests share
func TestBadMovesAreRefusedAtStart(t *testing.T) {
	t.Cleanup(func() { wrongMoves = nil })
	for want, ms := range map[string][]Action{
		"the name is one of the operations":                    {Act("patch").Sets("s", "b").From("a")},
		"the name is used by another action":                   {Act("proceed").Sets("s", "b").From("a"), Act("proceed").Sets("s", "a").From("b")},
		"is also the edge of another action":                   {Act("x").Sets("s", "b").From("a"), Act("y").Sets("s", "b").From("a")},
		"an action that goes nowhere":                          {Act("x").Sets("s", "a").From("a")},
		"is not a value of the Enum":                           {Act("x").Sets("s", "zzz").From("a")},
		"is no Enum field":                                     {Act("x").Sets("n", "b").From("a")},
		"needs From":                                           {Act("x").Sets("s", "b")},
		"is the field the action changes":                      {Act("x").Sets("s", "b").From("a").Input("s")},
		"Sets takes at most one value":                         {Act("x").Sets("s", "a", "b").From("a")},
		"is Immutable, Generated, HookSet, a Digest or a hint": {Act("x").Sets("fixed", "b").From("a")},
		"Input \"gen\" cannot be written":                      {Act("x").Sets("s", "b").From("a").Input("gen")},
		"is no field of the resource":                          {Act("x").Sets("s", "b").From("a").Input("nope")},
		"From \"zzz\" is not a value":                          {Act("x").Sets("s", "b").From("zzz")},
		"is the field of another action":                       {Act("x").Sets("s", "b").From("a").Input("t"), Act("y").Sets("t", "b").From("a")},
		"the name must match":                                  {Act("Bad Name").Sets("s", "b").From("a")},
		"has another action with no To":                        {Act("x").Sets("s"), Act("y").Sets("s")},
	} {
		wrongMoves = ms
		_, err := pgNew(t, []Interface{Wrong{}}, allowAllSeed([]Interface{Wrong{}})...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("moves %v: want an error with %q, got %v", ms, want, err)
		}
	}
	// every action string and every route word is refused as a move's name
	for _, name := range []string{"get", "list", "create", "update", "patch", "delete", "restore", "read", "search", "batch", "mcp", "healthz"} {
		wrongMoves = []Action{Act(name).Sets("s", "b").From("a")}
		if _, err := pgNew(t, []Interface{Wrong{}}, allowAllSeed([]Interface{Wrong{}})...); err == nil || !strings.Contains(err.Error(), "the name is one of the operations") {
			t.Errorf("a move named %q: %v", name, err)
		}
	}
	// 18.2a: an Immutable Input (its route alone changes it) and an action with no Sets are good
	wrongMoves = []Action{Act("x").Sets("s", "b").From("a").Input("free"), Act("y").Sets("s").Input("n"), Act("z")}
	if a, err := pgNew(t, []Interface{Wrong{}}, allowAllSeed([]Interface{Wrong{}})...); err != nil {
		t.Errorf("good moves: %v", err)
	} else {
		a.Close()
	}
}

// WrongHookSet has HookSet fields, for the actions that name them.
type WrongHookSet struct{ Schema }

func (WrongHookSet) Fields() []Field {
	return []Field{Enum("s").Values("a", "b").Default("a"), Enum("hs").Values("a", "b").HookSet().Optional(), String("hx").MaxLen(5).HookSet().Optional()}
}
func (WrongHookSet) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}
func (WrongHookSet) Actions() []Action { return hookSetMoves }

var hookSetMoves []Action // not wrongMoves: that one is read by the tests that list every schema

// 18.27a G2: an action whose Input or whose field is a HookSet field can never run (every route answers 400 generated): New refuses it.
//
//testhygiene:serial writes hookSetMoves, package state other tests share
func TestAnActionOfAHookSetFieldIsRefusedAtStart(t *testing.T) {
	for want, ms := range map[string][]Action{
		"Input \"hx\" cannot be written":                       {Act("x").Sets("s", "b").From("a").Input("hx")},
		"is Immutable, Generated, HookSet, a Digest or a hint": {Act("x").Sets("hs", "b").From("a")},
	} {
		hookSetMoves = ms
		_, err := pgNew(t, []Interface{WrongHookSet{}}, allowAllSeed([]Interface{WrongHookSet{}})...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("moves %v: want an error with %q, got %v", ms, want, err)
		}
	}
}

// waitEvents waits for n events of a handler.
func waitEvents(t *testing.T, s *sink, n int) []Event {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		got := append([]Event(nil), s.events...)
		s.mu.Unlock()
		if len(got) >= n {
			return got
		}
	}
	t.Fatalf("fewer than %d events", n)
	return nil
}

// TestAMovePlusAnEditAsksTheRuleTwice: a PATCH that makes an edge and edits another field is the move and the plain patch to the
// rule; a move with only its own input asks once.
//
//testhygiene:serial writes orderSeen, package state other tests share
func TestAMovePlusAnEditAsksTheRuleTwice(t *testing.T) {
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/purchases/" + o.ID
	askedSince()
	if c, _, b := hdo(t, "PATCH", one, `{"status":"cancelled","cancel_reason":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	if got := askedSince(); strings.Join(got, " ") != "patch/cancel" {
		t.Errorf("a move and its own input asked the rule %v", got)
	}
	if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"new"}`, "If-Match", `"2"`); c != 200 {
		t.Fatalf("reopen: %d %s", c, b)
	}
	askedSince()
	if c, _, b := hdo(t, "PATCH", one, `{"status":"paid","note":"n"}`, "If-Match", `"3"`, "Content-Type", "application/merge-patch+json"); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	if got := askedSince(); strings.Join(got, " ") != "patch/pay patch/" {
		t.Errorf("a move and another edit asked the rule %v", got)
	}
}

// Pairing has two Enum fields with a move each.
type Pairing struct{ Schema }

func (Pairing) Fields() []Field {
	return []Field{Enum("a").Values("x", "y").Default("x"), Enum("b").Values("p", "q").Default("p")}
}

func (Pairing) Actions() []Action {
	return []Action{Act("flip_a").Sets("a", "y").From("x"), Act("flip_b").Sets("b", "q").From("p")}
}

// TestAWriteThatMakesTwoMovesIsRefused: the moves of two fields in one write are one too many; each alone is fine.
func TestAWriteThatMakesTwoMovesIsRefused(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Pairing{}})
	_, _, b := hdo(t, "POST", ts.URL+"/pairings", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/pairings/" + o.ID
	merge := []string{"If-Match", `"1"`, "Content-Type", "application/merge-patch+json"}
	if c, _, b := hdo(t, "PATCH", one, `{"a":"y","b":"q"}`, merge...); c != 400 || !strings.Contains(b, "action_refused") {
		t.Errorf("two moves in one patch: %d %s", c, b)
	}
	if c, _, b := hdo(t, "PATCH", one, `{"a":"y"}`, merge...); c != 200 {
		t.Errorf("one move: %d %s", c, b)
	}
}

// TestAMoveAnyRouteIsTheMoveItMakes: POST /purchases/{id}/reopen {"status":"paid"} makes the edge pay, so the rule, the scope check
// and the outbox see pay (what a PATCH of the same body is), never the route's own name.
//
//testhygiene:serial writes orderSeen, package state other tests share
func TestAMoveAnyRouteIsTheMoveItMakes(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		f := newScoped(t, mk, []Interface{Purchase{}}, withHandler(th("h1", s.handle, "purchase")), quick, owned) // not the tables' events
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		one := fresh()
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		if c, _, b := f.call("admin|purchases:read purchases:pay", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`); c != 403 {
			t.Errorf("a reopen to paid past a rule that denies pay: %d %s", c, b)
		}
		activate(t, f.app, ownerBearer, Purchase{}, "["+allowRow+"]")
		c, h, b := f.call("u|purchases:read purchases:reopen", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`)
		wantScope(t, "a reopen to paid with only reopen", c, h, b, "purchases:pay")
		askedSince()
		if c, _, b := f.call("u|purchases:pay", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`); c != 200 {
			t.Fatalf("a reopen to paid with pay: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/pay" {
			t.Errorf("the rule was asked %v for a reopen that pays", got)
		}
		// a reopen that makes no declared edge stays the reopen
		two := fresh()
		if c, _, b := f.call("u|purchases:pay", "POST", two+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("pay: %d %s", c, b)
		}
		askedSince()
		if c, _, b := f.call("u|purchases:reopen", "POST", two+"/reopen", `{"status":"new"}`, "If-Match", `"2"`); c != 200 {
			t.Errorf("a reopen to new with reopen: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/reopen" {
			t.Errorf("the rule was asked %v for a reopen to new", got)
		}
		var actions []string
		for _, e := range waitEvents(t, s, 5) {
			actions = append(actions, e.Action)
		}
		if got := strings.Join(actions, ","); got != ",pay,,pay,reopen" {
			t.Errorf("the actions of the events: %q", got)
		}
	})
}

// Steered has a hook that turns paid into shipped: the route pay is then the write of the edge ship, which the route refuses.
type Steered struct{ Schema }

func (Steered) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid", "shipped").Default("new")}
}

func (Steered) Actions() []Action {
	return []Action{Act("pay").Sets("status", "paid").From("new"), Act("ship").Sets("status", "shipped").From("paid", "new")}
}

func (Steered) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["status"] == "paid" {
			rec["status"] = "shipped"
		}
		return nil
	}
}

var steeredSeen struct {
	sync.Mutex
	asked []string
}

// steeredSpy records what Steered's allow-all table is asked (S24 ruling 1).
func steeredSpy(_ context.Context, req Request) {
	if req.Op != OpGet && req.Op != OpList {
		steeredSeen.Lock()
		steeredSeen.asked = append(steeredSeen.asked, string(req.Op)+"/"+req.Action)
		steeredSeen.Unlock()
	}
}

// TestAHookThatSteersTheRouteIsRefused: a route is the write of its own move (review 18.2a F1, which turned S24 ruling 1): a Hook that
// turns pay into ship is a 400 action_refused and writes nothing; a PATCH of the same body is the move the final record makes, for the
// rule and the outbox.
//
//testhygiene:serial writes steeredSeen, package state other tests share
func TestAHookThatSteersTheRouteIsRefused(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Steered{}}, withHandler(th("h2", s.handle)), quick)
		fresh := func() string {
			_, _, b := hdo(t, "POST", ts.URL+"/steereds", `{}`)
			return ts.URL + "/steereds/" + idOf(t, b)
		}
		one, two := fresh(), fresh()
		steeredSeen.Lock()
		steeredSeen.asked = nil
		steeredSeen.Unlock()
		if c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Fatalf("pay with a hook that ships: %d %s", c, b)
		}
		c, _, b := hdo(t, "PATCH", two, `{"status":"paid"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		if st, _ := orderStatus(t, b); c != 200 || st != "shipped" {
			t.Fatalf("the PATCH of the same body: %d %s", c, b)
		}
		steeredSeen.Lock()
		got := strings.Join(steeredSeen.asked, " ")
		steeredSeen.Unlock()
		if got != "patch/ship patch/ship" {
			t.Errorf("the rule was asked %q: the refused route and the PATCH ask the move the final record makes", got)
		}
		var actions []string
		for _, e := range waitEvents(t, s, 3) {
			actions = append(actions, e.Action)
		}
		if got := strings.Join(actions, ","); got != ",,ship" {
			t.Errorf("the actions of the events: %q", got)
		}
		// the From of the route is still its check: pay from shipped is refused
		if c, _, b := hdo(t, "POST", two+"/pay", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("pay from shipped: %d %s", c, b)
		}
	})
}

// Owned lets anyone pay and limits a plain patch to the creator's records.
type Owned struct{ Schema }

func (Owned) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid").Default("new"), String("note").MaxLen(50).Optional()}
}
func (Owned) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("new")} }

// TestAMovePlusAnEditIsHeldToThePatchScope: eve may pay bob's record, not patch it, so her pay with an edit is refused.
func TestAMovePlusAnEditIsHeldToThePatchScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Owned{}})
		_, _, b := f.call("n-bob|", "POST", "/owneds", `{}`)
		one := "/owneds/" + idOf(t, b)
		if c, _, b := f.call("n-eve|", "PATCH", one, `{"status":"paid","note":"eve"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 403 {
			t.Errorf("eve's pay plus an edit passed the creator-only patch scope: %d %s", c, b)
		}
		if c, _, b := f.call("n-eve|", "POST", one+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Errorf("eve's pay alone: %d %s", c, b)
		}
	})
}

// Two resources whose moves make one operationId, and a move whose id is the list operation of a resource.
type (
	FooBarBaz struct{ Schema }
	BarBaz    struct{ Schema }
	Listed    struct{ Schema }
)

func (FooBarBaz) Fields() []Field   { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (BarBaz) Fields() []Field      { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (Listed) Fields() []Field      { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (FooBarBaz) Actions() []Action { return []Action{Act("run").Sets("s", "b").From("a")} }
func (BarBaz) Actions() []Action    { return []Action{Act("run_foo").Sets("s", "b").From("a")} }
func (Listed) Actions() []Action    { return []Action{Act("list_x").Sets("s", "b").From("a")} }
func (Listed) Plural() string       { return "x_listed" }

func TestTwoMovesMayNotShareAnOperationID(t *testing.T) {
	t.Parallel()
	for name, schemas := range map[string][]Interface{
		"two resources":          {FooBarBaz{}, BarBaz{}}, // run_foo_bar_baz twice
		"the list of a resource": {Listed{}},              // list_x_listed
	} {
		if _, err := pgNew(t, schemas, allowAllSeed(schemas)...); err == nil || !strings.Contains(err.Error(), "is another operation's") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTheAnswerOfTheAuthLayerHasTheRequestID: a 401 has the X-Request-Id too, the request's own when the option trusts it.
func TestTheAnswerOfTheAuthLayerHasTheRequestID(t *testing.T) {
	t.Parallel()
	good := "0b9c8f6e-1d2a-4c3b-8a4d-5e6f70819a2b"
	f := newScoped(t, postgresApp, []Interface{Purchase{}}, WithRequestIDHeader())
	for _, path := range []string{"/purchases", "/openapi.json", "/mcp"} {
		c, h, _ := hdo(t, "GET", f.url+path, "")
		if c != http.StatusUnauthorized || h.Get("X-Request-Id") == "" {
			t.Errorf("%s with no token: %d, X-Request-Id %q", path, c, h.Get("X-Request-Id"))
		}
		if _, h, _ := hdo(t, "GET", f.url+path, "", "X-Request-Id", good); h.Get("X-Request-Id") != good {
			t.Errorf("%s with no token and an id: %q", path, h.Get("X-Request-Id"))
		}
	}
	// the id of a request that passes the auth layer is the same one the handler uses
	_, h, _ := f.call("u|purchases:create", "POST", "/purchases", `{}`, "X-Request-Id", good)
	if h.Get("X-Request-Id") != good {
		t.Errorf("an authenticated request: %q", h.Get("X-Request-Id"))
	}
}

// TestAMoveWithNothingToInputIsPostedWithNoBody: no body and no Content-Type is the empty object, for a move whose Input is all
// optional too.
func TestAMoveWithNothingToInputIsPostedWithNoBody(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	one := ts.URL + "/purchases/" + idOf(t, b)
	if c, _, b := hdo(t, "POST", one+"/cancel", "", "If-Match", `"1"`); c != 200 {
		t.Errorf("cancel (an optional input) with no body: %d %s", c, b)
	}
	if c, _, b := hdo(t, "POST", one+"/reopen", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
		t.Errorf("reopen (the field it ends in is the input) with no body: %d %s", c, b)
	}
}

// TestOpenAPIAsksForTheBodyOfAMoveAnyOnly: a move that ends in the value of the body needs one; the others may be posted bare.
func TestOpenAPIAsksForTheBodyOfAMoveAnyOnly(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody *struct{ Required bool } `json:"requestBody"`
			}
		}
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	for move, want := range map[string]bool{"reopen": true, "cancel": false} {
		rb := doc.Paths["/purchases/{id}/"+move].Post.RequestBody
		if rb == nil || rb.Required != want {
			t.Errorf("the body of %s: %+v, want required %v", move, rb, want)
		}
	}
}
