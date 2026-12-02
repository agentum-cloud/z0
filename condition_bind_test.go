// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A GrantOrder is read by a manager of its region: the rule binds a condition written as data, whose reference is the actor's region.
type GrantOrder struct{ Schema }

func (GrantOrder) Fields() []Field {
	return []Field{String("region").MaxLen(10).Filter(), Decimal("amount", 10, 2).Optional()}
}

var grantRegions = map[string]string{"mgr-x": "x", "mgr-y": "y"} // the actor's own readable fields

var grantCondition = func() Condition {
	c, err := ParseCondition([]byte(`{"field": "region", "eq": {"ref": "$actor.region"}}`))
	if err != nil {
		panic(err)
	}
	return c
}()

func grantInfos() []FieldInfo {
	var out []FieldInfo
	for _, f := range (GrantOrder{}).Fields() {
		out = append(out, f.Info())
	}
	return out
}

func (GrantOrder) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		region, ok := grantRegions[req.Actor]
		switch {
		case req.Actor == "admin":
			return Allow(), nil
		case !ok || req.Op == OpCreate:
			return Deny(), nil
		}
		f, err := grantCondition.Bind(Env{At: time.Now(), Mode: ModeScope, Slots: map[string]Slot{
			SubjectSlot: {Fields: grantInfos()},
			"actor":     {Fields: []FieldInfo{{Name: "region", Kind: "string"}}, Rec: map[string]any{"region": region}},
		}})
		if err != nil {
			return Deny(), err
		}
		return Allow(f), nil
	}
}

// A condition bound for an actor of region x lists, reads and refuses by the scope the existing compiler and check make of it: only
// region x's orders come back, a region y order is not found. The stores agree on any such filter (the BoundCondition store suite).
func TestGrantConditionScopesTheOrdersOfARegion(t *testing.T) {
	a, err := New([]Interface{GrantOrder{}}, InMemory(), WithMiddleware(stampUser(&trail{}, "auth")))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(user, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	ids := map[string]string{}
	for _, r := range []string{"x", "y", "x"} {
		c, b := do("admin", "POST", "/grant_orders", `{"region":"`+r+`"}`)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		ids[r+string(rune('0'+len(ids)))] = idOf(t, b)
	}
	_, list := do("mgr-x", "GET", "/grant_orders", "")
	if n := strings.Count(list, `"region":"x"`); n != 2 || strings.Contains(list, `"region":"y"`) {
		t.Errorf("a manager of x lists %d orders of x and some of y: %s", n, list)
	}
	for k, id := range ids {
		want := 404
		if strings.HasPrefix(k, "x") {
			want = 200
		}
		if c, _ := do("mgr-x", "GET", "/grant_orders/"+id, ""); c != want {
			t.Errorf("a manager of x reads the order %s: %d, want %d", k, c, want)
		}
	}
}

// Match is the engine's own check of one record of a schema: a bound filter, an Any and an All judge it, a NULL field satisfies nothing,
// and a filter holding Exists, which needs a transaction, is refused.
func TestMatchJudgesARecordOfASchema(t *testing.T) {
	rec := map[string]any{"region": "x", "amount": "12.50"}
	for _, c := range []struct {
		f    Filter
		want bool
	}{
		{Eq("region", "x"), true},
		{Eq("region", "y"), false},
		{Gt("amount", "12.5"), false},
		{Gte("amount", "12.5"), true},
		{Any(Eq("region", "y"), Gt("amount", "12")), true},
		{All(Eq("region", "x"), Gt("amount", "13")), false},
		{Any(), false},
		{All(), true},
		{Eq("amount", "12.500"), true},
	} {
		if ok, err := Match(GrantOrder{}, c.f, rec); err != nil || ok != c.want {
			t.Errorf("%+v: %v (%v), want %v", c.f, ok, err, c.want)
		}
	}
	if ok, err := Match(GrantOrder{}, Eq("amount", "1"), map[string]any{"region": "x"}); err != nil || ok {
		t.Errorf("a NULL amount: %v %v", ok, err)
	}
	if _, err := Match(GrantOrder{}, Exists("grant_order", "region", Eq("region", "x")), rec); err == nil {
		t.Error("Match accepts an Exists")
	}
	if _, err := Match(GrantOrder{}, Eq("nope", "x"), rec); err == nil {
		t.Error("Match accepts a field the schema does not have")
	}
}

// A $request reference binds like any other slot, and a flow-mode Bind of an exists is refused with the code of the table.
func TestRequestSlotBindsAndFlowRefusesExists(t *testing.T) {
	c, err := ParseCondition([]byte(`{"all": [{"field": "region", "eq": {"ref": "$request.action"}}, {"field": "amount", "gt": {"ref": "$input.floor"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	env := Env{At: time.Now(), Slots: map[string]Slot{
		SubjectSlot: {Fields: grantInfos()},
		"request":   {Fields: []FieldInfo{{Name: "action", Kind: "string"}}, Rec: map[string]any{"action": "x"}},
		"input":     {Fields: []FieldInfo{{Name: "floor", Kind: "decimal", Scale: 2}}, Rec: map[string]any{"floor": "10.00"}},
	}}
	f, err := c.Bind(env)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := Match(GrantOrder{}, f, map[string]any{"region": "x", "amount": "10.01"}); err != nil || !ok {
		t.Errorf("%v %v", ok, err)
	}
	if err := c.Check(Decl{SubjectSlot: grantInfos(), "request": env.Slots["request"].Fields, "input": env.Slots["input"].Fields}, ModeFlow); err != nil {
		t.Errorf("Check: %v", err)
	}
	e, _ := ParseCondition([]byte(`{"exists": {"resource": "grant_order", "field": "id"}}`))
	var ce *ConditionError
	if err := e.Check(Decl{}, ModeFlow); !asConditionError(err, &ce) || ce.Faults[0].Code != "exists_in_flow" {
		t.Errorf("Check of an exists in a flow: %v", err)
	}
	if _, err := e.Bind(env); !asConditionError(err, &ce) || ce.Faults[0].Code != "exists_in_flow" {
		t.Errorf("Bind of an exists in a flow: %v", err)
	}
	if err := (Condition{}).Check(Decl{}, ModeFlow); err == nil {
		t.Error("the zero Condition checks")
	}
}

// In ModeScope an exists is allowed: it checks against the fields of the resource it asks (ExistsSlot) and binds to a filter with an
// Exists, which Match, having no transaction, refuses.
func TestExistsIsAllowedInScopeMode(t *testing.T) {
	c, err := ParseCondition([]byte(`{"exists": {"resource": "line", "field": "order", "where": [{"field": "qty", "gt": 0}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	line := []FieldInfo{{Name: "order", Kind: "ref"}, {Name: "qty", Kind: "int"}}
	d := Decl{SubjectSlot: grantInfos(), ExistsSlot("line"): line}
	if err := c.Check(d, ModeScope); err != nil {
		t.Fatalf("Check: %v", err)
	}
	env := Env{At: time.Now(), Mode: ModeScope, Slots: map[string]Slot{SubjectSlot: {Fields: grantInfos()}, ExistsSlot("line"): {Fields: line}}}
	f, err := c.Bind(env)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if _, err := Match(GrantOrder{}, f, map[string]any{"region": "x"}); err == nil {
		t.Error("Match judges an Exists with no transaction")
	}
}

func asConditionError(err error, ce **ConditionError) bool {
	e, ok := err.(*ConditionError)
	*ce = e
	return ok
}
