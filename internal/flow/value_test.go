// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// valueEnv is what a step reads at at: the input (qty 3, zero 0), the step p that completed (price 7, an empty note, a text where its
// declaration says a number), the step s that was skipped, and no item.
func valueEnv(at time.Time) condition.Env {
	return condition.Env{At: at, Slots: map[string]condition.Slot{
		"input": {Fields: []condition.Field{{Name: "qty", Kind: "int"}, {Name: "zero", Kind: "int"}},
			Rec: map[string]any{"qty": json.Number("3"), "zero": json.Number("0")}},
		"steps.p": {Fields: []condition.Field{{Name: "price", Kind: "int"}, {Name: "note", Kind: "int"}, {Name: "bad", Kind: "int"}},
			Rec: map[string]any{"price": json.Number("7"), "bad": "abc"}},
		"steps.s": {Fields: []condition.Field{{Name: "x", Kind: "int"}}, Skipped: true},
	}}
}

// FlowSteps v5: a value of a step is a literal, {"literal": x}, a reference or a term of the one grammar, by one rule: an
// object is a term unless it is {"literal": x} alone. A term computes on what the step reads, its now the step's instant; one that cannot be
// computed (a division by zero: T3; a text where a number is declared, met at run time: T5; a step that did not complete: D1) is not ok, never a
// default, and a term over an empty field of a step that completed is NULL, sent as null (T4, D1).
// Law: FlowSteps.uncomputable_value_is_incident
// Law: FlowSteps.value_reads_not_run_incident
func TestAValueIsALiteralAReferenceOrATerm(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 19, 10, 0, 0, 123456000, time.UTC)
	env := valueEnv(at)
	for _, c := range []struct {
		name    string
		value   any
		decimal bool
		want    any
		ok      bool
	}{
		{"a literal", json.Number("5"), false, json.Number("5"), true},
		{"a text", "abc", false, "abc", true},
		{"a literal object", map[string]any{"literal": map[string]any{"ref": "x"}}, false, map[string]any{"ref": "x"}, true},
		{"a literal text with a $", map[string]any{"literal": "$input.qty"}, false, "$input.qty", true},
		{"a literal and more", map[string]any{"literal": json.Number("5"), "x": json.Number("1")}, false, nil, false},
		{"a reference, as stored", "$input.qty", false, json.Number("3"), true},
		{"a reference to a step", "$steps.p.price", false, json.Number("7"), true},
		{"a reference to an empty field", "$steps.p.note", false, nil, true},
		{"a reference to a skipped step", "$steps.s.x", false, nil, false},
		{"a reference to no step", "$steps.none.x", false, nil, false},
		{"an item outside a body", "$item.x", false, nil, false},
		{"not a reference", "$input", false, nil, false},
		{"the order story (T1)", map[string]any{"*": []any{map[string]any{"ref": "$input.qty"}, map[string]any{"ref": "$steps.p.price"}}}, false, json.Number("21"), true},
		{"to a decimal field", map[string]any{"*": []any{map[string]any{"ref": "$input.qty"}, json.Number("2.5")}}, true, "7.5", true},
		{"a ref term to a decimal field", map[string]any{"ref": "$input.qty"}, true, "3", true},
		{"a division by zero (T3)", map[string]any{"/": []any{json.Number("300"), map[string]any{"ref": "$input.zero"}}}, false, nil, false},
		{"a text under * at run time (T5)", map[string]any{"*": []any{map[string]any{"ref": "$steps.p.bad"}, json.Number("2")}}, false, nil, false},
		{"a term over a skipped step (D1)", map[string]any{"*": []any{map[string]any{"ref": "$steps.s.x"}, json.Number("2")}}, false, nil, false},
		{"a term over an empty field (T4)", map[string]any{"*": []any{map[string]any{"ref": "$steps.p.note"}, json.Number("2")}}, false, nil, true},
		{"the step's instant", map[string]any{"now": "24h"}, false, model.TimeText(at.Add(24 * time.Hour)), true},
		{"no term", map[string]any{"nope": json.Number("1")}, false, nil, false},
		{"a read of records", map[string]any{"count": map[string]any{"resource": "payout"}}, false, nil, false},
	} {
		got, ok := Value(c.value, c.decimal, env)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %#v %v, want %#v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// 18.54: the values of a call go as the field they go to takes them: a computed number as a JSON number, and as the text of a decimal to a
// decimal field; an each's filters too. One that cannot be computed fails the whole call.
func TestValuesGoAsTheirFieldTakesThem(t *testing.T) {
	t.Parallel()
	o := Ops{newCatalogue([]model.Resource{{Name: "price", Plural: "prices", Fields: []model.Field{
		{Name: "amount", Type: model.Decimal, Precision: 12, Scale: 2, Filter: true}, {Name: "qty", Type: model.Int}}}}, nil)}
	two := map[string]any{"*": []any{map[string]any{"ref": "$input.qty"}, json.Number("2")}}
	got, ok := o.Values("create_price", map[string]any{"amount": two, "qty": two}, valueEnv(time.Now()))
	if want := map[string]any{"amount": "6", "qty": json.Number("6")}; !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("the values %#v %v, want %#v", got, ok, want)
	}
	// 19.9: an each's range filter goes as its field takes a value: the text of a decimal
	got, ok = o.Values("list_prices", map[string]any{"amount_gte": two}, valueEnv(time.Now()))
	if want := map[string]any{"amount_gte": "6"}; !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("a range filter %#v %v, want %#v", got, ok, want)
	}
	if _, ok := o.Values("create_price", map[string]any{"amount": two, "qty": "$steps.s.x"}, valueEnv(time.Now())); ok {
		t.Error("a call with a value that cannot be computed is sent")
	}
}

