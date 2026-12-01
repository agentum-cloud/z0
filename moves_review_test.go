// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// TestAMoveAnyRouteIsTheMoveItMakes: POST /purchases/{id}/reopen {"status":"paid"} makes the edge pay, so the rule, the scope check
// and the outbox see pay (what a PATCH of the same body is), never the route's own name.
func TestAMoveAnyRouteIsTheMoveItMakes(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		f := newScoped(t, mk, []Interface{Purchase{}}, WithHandler(th("h1", s.handle)), quick)
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		one := fresh()
		orderSeen.Lock()
		orderSeen.deny = "pay"
		orderSeen.Unlock()
		t.Cleanup(func() { orderSeen.Lock(); orderSeen.deny = ""; orderSeen.Unlock() })
		if c, _, b := f.call("admin|purchases:read", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`); c != 403 {
			t.Errorf("a reopen to paid past a rule that denies pay: %d %s", c, b)
		}
		orderSeen.Lock()
		orderSeen.deny = ""
		orderSeen.Unlock()
		c, h, b := f.call("u|purchases:reopen", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`)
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
			actions = append(actions, e.Move)
		}
		if got := strings.Join(actions, ","); got != ",pay,,pay,reopen" {
			t.Errorf("the actions of the events: %q", got)
		}
	})
}

// Steered has a hook that turns paid into shipped: the route pay is then the write of the edge ship.
type Steered struct{ Schema }

func (Steered) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid", "shipped").Default("new")}
}

func (Steered) Moves() []Move {
	return []Move{MoveTo("pay", "status", "paid").From("new"), MoveTo("ship", "status", "shipped").From("paid", "new")}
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

func (Steered) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op != OpGet && req.Op != OpList {
			steeredSeen.Lock()
			steeredSeen.asked = append(steeredSeen.asked, string(req.Op)+"/"+req.Move)
			steeredSeen.Unlock()
		}
		return Allow(), nil
	}
}

// TestAHookThatSteersTheRouteIsJudgedByTheFinalRecord: the route keeps only its From check; the move is the one the final record makes,
// for the rule and the outbox, as a PATCH of the same body.
func TestAHookThatSteersTheRouteIsJudgedByTheFinalRecord(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Steered{}}, WithHandler(th("h2", s.handle)), quick)
		fresh := func() string {
			_, _, b := hdo(t, "POST", ts.URL+"/steereds", `{}`)
			return ts.URL + "/steereds/" + idOf(t, b)
		}
		one, two := fresh(), fresh()
		steeredSeen.Lock()
		steeredSeen.asked = nil
		steeredSeen.Unlock()
		c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`)
		if st, _ := orderStatus(t, b); c != 200 || st != "shipped" {
			t.Fatalf("pay with a hook that ships: %d %s", c, b)
		}
		c, _, b = hdo(t, "PATCH", two, `{"status":"paid"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		if st, _ := orderStatus(t, b); c != 200 || st != "shipped" {
			t.Fatalf("the PATCH of the same body: %d %s", c, b)
		}
		steeredSeen.Lock()
		got := strings.Join(steeredSeen.asked, " ")
		steeredSeen.Unlock()
		if got != "patch/ship patch/ship" {
			t.Errorf("the rule was asked %q: the route and its PATCH must ask the move the final record makes", got)
		}
		var actions []string
		for _, e := range waitEvents(t, s, 4) {
			actions = append(actions, e.Move)
		}
		if got := strings.Join(actions, ","); got != ",,ship,ship" {
			t.Errorf("the actions of the events: %q", got)
		}
		// the From of the route is still its check: pay from shipped is refused
		if c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "move_refused") {
			t.Errorf("pay from shipped: %d %s", c, b)
		}
	})
}

// Owned lets anyone pay and limits a plain patch to the creator's records.
type Owned struct{ Schema }

