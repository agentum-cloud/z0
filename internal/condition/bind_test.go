// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// orders is the resource the tests judge records of.
var orders = model.Resource{Name: "order", Fields: []model.Field{
	{Name: "amount", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true},
	{Name: "count", Type: model.Int, Optional: true},
	{Name: "region", Type: model.String, Optional: true},
	{Name: "status", Type: model.String, Enum: []string{"open", "done"}, Optional: true},
	{Name: "placed", Type: model.Time, Optional: true},
	{Name: "flag", Type: model.Bool, Optional: true},
	{Name: "owner", Type: model.Ref, Target: "order", Optional: true},
	{Name: "pin", Type: model.String, Secret: true, Optional: true},
	{Name: "data", Type: model.JSON, Optional: true},
}}

func fieldsOf(r model.Resource) []Field {
	var out []Field
	for _, f := range r.Fields {
		out = append(out, Field{Name: f.Name, Kind: model.Types[f.Type].Name, Secret: f.Secret, Enum: f.Enum != nil, Scale: f.Scale})
	}
	return out
}

var at = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// env is an environment whose actor, trigger and step calc hold the given records, all declared as an order is.
func env(actor, trigger, calc map[string]any) Env {
	d := fieldsOf(orders)
	e := Env{At: at, Slots: map[string]Slot{Subject: {Fields: d}, "actor": {Fields: d, Rec: actor}, "trigger": {Fields: d, Rec: trigger}}}
	if calc != nil {
		e.Slots["steps.calc"] = Slot{Fields: d, Rec: calc}
	}
	return e
}

func decl(e Env) map[string][]Field {
	d := map[string][]Field{}
	for k, s := range e.Slots {
		d[k] = s.Fields
	}
	return d
}

// judge parses doc, checks it, binds it and judges rec with the engine's Go check, the one evaluator.
func judge(t *testing.T, doc string, e Env, rec map[string]any) (bool, error) {
	t.Helper()
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	if err := n.Check(decl(e), e.Mode); err != nil {
		return false, err
	}
	c, err := n.Bind(e)
	if err != nil {
		return false, err
	}
	ws, err := orders.Scope([]model.Cond{c})
	if err != nil {
		t.Fatalf("%s: Scope: %v", doc, err)
	}
	return model.Matches(nil, ws, rec)
}

func codes(err error) []string {
	var e *Error
	if !errors.As(err, &e) {
		return nil
	}
	var out []string
	for _, f := range e.Faults {
		out = append(out, f.Field+" "+f.Code)
	}
	return out
}

func wantFault(t *testing.T, err error, want ...string) {
	t.Helper()
	if got := codes(err); !reflect.DeepEqual(got, want) {
		t.Errorf("faults %q, want %q (%v)", got, want, err)
	}
}