// At the save: a term of a value is checked as "the field is equal to it" is (it reads what the step can read, its kind
// fits the field) and reads no record: an aggregate (T6), exists, values, path and a field of a record are refused at its pointer. {"literal": x}
// is x: an object or a list is a value of a JSON field alone, and an object with an operator key in a JSON field is a term unless it is
// written {"literal": ...}.
// Law: FlowSteps.value_reads_no_store
func TestAValueTermIsCheckedAtTheSave(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{
		{Name: "refund_request", Plural: "refund_requests", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "note", Type: model.String}}},
		{Name: "ticket", Plural: "tickets", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "meta", Type: model.JSON, Optional: true}}},
	}, nil)
	for name, x := range map[string]struct{ body, fault string }{
		"a product":                {`{"amount":{"*":[{"ref":"$input.amount"},2]}}`, ""},
		"a literal number":         {`{"amount":{"literal":5}}`, ""},
		"a literal object to json": {`{"meta":{"literal":{"ref":"x"}}}`, ""},
		"a literal list to json":   {`{"meta":{"literal":[1,2]}}`, ""},
		"an operator key in json":  {`{"meta":{"ref":"x"}}`, "bad_reference"},
		"a literal scalar to json": {`{"meta":{"literal":5}}`, ""},
		// L3: no term, no reference and no bare scalar goes into a json field: {"literal": x} alone does (docs/flow.md, "Values")
		"a term into json":        {`{"meta":{"ref":"$input.amount"}}`, condition.FaultKindMismatch},
		"a product into json":     {`{"meta":{"*":[{"ref":"$input.amount"},2]}}`, condition.FaultKindMismatch},
		"a reference into json":   {`{"meta":"$input.amount"}`, condition.FaultKindMismatch},
		"a scalar into json":      {`{"meta":5}`, condition.FaultKindMismatch},
		"a literal object to int": {`{"amount":{"literal":{"a":1}}}`, faultWrongType},
		"a literal text to int":   {`{"amount":{"literal":"x"}}`, condition.FaultKindMismatch},
		"a literal and more":      {`{"amount":{"literal":5,"x":1}}`, condition.FaultNotScalar},
		"a text under *":          {`{"amount":{"*":[{"ref":"$input.note"},2]}}`, condition.FaultKindMismatch},
		"a count (T6)":            {`{"amount":{"count":{"resource":"ticket"}}}`, condition.FaultNotScalar},
		"an exists (T6)":          {`{"amount":{"exists":{"resource":"ticket"}}}`, condition.FaultNotScalar},
		"values":                  {`{"amount":{"values":{"resource":"ticket","field":"amount"}}}`, condition.FaultNotScalar},
		"a path":                  {`{"amount":{"path":{"resource":"ticket","edge":"id","from":"x"}}}`, condition.FaultNotScalar},
		"a field of a record":     {`{"amount":{"ref":"$record.amount"}}`, condition.FaultBadReference},
		"a null":                  {`{"amount":null}`, faultWrongType},
	} {
		def := `{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"s","operationId":"create_ticket","requestBody":` + x.body + `}]}`
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		if x.fault == "" {
			if len(errs) > 0 {
				t.Errorf("%s: refused %v", name, errs)
			}
			continue
		}
		at := "/definition/steps/0/requestBody/" + strings.Split(strings.TrimPrefix(x.body, `{"`), `"`)[0]
		if len(errs) == 0 || errs[0].Code != x.fault || errs[0].Field != at {
			t.Errorf("%s: %+v, want %s at %s", name, errs, x.fault, at)
		}
	}
}

// 18.54 D2: the instant a row keeps is read back as the instant it was decided at; a row with none reads the zero instant.
func TestDecidedAtIsTheRowsInstant(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 19, 10, 0, 0, 123456000, time.UTC)
	if got := DecidedAt(map[string]any{FieldDecidedAt: model.TimeText(at)}); !got.Equal(at) {
		t.Errorf("the instant %v, want %v", got, at)
	}
	if got := DecidedAt(map[string]any{}); !got.IsZero() {
		t.Errorf("a row with no instant: %v", got)
	}
}
