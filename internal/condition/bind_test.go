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
	{Name: "email", Type: model.Email, Optional: true},
	{Name: "status", Type: model.String, Enum: []string{"open", "done"}, Optional: true},
	{Name: "placed", Type: model.Time, Optional: true},
	{Name: "flag", Type: model.Bool, Optional: true},
	{Name: "due", Type: model.Date, Optional: true},
	{Name: "owner", Type: model.Ref, Target: "order", Optional: true},
	{Name: "pin", Type: model.String, Secret: true, Optional: true},
	{Name: "data", Type: model.JSON, Optional: true},
}}

var at = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// env is an environment whose actor, trigger and step calc hold the given records, all declared as an order is.
func env(actor, trigger, calc map[string]any) Env {
	d := FieldsOf(orders)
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
	if err := n.Check(decl(e)); err != nil {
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
	t.Parallel()
	e := env(map[string]any{"region": "eu", "pin": "1234"}, map[string]any{"amount": "12.50", "data": map[string]any{"a": 1}}, nil)
	for _, c := range []struct {
		name, doc string
		check     bool // the fault is found by Check, else by Bind
		want      []string
	}{
		{"an undeclared field", `{"field": "nope", "eq": 1}`, true, []string{"/field unknown_path"}},
		{"an undeclared slot", `{"field": "region", "eq": {"ref": "$ghost.region"}}`, true, []string{"/eq/ref unknown_path"}},
		{"an undeclared referenced field", `{"field": "region", "eq": {"ref": "$actor.ghost"}}`, true, []string{"/eq/ref unknown_path"}},
		{"an undeclared step", `{"field": "region", "eq": {"ref": "$steps.calc.region"}}`, true, []string{"/eq/ref unknown_path"}},
		{"a Secret field tested", `{"field": "pin", "eq": "1"}`, true, []string{"/field secret_field"}},
		{"a Secret reference", `{"field": "region", "eq": {"ref": "$actor.pin"}}`, true, []string{"/eq/ref secret_field"}},
		{"a Secret in a list", `{"field": "owner", "in": ["11111111-1111-4111-8111-111111111111", {"ref": "$actor.pin"}]}`, true, []string{"/in/1/ref secret_field"}},
		{"a kind that differs", `{"field": "count", "eq": {"ref": "$actor.region"}}`, true, []string{"/eq/ref kind_mismatch"}},
		{"now on a string", `{"field": "region", "eq": {"now": "1h"}}`, true, []string{"/eq kind_mismatch"}},
		{"a string literal for an int", `{"field": "count", "eq": "5"}`, true, []string{"/eq kind_mismatch"}},
		{"a number literal for a string", `{"field": "region", "eq": 5}`, true, []string{"/eq kind_mismatch"}},
		{"a text that is no decimal", `{"field": "amount", "gt": "abc"}`, true, []string{"/gt kind_mismatch"}},
		{"a fraction for an int", `{"field": "count", "eq": 1.5}`, true, []string{"/eq kind_mismatch"}},
		{"a number literal for an instant", `{"field": "placed", "gt": 5}`, true, []string{"/gt kind_mismatch"}},
		{"a text that is no instant", `{"field": "placed", "gt": "yesterday"}`, true, []string{"/gt kind_mismatch"}},
		{"a text for a bool", `{"field": "flag", "eq": "true"}`, true, []string{"/eq kind_mismatch"}},
		{"a number literal for a date", `{"field": "due", "eq": 5}`, true, []string{"/eq kind_mismatch"}},
		{"a range on a string", `{"field": "region", "gt": "a"}`, true, []string{"/gt kind_mismatch"}},
		{"an in on an amount", `{"field": "amount", "in": ["1.00"]}`, true, []string{"/in kind_mismatch"}},
		{"a decimal over the scale", `{"field": "amount", "eq": 500.001}`, true, []string{"/eq scale_exceeded"}},
		{"a JSON field", `{"field": "data", "eq": "x"}`, true, []string{"/field kind_mismatch"}},
		{"every fault, not the first", `{"any": [{"field": "nope", "eq": 1}, {"field": "pin", "eq": 1}]}`, true, []string{"/any/0/field unknown_path", "/any/1/field secret_field"}},
		{"an object value", `{"field": "amount", "eq": {"ref": "$trigger.data"}}`, true, []string{"/eq/ref kind_mismatch"}},
		{"a decimal ref over the scale", `{"field": "amount", "eq": {"ref": "$trigger.amount"}}`, false, nil}, // 12.50 fits: the control of the next row
	} {
		t.Run(c.name, func(t *testing.T) {
			n, err := ParseNode([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			err = n.Check(decl(e))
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

// in and not_in over a literal list of a plain string are the any of eq and the all of ne over the same values, on every record; the
// other kinds that have no list stay refused.
func TestInOverPlainStringsIsTheAnyOfEq(t *testing.T) {
	t.Parallel()
	for _, rec := range []map[string]any{{"region": "A"}, {"region": "C"}, {"region": nil}, {}} {
		for doc, as := range map[string]string{
			`{"field": "region", "in": ["A", "B"]}`:     `{"any": [{"field": "region", "eq": "A"}, {"field": "region", "eq": "B"}]}`,
			`{"field": "region", "not_in": ["A", "B"]}`: `{"all": [{"field": "region", "ne": "A"}, {"field": "region", "ne": "B"}]}`,
		} {
			e := env(map[string]any{}, map[string]any{}, nil)
			got, err := judge(t, doc, e, rec)
			if err != nil {
				t.Fatalf("%s on %v: %v", doc, rec, err)
			}
			if want, err := judge(t, as, e, rec); err != nil || got != want {
				t.Errorf("%s on %v is %v, the any is %v (%v)", doc, rec, got, want, err)
			}
		}
	}
	e := env(map[string]any{}, map[string]any{}, nil)
	for _, doc := range []string{`{"field": "count", "in": [1, 2]}`, `{"field": "placed", "in": ["2026-01-01T00:00:00Z"]}`} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		wantFault(t, n.Check(decl(e)), "/in kind_mismatch")
	}
}

// in and not_in take an Email as they take a string: each literal is read as its normal form at save, so a mixed-case literal matches the
// stored lower-case address (the same values go to PostgreSQL), and a literal that is not an address is refused at save. A reference in the
// list stays refused (it can be NULL), and an Email is still not compared with a String.
func TestInOverEmailsReadsEachLiteralAsAnEmail(t *testing.T) {
	t.Parallel()
	e := env(map[string]any{}, map[string]any{}, nil)
	for _, c := range []struct {
		doc  string
		rec  map[string]any
		want bool
	}{
		{`{"field": "email", "in": ["Ann@X.com", "bob@x.com"]}`, map[string]any{"email": "ann@x.com"}, true},
		{`{"field": "email", "in": ["Ann@X.com"]}`, map[string]any{"email": "cy@x.com"}, false},
		{`{"field": "email", "not_in": ["Ann@X.com"]}`, map[string]any{"email": "ann@x.com"}, false},
		{`{"field": "email", "not_in": ["Ann@X.com"]}`, map[string]any{"email": "cy@x.com"}, true},
	} {
		if got, err := judge(t, c.doc, e, c.rec); err != nil || got != c.want {
			t.Errorf("%s on %v is %v (%v), want %v", c.doc, c.rec, got, err, c.want)
		}
	}
	for doc, want := range map[string]string{
		`{"field": "email", "in": ["Ann@X.com", "not an address"]}`:        "/in/1 kind_mismatch",
		`{"field": "email", "in": ["ann@x.com", {"ref": "$actor.email"}]}`: "/in kind_mismatch",
		`{"field": "email", "in": [5]}`:                                    "/in/0 kind_mismatch",
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if got := codes(n.Check(decl(e))); !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("%s: faults %q, want %q", doc, got, want)
		}
	}
}

// A Bind refuses on the values it finds, as an error of the run and never as a false: a step that did not run, a value of another
// kind than the declaration says (a release may have changed a type), an object or a list, a Secret declared now, a decimal over
// the scale.
func TestBindRefuses(t *testing.T) {
	t.Parallel()
	base := func() Env {
		return env(map[string]any{"region": "eu", "amount": "1.00"}, map[string]any{}, map[string]any{"amount": "2.00"})
	}
	skipped := base()
	skipped.Slots["steps.calc"] = Slot{Fields: FieldsOf(orders), Skipped: true}
	absent := base()
	delete(absent.Slots, "steps.calc")
	changed := base() // the actor's count is declared an int and holds text
	changed.Slots["actor"] = Slot{Fields: FieldsOf(orders), Rec: map[string]any{"count": "seven"}}
	listy := base()
	listy.Slots["actor"] = Slot{Fields: FieldsOf(orders), Rec: map[string]any{"region": []any{"eu"}}}
	objy := base()
	objy.Slots["actor"] = Slot{Fields: FieldsOf(orders), Rec: map[string]any{"region": map[string]any{"a": 1}}}
	wide := base()
	wide.Slots["actor"] = Slot{Fields: FieldsOf(orders), Rec: map[string]any{"amount": "500.001"}}
	wideNum := base()
	wideNum.Slots["actor"] = Slot{Fields: FieldsOf(orders), Rec: map[string]any{"amount": "1.000"}} // trailing zeros are no digits
	secretNow := base()
	d := FieldsOf(orders)
	for i := range d {
		if d[i].Name == "region" {
			d[i].Secret = true // a release made it Secret
		}
	}
	secretNow.Slots["actor"] = Slot{Fields: d, Rec: map[string]any{"region": "eu"}}
	flow := base()
	flow.Slots[ResourceSlot("order")] = Slot{Fields: FieldsOf(orders)}
	for _, c := range []struct {
		name, doc string
		env       Env
		want      []string // none: it binds
	}{
		{"a skipped step is undetermined", `{"field": "amount", "eq": {"ref": "$steps.calc.amount"}}`, skipped, nil},
		{"a step that is absent is undetermined", `{"field": "amount", "eq": {"ref": "$steps.calc.amount"}}`, absent, nil},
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
	n, _ := ParseNode([]byte(`{"field":"flag","eq":true}`))
	if _, err := n.Bind(Env{}); err == nil {
		t.Error("an environment with no instant binds")
	}
}

// A NULL from a step that ran binds to a condition that is never true, never a value of Go's zero kind, and a NULL in an in list matches
// nothing; a declared field absent from a record is NULL too.
func TestNullBindsNull(t *testing.T) {
	t.Parallel()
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
		// neither it nor its negation holds, of a record of zero values and of one whose fields are NULL too: a NULL equals no other
		for _, c := range []string{doc, `{"not": ` + doc + `}`} {
			for _, r := range []map[string]any{rec, {}} {
				if ok, err := judge(t, c, e, r); err != nil || ok {
					t.Errorf("%s judges %v (%v) the record %v, want false", c, ok, err, r)
				}
			}
		}
	}
	// each of the six comparisons, the NULL on its right, on its left and on both sides: neither it nor its negation holds
	zero, five := map[string]any{"count": json.Number("5")}, json.Number("5")
	for _, op := range []string{"eq", "ne", "gt", "gte", "lt", "lte"} {
		doc := `{"field": "count", "` + op + `": {"ref": "$actor.count"}}`
		for side, c := range map[string]struct{ actor, rec map[string]any }{
			"right": {nil, zero}, "left": {map[string]any{"count": five}, map[string]any{}}, "both": {nil, map[string]any{}},
		} {
			for _, d := range []string{doc, `{"not": ` + doc + `}`} {
				if ok, err := judge(t, d, env(c.actor, nil, nil), c.rec); err != nil || ok {
					t.Errorf("%s with a NULL %s: %v (%v), want it to hold nowhere", d, side, ok, err)
				}
			}
		}
		is, err := judge(t, doc, env(map[string]any{"count": five}, nil, nil), zero)
		if not, err2 := judge(t, `{"not": `+doc+`}`, env(map[string]any{"count": five}, nil, nil), zero); err != nil || err2 != nil || is == not {
			t.Errorf("%s of two numbers is %v and its negation %v (%v, %v)", doc, is, not, err, err2)
		}
	}
	for doc, want := range map[string]bool{`{"field": "region", "eq": null}`: true, `{"field": "region", "ne": null}`: false} { // the two that ask for it
		if ok, err := judge(t, doc, e, map[string]any{}); err != nil || ok != want {
			t.Errorf("%s of a NULL: %v (%v), want %v", doc, ok, err, want)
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// TestAnInWithAReferenceNeedsAClosedField: beside a reference, in is for a field whose values are known (an Enum), not for a plain text.
func TestAnInWithAReferenceNeedsAClosedField(t *testing.T) {
	t.Parallel()
	d := decl(env(map[string]any{"status": "open"}, nil, nil))
	d[Subject] = append(d[Subject], FieldsOf(model.Resource{Fields: []model.Field{{Name: "origin", Type: model.String, Enum: []string{"web"}}}})...)
	for doc, ok := range map[string]bool{
		`{"field":"status","in":["done",{"ref":"$actor.status"}]}`:  true,
		`{"field":"origin","in":["web",{"ref":"$actor.status"}]}`:   true, // an Enum of one value
		`{"field":"region","in":["north",{"ref":"$actor.region"}]}`: false,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		var ce *Error
		err = n.Check(d)
		if ok && err != nil || !ok && (!errors.As(err, &ce) || ce.Faults[0].Code != FaultKindMismatch) {
			t.Errorf("%s: %v, want ok %v", doc, err, ok)
		}
	}
}

// TestCheckRefusesAValueTheEnumDoesNotHave: a save refuses it wherever an atom stands, in the where of an aggregate too, since the atom would match
// nothing without a word; Bind alone does not (a flow whose Enum lost a value matches nothing; a stored table is checked again when it is loaded).
func TestCheckRefusesAValueTheEnumDoesNotHave(t *testing.T) {
	t.Parallel()
	e := env(map[string]any{"status": "open"}, nil, nil)
	d := decl(e)
	d[ResourceSlot("order")] = FieldsOf(orders)
	bad := func(err error) bool {
		var ce *Error
		return errors.As(err, &ce) && len(ce.Faults) == 1 && ce.Faults[0].Code == FaultBadValue
	}
	for doc, ok := range map[string]bool{
		`{"field":"status","eq":"done"}`:                      true,
		`{"field":"status","eq":"gone"}`:                      false,
		`{"field":"status","in":["open","gone"]}`:             false,
		`{"not":{"field":"$actor.status","eq":"gone"}}`:       false,
		`{"field":"region","eq":"gone"}`:                      true,
		`{"field":"status","eq":{"ref":"$actor.status"}}`:     true,
		`{"any":[{"field":"status","ne":"gone"}]}`:            false,
		`{"field":"status","intersects":{"set":["gone"]}}`:    false,
		`{"field":"$actor.status","subset":{"set":["done"]}}`: true,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Check(d); ok && err != nil || !ok && !bad(err) {
			t.Errorf("%s: %v, want ok %v", doc, err, ok)
		}
		if _, err := n.Bind(e); err != nil {
			t.Errorf("%s: the bind: %v", doc, err)
		}
	}
	probe, err := ParseNode([]byte(`{"field":"count","gt":0}`))
	if err != nil {
		t.Fatal(err)
	}
	for where, ok := range map[string]bool{
		`{"field":"status","eq":"done"}`:         true,
		`{"field":"status","eq":"gone"}`:         false,
		`{"field":"$record.status","ne":"gone"}`: false,
	} {
		in, err := ParseInputs([]byte(`[{"name":"n","value":{"count":{"resource":"order","where":` + where + `}}}]`))
		if err != nil {
			t.Fatal(err)
		}
		if err := probe.Check(d, in...); ok && err != nil || !ok && !bad(err) {
			t.Errorf("a count where %s: %v, want ok %v", where, err, ok)
		}
	}
}

// A hostile condition is refused at the parse, before Check or Bind see it; a document that parses is bounded, so a check of the
// largest one stays small.
func TestCheckAndBindOfTheLargestCondition(t *testing.T) {
	t.Parallel()
	var subs []string
	for range 30 {
		subs = append(subs, `{"field": "owner", "in": [`+strings.TrimSuffix(strings.Repeat(`{"ref": "$actor.owner"},`, model.MaxIn), ",")+`]}`)
	}
	n, err := ParseNode([]byte(`{"any": [` + strings.Join(subs, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	e := env(map[string]any{"owner": "11111111-1111-4111-8111-111111111111"}, nil, nil)
	if err := n.Check(decl(e)); err != nil {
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
	err = n.Check(decl(e))
	var ce *Error
	if !errors.As(err, &ce) || len(ce.Faults) != 60 {
		t.Errorf("60 faults of 60 atoms, got %v", err)
	}
}

// A step that ran is read in a flow: Check accepts the path, Bind reads its output as a whole value and an output the step left NULL
// makes the condition false (no error); where the step did not run it binds too (undetermined).
func TestAStepThatRanIsReadAndOneThatDidNotIsUndetermined(t *testing.T) {
	t.Parallel()
	const doc = `{"field": "amount", "gt": {"ref": "$steps.calc.amount"}}`
	e := env(nil, nil, map[string]any{"amount": "100.00"})
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Check(decl(e)); err != nil {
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
	if _, err = n.Bind(e); err != nil { // undetermined, not a fault
		t.Errorf("a skipped step: %v", err)
	}
	delete(e.Slots, "steps.calc")
	if _, err = n.Bind(e); err != nil {
		t.Errorf("an absent step: %v", err)
	}
}

// triOf binds doc against e with the step calc skipped (or absent) and says the constant it folds to; the actor is in the region "eu".
func triOf(t *testing.T, doc string, absent bool) model.Tri {
	t.Helper()
	e := env(map[string]any{"region": "eu"}, map[string]any{}, map[string]any{"amount": "2.00"})
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Check(decl(e)); err != nil { // the declaration has the step
		t.Fatalf("Check: %v", err)
	}
	if absent {
		delete(e.Slots, "steps.calc")
	} else {
		s := e.Slots["steps.calc"]
		s.Skipped = true
		e.Slots["steps.calc"] = s
	}
	c, err := n.Bind(e)
	if err != nil {
		t.Fatalf("a step that did not run is a fault, not undetermined: %v", err)
	}
	v, ok := model.ConstOf(c)
	if !ok {
		t.Fatalf("%s did not fold to a constant", doc)
	}
	return v
}

const (
	stepRef  = `{"field": "amount", "eq": {"ref": "$steps.calc.amount"}}`
	actorIs  = `{"field": "$actor.region", "eq": "eu"}`
	actorNot = `{"field": "$actor.region", "eq": "us"}`
)

// A reference to a step that was skipped or never ran is undetermined, a NULL of policy.
func TestSkippedStepAloneIsUndetermined(t *testing.T) {
	t.Parallel()
	for _, absent := range []bool{false, true} {
		if got := triOf(t, stepRef, absent); got != model.TriUnknown {
			t.Errorf("absent %v: %v, want undetermined", absent, got)
		}
		if got := triOf(t, `{"all": [`+actorIs+`, `+stepRef+`]}`, absent); got != model.TriUnknown {
			t.Errorf("absent %v, all with a TRUE conjunct: %v, want undetermined", absent, got)
		}
		if got := triOf(t, `{"any": [`+actorNot+`, `+stepRef+`]}`, absent); got != model.TriUnknown {
			t.Errorf("absent %v, any with a FALSE member: %v, want undetermined", absent, got)
		}
	}
}

func TestSkippedStepInAllWithFalseIsFalse(t *testing.T) {
	t.Parallel()
	for _, absent := range []bool{false, true} {
		if got := triOf(t, `{"all": [`+actorNot+`, `+stepRef+`]}`, absent); got != model.TriFalse {
			t.Errorf("absent %v: %v, want FALSE", absent, got)
		}
	}
}

func TestSkippedStepInAnyWithTrueIsTrue(t *testing.T) {
	t.Parallel()
	for _, absent := range []bool{false, true} {
		if got := triOf(t, `{"any": [`+actorIs+`, `+stepRef+`]}`, absent); got != model.TriTrue {
			t.Errorf("absent %v: %v, want TRUE", absent, got)
		}
	}
}

// A list that holds a reference or a list input is not a list of plain strings: in and not_in over a string stay refused,
// since a member can be NULL and x IN (..NULL..) is three-valued.
func TestInOverAStringRefusesAMemberThatIsNotALiteral(t *testing.T) {
	t.Parallel()
	e := env(map[string]any{}, map[string]any{}, nil)
	for doc, want := range map[string]string{
		`{"field": "region", "in": ["A", {"ref": "$request.region"}]}`: "/in kind_mismatch",
		`{"field": "region", "not_in": [{"ref": "$request.region"}]}`:  "/not_in kind_mismatch",
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		wantFault(t, n.Check(decl(e)), want)
	}
}