// Every refusal of Check and Bind has its code and the pointer of the member at fault.
func TestFaultsPointAtTheMember(t *testing.T) {
	e := env(map[string]any{"region": "eu", "pin": "1234"}, map[string]any{"amount": "12.50", "data": map[string]any{"a": 1}}, nil)
	for _, c := range []struct {
		name, doc string
		mode      Mode
		check     bool // the fault is found by Check, else by Bind
		want      []string
	}{
		{"an undeclared field", `{"field": "nope", "eq": 1}`, ModeFlow, true, []string{"/field unknown_path"}},
		{"an undeclared slot", `{"field": "region", "eq": {"ref": "$ghost.region"}}`, ModeFlow, true, []string{"/eq/ref unknown_path"}},
		{"an undeclared referenced field", `{"field": "region", "eq": {"ref": "$actor.ghost"}}`, ModeFlow, true, []string{"/eq/ref unknown_path"}},
		{"an undeclared step", `{"field": "region", "eq": {"ref": "$steps.calc.region"}}`, ModeFlow, true, []string{"/eq/ref unknown_path"}},
		{"a Secret field tested", `{"field": "pin", "eq": "1"}`, ModeFlow, true, []string{"/field secret_field"}},
		{"a Secret reference", `{"field": "region", "eq": {"ref": "$actor.pin"}}`, ModeFlow, true, []string{"/eq/ref secret_field"}},
		{"a Secret in a list", `{"field": "owner", "in": ["11111111-1111-4111-8111-111111111111", {"ref": "$actor.pin"}]}`, ModeFlow, true, []string{"/in/1/ref secret_field"}},
		{"a kind that differs", `{"field": "count", "eq": {"ref": "$actor.region"}}`, ModeFlow, true, []string{"/eq/ref kind_mismatch"}},
		{"now on a string", `{"field": "region", "eq": {"now": "1h"}}`, ModeFlow, true, []string{"/eq kind_mismatch"}},
		{"a string literal for an int", `{"field": "count", "eq": "5"}`, ModeFlow, true, []string{"/eq kind_mismatch"}},
		{"a number literal for a string", `{"field": "region", "eq": 5}`, ModeFlow, true, []string{"/eq kind_mismatch"}},
		{"a range on a string", `{"field": "region", "gt": "a"}`, ModeFlow, true, []string{"/gt kind_mismatch"}},
		{"an in on an amount", `{"field": "amount", "in": ["1.00"]}`, ModeFlow, true, []string{"/in kind_mismatch"}},
		{"a decimal over the scale", `{"field": "amount", "eq": 500.001}`, ModeFlow, true, []string{"/eq scale_exceeded"}},
		{"a JSON field", `{"field": "data", "eq": "x"}`, ModeFlow, true, []string{"/field kind_mismatch"}},
		{"an exists in a flow", `{"all": [{"exists": {"resource": "order", "field": "owner"}}]}`, ModeFlow, true, []string{"/all/0/exists exists_in_flow"}},
		{"an exists of an unknown resource", `{"exists": {"resource": "ghost", "field": "owner"}}`, ModeScope, true, []string{"/exists/resource unknown_path"}},
		{"every fault, not the first", `{"any": [{"field": "nope", "eq": 1}, {"field": "pin", "eq": 1}]}`, ModeFlow, true, []string{"/any/0/field unknown_path", "/any/1/field secret_field"}},
		{"an object value", `{"field": "amount", "eq": {"ref": "$trigger.data"}}`, ModeFlow, true, []string{"/eq/ref kind_mismatch"}},
		{"a decimal ref over the scale", `{"field": "amount", "eq": {"ref": "$trigger.amount"}}`, ModeFlow, false, nil}, // 12.50 fits: the control of the next row
	} {
		t.Run(c.name, func(t *testing.T) {
			n, err := ParseNode([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			err = n.Check(decl(e), c.mode)
			if len(c.want) == 0 {
				if err != nil {
					t.Fatalf("control refused: %v", err)
				}
				return
			}
			wantFault(t, err, c.want...)
		})
	}
}

// A Bind refuses on the values it finds, as an error of the run and never as a false: a step that did not run, a value of another
// kind than the declaration says (a release may have changed a type), an object or a list, a Secret declared now, a decimal over
// the scale, an exists in a flow.
func TestBindRefuses(t *testing.T) {
	base := func() Env {
		return env(map[string]any{"region": "eu", "amount": "1.00"}, map[string]any{}, map[string]any{"amount": "2.00"})
	}
	skipped := base()
	skipped.Slots["steps.calc"] = Slot{Fields: fieldsOf(orders), Skipped: true}
	absent := base()
	delete(absent.Slots, "steps.calc")
	changed := base() // the actor's count is declared an int and holds text
	changed.Slots["actor"] = Slot{Fields: fieldsOf(orders), Rec: map[string]any{"count": "seven"}}
	listy := base()
	listy.Slots["actor"] = Slot{Fields: fieldsOf(orders), Rec: map[string]any{"region": []any{"eu"}}}
	objy := base()
	objy.Slots["actor"] = Slot{Fields: fieldsOf(orders), Rec: map[string]any{"region": map[string]any{"a": 1}}}
	wide := base()
	wide.Slots["actor"] = Slot{Fields: fieldsOf(orders), Rec: map[string]any{"amount": "500.001"}}
	wideNum := base()
	wideNum.Slots["actor"] = Slot{Fields: fieldsOf(orders), Rec: map[string]any{"amount": "1.000"}} // trailing zeros are no digits
	secretNow := base()
	d := fieldsOf(orders)
	for i := range d {
		if d[i].Name == "region" {
			d[i].Secret = true // a release made it Secret
		}
	}
	secretNow.Slots["actor"] = Slot{Fields: d, Rec: map[string]any{"region": "eu"}}
	flow := base()
	flow.Slots[ExistsSlot("order")] = Slot{Fields: fieldsOf(orders)}
	for _, c := range []struct {
		name, doc string
		env       Env
		want      []string // none: it binds
	}{
		{"a skipped step", `{"field": "amount", "eq": {"ref": "$steps.calc.amount"}}`, skipped, []string{"/eq/ref step_not_run"}},
		{"a step that is absent", `{"field": "amount", "eq": {"ref": "$steps.calc.amount"}}`, absent, []string{"/eq/ref step_not_run"}},
		{"a step that ran", `{"field": "amount", "eq": {"ref": "$steps.calc.amount"}}`, base(), nil},
		{"a value of another kind", `{"field": "count", "eq": {"ref": "$actor.count"}}`, changed, []string{"/eq/ref kind_mismatch"}},
		{"a list value", `{"field": "region", "eq": {"ref": "$actor.region"}}`, listy, []string{"/eq/ref value_not_scalar"}},
		{"an object value", `{"field": "region", "eq": {"ref": "$actor.region"}}`, objy, []string{"/eq/ref value_not_scalar"}},
		{"a decimal over the scale, read and not written by an author", `{"field": "amount", "eq": {"ref": "$actor.amount"}}`, wide, nil},
		{"a decimal with trailing zeros", `{"field": "amount", "eq": {"ref": "$actor.amount"}}`, wideNum, nil},
		{"a Secret of the declaration given now", `{"field": "region", "eq": {"ref": "$actor.region"}}`, secretNow, []string{"/eq/ref secret_field"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, err := ParseNode([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			_, err = n.Bind(c.env)
			if len(c.want) == 0 {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			wantFault(t, err, c.want...)
		})
	}
	n, _ := ParseNode([]byte(`{"exists": {"resource": "order", "field": "owner", "where": [{"field": "flag", "eq": true}]}}`))
	if _, err := n.Bind(flow); len(codes(err)) != 1 || !strings.HasSuffix(codes(err)[0], "exists_in_flow") {
		t.Errorf("an exists bound in a flow: %v", err)
	}
	flow.Mode = ModeScope
	if _, err := n.Bind(flow); err != nil {
		t.Errorf("an exists bound in a scope: %v", err)
	}
	if _, err := n.Bind(Env{}); err == nil {
		t.Error("an environment with no instant binds")
	}
}

// A NULL from a step that ran binds to a condition that is never true, never a value of Go's zero kind, and a NULL in an in list matches
// nothing; a declared field absent from a record is NULL too.
func TestNullBindsNull(t *testing.T) {
	rec := map[string]any{"count": json.Number("0"), "region": "", "flag": false, "owner": "11111111-1111-4111-8111-111111111111"}
	e := env(map[string]any{"region": nil}, map[string]any{}, nil)
	for _, doc := range []string{
		`{"field": "region", "eq": {"ref": "$actor.region"}}`,
		`{"field": "count", "eq": {"ref": "$actor.count"}}`, // absent
		`{"field": "count", "gte": {"ref": "$actor.count"}}`,
		`{"field": "flag", "eq": {"ref": "$actor.flag"}}`,
		`{"field": "owner", "in": [{"ref": "$actor.owner"}]}`,
		`{"field": "owner", "in": [{"ref": "$actor.owner"}, {"ref": "$trigger.owner"}]}`,
		`{"any": [{"field": "region", "eq": {"ref": "$actor.region"}}]}`,
	} {
		if ok, err := judge(t, doc, e, rec); err != nil || ok {
			t.Errorf("%s judges %v (%v) a record of zero values, want false", doc, ok, err)
		}
	}
	e = env(map[string]any{"owner": nil}, map[string]any{"owner": rec["owner"]}, nil)
	if ok, err := judge(t, `{"field": "owner", "in": [{"ref": "$actor.owner"}, {"ref": "$trigger.owner"}]}`, e, rec); err != nil || !ok {
		t.Errorf("an in list with a NULL and a value: %v %v, want the value to match", ok, err)
	}
}

// One At binds every now of a condition, so a window judges one record one way; the wall clock is never read, and binding again with
// the same At (a rerun of a transaction) gives the same filter.
func TestOneInstantBindsTheWindow(t *testing.T) {
	doc := `{"all": [{"field": "placed", "gt": {"now": "-72h"}}, {"field": "placed", "lte": {"now": "0s"}}]}`
	e := env(nil, nil, nil)
	in := map[string]any{"placed": "2026-12-01T12:00:00Z"}
	for _, c := range []struct {
		rec  map[string]any
		want bool
	}{{in, true}, {map[string]any{"placed": "2026-11-29T11:59:59Z"}, false}, {map[string]any{"placed": "2026-12-02T12:00:00Z"}, true}, {map[string]any{"placed": "2026-12-02T12:00:01Z"}, false}} {
		if ok, err := judge(t, doc, e, c.rec); err != nil || ok != c.want {
			t.Errorf("%v: %v (%v), want %v", c.rec, ok, err, c.want)
		}
	}
	n, _ := ParseNode([]byte(doc))
	a, err1 := n.Bind(e)
	time.Sleep(2 * time.Millisecond)
	b, err2 := n.Bind(e)
	if err1 != nil || err2 != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("two binds of one instant differ: %v %v", err1, err2)
	}
	later := e
	later.At = at.Add(time.Hour)
	if c, _ := n.Bind(later); reflect.DeepEqual(a, c) {
		t.Error("another instant binds the same filter")
	}
}

// A bound condition is not cached: the environment of every call is read again.
func TestBindReadsTheEnvironmentEveryTime(t *testing.T) {
	doc := `{"field": "region", "eq": {"ref": "$actor.region"}}`
	rec := map[string]any{"region": "eu"}
	for i, c := range []struct {
		actor string
		want  bool
	}{{"eu", true}, {"us", false}, {"eu", true}} {
		if ok, err := judge(t, doc, env(map[string]any{"region": c.actor}, nil, nil), rec); err != nil || ok != c.want {
			t.Errorf("call %d: %v (%v), want %v", i, ok, err, c.want)
		}
	}
}

// Decimals compare exactly: 1.0 and 1.00 are one value, 500.00 is not 500.01, and no float is on the way; instants compare as
// instants, whatever their zone.
func TestDecimalsAndInstantsCompareExactly(t *testing.T) {
	e := env(map[string]any{"amount": "1.0", "placed": "2026-12-02T19:00:00+07:00"}, nil, nil)
	for _, c := range []struct {
		doc  string
		rec  map[string]any
		want bool
	}{
		{`{"field": "amount", "eq": 1.0}`, map[string]any{"amount": "1.00"}, true},
		{`{"field": "amount", "eq": {"ref": "$actor.amount"}}`, map[string]any{"amount": "1.00"}, true},
		{`{"field": "amount", "eq": 0.10}`, map[string]any{"amount": "0.10"}, true},
		{`{"field": "amount", "gt": 0.3}`, map[string]any{"amount": "0.30"}, false},
		{`{"field": "amount", "lt": 9007199254740993.5}`, map[string]any{"amount": "9007199254740993.40"}, true},
		{`{"field": "placed", "eq": {"ref": "$actor.placed"}}`, map[string]any{"placed": "2026-12-02T12:00:00Z"}, true},
		{`{"field": "placed", "eq": "2026-12-02T20:00:00+08:00"}`, map[string]any{"placed": "2026-12-02T12:00:00Z"}, true},
	} {
		if ok, err := judge(t, c.doc, e, c.rec); err != nil || ok != c.want {
			t.Errorf("%s over %v: %v (%v), want %v", c.doc, c.rec, ok, err, c.want)
		}
	}
}

// Strings compare as bytes of the one normal form: the engine keeps every string in NFC, and a literal or a reference is read into it,
// so a decomposed e-acute is the record's composed one, on one side as on the other, and a different letter is never equal.
func TestStringsCompareAsBytes(t *testing.T) {
	composed, decomposed := "café", "café"
	e := env(map[string]any{"region": decomposed}, nil, nil)
	for _, c := range []struct {
		doc  string
		want bool
	}{
		{`{"field": "region", "eq": "` + decomposed + `"}`, true},
		{`{"field": "region", "eq": {"ref": "$actor.region"}}`, true},
		{`{"field": "region", "eq": "CAFÉ"}`, false},
		{`{"field": "region", "eq": "cafe"}`, false},
	} {
		if ok, err := judge(t, c.doc, e, map[string]any{"region": composed}); err != nil || ok != c.want {
			t.Errorf("%s: %v (%v), want %v", c.doc, ok, err, c.want)
		}
	}
}

// The world of a scope: an exists is accepted in a scope and its where is checked against the resource it asks.
func TestExistsInAScopeIsCheckedAgainstItsResource(t *testing.T) {
	d := map[string][]Field{Subject: fieldsOf(orders), ExistsSlot("share"): {{Name: "order_id", Kind: "ref"}, {Name: "user", Kind: "string"}, {Name: "secret", Kind: "string", Secret: true}}, "actor": {{Name: "id", Kind: "string"}}}
	for _, c := range []struct {
		doc  string
		mode Mode
		want []string
	}{
		{`{"exists": {"resource": "share", "field": "order_id", "where": [{"field": "user", "eq": {"ref": "$actor.id"}}]}}`, ModeScope, nil},
		{`{"exists": {"resource": "share", "field": "order_id", "where": [{"field": "user", "eq": {"ref": "$actor.id"}}]}}`, ModeFlow, []string{"/exists exists_in_flow"}},
		{`{"exists": {"resource": "share", "field": "order_id", "where": [{"field": "region", "eq": "x"}]}}`, ModeScope, []string{"/exists/where/0/field unknown_path"}},
		{`{"exists": {"resource": "share", "field": "order_id", "where": [{"field": "secret", "eq": "x"}]}}`, ModeScope, []string{"/exists/where/0/field secret_field"}},
		{`{"exists": {"resource": "share", "field": "user"}}`, ModeScope, []string{"/exists/field kind_mismatch"}},
	} {
		n, err := ParseNode([]byte(c.doc))
		if err != nil {
			t.Fatal(err)
		}
		err = n.Check(d, c.mode)
		if len(c.want) == 0 && err != nil {
			t.Errorf("%s: %v", c.doc, err)
		} else if len(c.want) > 0 {
			wantFault(t, err, c.want...)
		}
	}
}

// A hostile condition is refused at the parse, before Check or Bind see it; a document that parses is bounded, so a check of the
// largest one stays small.
func TestCheckAndBindOfTheLargestCondition(t *testing.T) {
	var subs []string
	for range 30 {
		subs = append(subs, `{"field": "owner", "in": [`+strings.TrimSuffix(strings.Repeat(`{"ref": "$actor.owner"},`, model.MaxIn), ",")+`]}`)
	}
	n, err := ParseNode([]byte(`{"any": [` + strings.Join(subs, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	e := env(map[string]any{"owner": "11111111-1111-4111-8111-111111111111"}, nil, nil)
	if err := n.Check(decl(e), ModeFlow); err != nil {
		t.Fatal(err)
	}
	c, err := n.Bind(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orders.Scope([]model.Cond{c}); err != nil {
		t.Fatalf("the largest condition does not scope: %v", err)
	}
	bad := strings.Repeat(`{"field": "nope", "eq": 1},`, 60)
	n, err = ParseNode([]byte(`{"all": [` + strings.TrimSuffix(bad, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	err = n.Check(decl(e), ModeFlow)
	var ce *Error
	if !errors.As(err, &ce) || len(ce.Faults) != 60 {
		t.Errorf("60 faults of 60 atoms, got %v", err)
	}
}

// A step that ran is read in a flow: Check accepts the path, Bind reads its output as a whole value and an output the step left NULL
// makes the condition false (no error); the same condition where the step did not run is refused, not false.
func TestAStepThatRanIsReadAndOneThatDidNotIsRefused(t *testing.T) {
	const doc = `{"field": "amount", "gt": {"ref": "$steps.calc.amount"}}`
	e := env(nil, nil, map[string]any{"amount": "100.00"})
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Check(decl(e), ModeFlow); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if got, err := judge(t, doc, e, map[string]any{"amount": "100.01"}); err != nil || !got {
		t.Errorf("a step that ran: %v %v, want true", got, err)
	}
	if got, err := judge(t, doc, env(nil, nil, map[string]any{}), map[string]any{"amount": "100.01"}); err != nil || got {
		t.Errorf("an output the step left NULL: %v %v, want false and no error", got, err)
	}
	s := e.Slots["steps.calc"]
	s.Skipped = true
	e.Slots["steps.calc"] = s
	_, err = n.Bind(e)
	wantFault(t, err, "/gt/ref step_not_run")
	delete(e.Slots, "steps.calc")
	_, err = n.Bind(e)
	wantFault(t, err, "/gt/ref step_not_run")
}
