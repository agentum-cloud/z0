// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A value of a record in hand that is not of its field's type is a fault at the field, whatever its shape, and never a panic; a system column
// is read as a declared one is. A Go int and a time.Time are read as the number and the instant they are.
func TestARecordInHandOfAnotherShapeIsAFault(t *testing.T) {
	t.Parallel()
	docs := map[string]string{
		"amount": `{"field":"amount","gt":1}`, "count": `{"field":"count","gt":0}`, "placed": `{"field":"placed","lte":{"now":"0s"}}`,
		"region": `{"field":"region","eq":"x"}`, "flag": `{"field":"flag","eq":true}`, "due": `{"field":"due","eq":"2026-12-01"}`,
		"created_by": `{"field":"created_by","eq":"x"}`, "version": `{"field":"version","gt":0}`, "id": `{"field":"id","eq":"11111111-1111-4111-8111-111111111111"}`,
		"created_at": `{"field":"created_at","lte":{"now":"0s"}}`,
	}
	for _, c := range []struct {
		field string
		v     any
		reads bool // the atom is judged TRUE; else it is a fault
	}{
		{"amount", 1.5, false}, {"amount", "abc", false}, {"amount", []any{"1"}, false}, {"amount", true, false}, {"amount", "1.50", true},
		{"count", float64(1), false}, {"count", "1", false}, {"count", 1.5, false}, {"count", 1, true}, {"count", json.Number("7"), true},
		{"placed", "yesterday", false}, {"placed", 5, false}, {"placed", at, true}, {"placed", "2026-12-01T00:00:00Z", true},
		{"region", []any{"x"}, false}, {"region", 5, false}, {"region", map[string]any{}, false}, {"region", "x", true},
		{"flag", "true", false}, {"flag", 1, false}, {"flag", true, true},
		{"due", 5, false}, {"due", "2026-13-45", false}, {"due", "2026-12-01", true},
		{"created_by", at, false}, {"created_by", "x", true}, {"version", "x", false}, {"version", json.Number("1"), true}, {"id", 5, false},
		{"created_at", 5, false}, {"created_at", at, true},
	} {
		n, err := ParseNode([]byte(docs[c.field]))
		if err != nil {
			t.Fatal(err)
		}
		hand := Slot{Fields: FieldsOf(orders), Rec: map[string]any{c.field: c.v}}
		got, err := n.Bind(Env{At: at, Slots: map[string]Slot{Subject: hand, RecordSlot: hand}})
		if !c.reads {
			wantFault(t, err, "/field kind_mismatch")
			continue
		}
		if v, ok := model.ConstOf(got); err != nil || !ok || v != model.TriTrue {
			t.Errorf("%s with %T %v: %v %v (%v), want TRUE", docs[c.field], c.v, c.v, v, ok, err)
		}
	}
}

// A value of a slot of another shape than its field's is a fault of the bind and never a panic; one the field's kind reads (a text for a text
// field) binds to a filter that is judged on a record.
func TestASlotValueOfAnotherShapeIsAFault(t *testing.T) {
	t.Parallel()
	for field, op := range map[string]string{"amount": "gt", "count": "gt", "placed": "gt", "region": "eq", "flag": "eq"} {
		doc := `{"field":"` + field + `","` + op + `":{"ref":"$actor.` + field + `"}}`
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []any{1.5, "abc", []any{"x"}, map[string]any{"a": 1}, time.Time{}, struct{}{}, float32(1)} {
			_, isText := v.(string)
			_, isTime := v.(time.Time)
			c, err := n.Bind(env(map[string]any{field: v}, nil, nil))
			if reads := field == "region" && isText || field == "placed" && isTime; !reads {
				want := "/" + op + "/ref " + FaultKindMismatch
				switch v.(type) {
				case []any, map[string]any:
					want = "/" + op + "/ref " + FaultNotScalar
				}
				wantFault(t, err, want)
				continue
			}
			if err != nil {
				t.Errorf("%s with %T %v: %v, want it bound", doc, v, v, err)
			} else if _, err := model.HoldsOn(orders, nil, model.Record{})(c); err != nil {
				t.Errorf("%s with %T %v gave a filter that does not judge: %v", doc, v, v, err)
			}
		}
	}
}

// A reference to $request and one to a declared $input bind as any other slot does.
func TestTheRequestAndInputSlotsBind(t *testing.T) {
	t.Parallel()
	const doc = `{"all": [{"field": "region", "eq": {"ref": "$request.action"}}, {"field": "amount", "gt": {"ref": "$input.floor"}}]}`
	e := Env{At: at, Slots: map[string]Slot{
		Subject:   {Fields: FieldsOf(orders)},
		"request": {Fields: []Field{{Name: "action", Kind: "string"}}, Rec: map[string]any{"action": "x"}},
		InputSlot: {Fields: []Field{{Name: "floor", Kind: "decimal", Scale: 2}}, Rec: map[string]any{"floor": "10.00"}},
	}}
	for _, c := range []struct {
		region, amount string
		want           bool
	}{{"x", "10.01", true}, {"x", "10.00", false}, {"y", "10.01", false}} {
		if ok, err := judge(t, doc, e, map[string]any{"region": c.region, "amount": c.amount}); err != nil || ok != c.want {
			t.Errorf("%s %s: %v (%v), want %v", c.region, c.amount, ok, err, c.want)
		}
	}
}

// An input that reads no record is a constant of the bind: the atom on it folds.
func TestAClosedInputFolds(t *testing.T) {
	t.Parallel()
	in, err := ParseInputs([]byte(`[{"name":"two","value":{"+":[1,1]}}]`))
	if err != nil {
		t.Fatal(err)
	}
	for doc, want := range map[string]model.Tri{`{"field":"$input.two","eq":2}`: model.TriTrue, `{"field":"$input.two","eq":3}`: model.TriFalse} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Check(nil, in...); err != nil {
			t.Errorf("%s: Check: %v", doc, err)
		}
		c, err := n.Bind(Env{At: at, Inputs: in})
		if got, ok := model.ConstOf(c); err != nil || !ok || got != want {
			t.Errorf("%s: %v %v (%v), want %v", doc, got, ok, err, want)
		}
	}
}