func (Owned) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid").Default("new"), String("note").MaxLen(50).Optional()}
}
func (Owned) Moves() []Move { return []Move{MoveTo("pay", "status", "paid").From("new")} }
func (Owned) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpPatch && req.Move == "" {
			return Allow(Eq("created_by", req.Actor)), nil
		}
		return Allow(), nil
	}
}

// TestAMovePlusAnEditIsHeldToThePatchScope: eve may pay bob's record, not patch it, so her pay with an edit is refused.
func TestAMovePlusAnEditIsHeldToThePatchScope(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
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

// Shaped denies the move pay unless the rule is asked a patch whose New holds the value the move ends in.
type Shaped struct{ Schema }

func (Shaped) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid").Default("new")}
}
func (Shaped) Moves() []Move { return []Move{MoveTo("pay", "status", "paid").From("new")} }
func (Shaped) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Move == "pay" && (req.Op != OpPatch || req.New["status"] != "paid") {
			return Deny(), nil
		}
		return Allow(), nil
	}
}

// TestTheProbeAsksAMoveAsItsPatch: the control of a move is asked with the write it would make: a patch, New = Old plus the move's To.
func TestTheProbeAsksAMoveAsItsPatch(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Shaped{}})
	_, _, b := hdo(t, "POST", ts.URL+"/shapeds", `{}`)
	one := ts.URL + "/shapeds/" + idOf(t, b)
	if got := strings.Join(controlNamesOf(t, one), " "); !strings.Contains(got, "pay") {
		t.Errorf("the controls of a new record: %s", got)
	}
	if c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`); c != http.StatusOK {
		t.Errorf("pay: %d %s", c, b)
	}
}

// Two resources whose moves make one operationId, and a move whose id is the list operation of a resource.
type (
	FooBarBaz struct{ Schema }
	BarBaz    struct{ Schema }
	Listed    struct{ Schema }
)

func (FooBarBaz) Fields() []Field { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (BarBaz) Fields() []Field    { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (Listed) Fields() []Field    { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (FooBarBaz) Moves() []Move   { return []Move{MoveTo("run", "s", "b").From("a")} }
func (BarBaz) Moves() []Move      { return []Move{MoveTo("run_foo", "s", "b").From("a")} }
func (Listed) Moves() []Move      { return []Move{MoveTo("list_x", "s", "b").From("a")} }
func (Listed) Plural() string     { return "x_listed" }

func TestTwoMovesMayNotShareAnOperationID(t *testing.T) {
	for name, schemas := range map[string][]Interface{
		"two resources":          {FooBarBaz{}, BarBaz{}}, // run_foo_bar_baz twice
		"the list of a resource": {Listed{}},              // list_x_listed
	} {
		if _, err := New(schemas, InMemory()); err == nil || !strings.Contains(err.Error(), "is another operation's") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTheAnswerOfTheAuthLayerHasTheRequestID: a 401 has the X-Request-Id too, the request's own when the option trusts it.
func TestTheAnswerOfTheAuthLayerHasTheRequestID(t *testing.T) {
	good := "0b9c8f6e-1d2a-4c3b-8a4d-5e6f70819a2b"
	f := newScoped(t, memoryApp, []Interface{Purchase{}}, WithRequestIDHeader())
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
	_, ts := memoryApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	one := ts.URL + "/purchases/" + idOf(t, b)
	if c, _, b := hdo(t, "POST", one+"/cancel", "", "If-Match", `"1"`); c != 200 {
		t.Errorf("cancel (an optional input) with no body: %d %s", c, b)
	}
	if c, _, b := hdo(t, "POST", one+"/reopen", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "move_refused") {
		t.Errorf("reopen (the field it ends in is the input) with no body: %d %s", c, b)
	}
}

// TestOpenAPIAsksForTheBodyOfAMoveAnyOnly: a move that ends in the value of the body needs one; the others may be posted bare.
func TestOpenAPIAsksForTheBodyOfAMoveAnyOnly(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Purchase{}})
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
