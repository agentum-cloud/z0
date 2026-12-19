// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// 18.54: a value alone, as a flow step's value and a value table's output write it. It parses with no read of records, binds on what env holds
// (every now at env.At) to a constant, NULL, one that cannot be computed, or the expression a Store computes when it reads an input that reads
// records, and its check gives the kind it computes.
func TestAValueAloneBindsAndChecks(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	decl := map[string][]Field{"input": {{Name: "qty", Kind: "int"}, {Name: "note", Kind: "string"}}, "steps.p": {{Name: "price", Kind: "decimal", Scale: 2}}}
	env := Env{At: at, Slots: map[string]Slot{
		"input":   {Fields: decl["input"], Rec: map[string]any{"qty": json.Number("3"), "note": "x"}},
		"steps.p": {Fields: decl["steps.p"], Rec: map[string]any{"price": "7.50"}},
	}}
	for _, c := range []struct {
		doc, kind string
		want      any
	}{
		{`{"*":[{"ref":"$input.qty"},{"ref":"$steps.p.price"}]}`, "decimal", "22.5"},
		{`{"now":"24h"}`, "time", model.TimeText(at.Add(24 * time.Hour))},
		{`{"ref":"$input.qty"}`, "int", "3"},
		{`{"concat":[{"ref":"$input.note"},"y"]}`, "string", "xy"},
		{`{"+":[{"ref":"$input.qty"},null]}`, "decimal", nil},
		{`7`, "decimal", "7"},
	} {
		v, err := ParseValue([]byte(c.doc))
		if err != nil {
			t.Errorf("%s: %v", c.doc, err)
			continue
		}
		e, kind, err := v.Bind(env)
		if err != nil || kind != c.kind || e.Op != model.ExprLit || e.Value != c.want {
			t.Errorf("%s binds to %+v %q %v, want %v of %s", c.doc, e, kind, err, c.want, c.kind)
		}
		if k, err := v.Check(decl); err != nil || k != c.kind {
			t.Errorf("%s checks to %q %v, want %s", c.doc, k, err, c.kind)
		}
	}
	bind := func(doc string, env Env) (*model.Expr, error) {
		v, err := ParseValue([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		e, _, err := v.Bind(env)
		return e, err
	}
	if e, err := bind(`{"/":[300,0]}`, env); err != nil || e.Op != model.ExprFail {
		t.Errorf("a division by zero: %+v %v, want one that cannot be computed", e, err)
	}
	if _, err := bind(`{"*":[{"ref":"$input.note"},2]}`, env); err == nil {
		t.Error("a text under * binds")
	}
	if _, err := bind(`{"now":"1h"}`, Env{Slots: env.Slots}); err == nil {
		t.Error("a value binds with no instant")
	}
	// a value that reads an input that reads records is the expression a Store computes
	reads := Env{At: at, Inputs: []Input{{Name: "c", Value: Value{Kind: Aggregate, Fn: "count", Resource: "meter"}}},
		Slots: map[string]Slot{ResourceSlot("meter"): {Fields: []Field{{Name: "amount", Kind: "int"}}}}}
	if e, err := bind(`{"*":[{"ref":"$input.c"},2]}`, reads); err != nil || e.Closed() || e.Op != model.ExprMul || e.Args[0].Op != model.ExprAgg {
		t.Errorf("a term over a count: %+v %v, want the product the store computes", e, err)
	}
	for _, doc := range []string{`{"count":{"resource":"meter"}}`, `{"values":{"resource":"meter","field":"amount"}}`, `{"exists":{"resource":"meter"}}`, `{"x":1}`, `null`} {
		var ce *Error
		if _, err := ParseValue([]byte(doc)); !errors.As(err, &ce) {
			t.Errorf("%s parses as a value alone: %v", doc, err)
		}
	}
	if k, err := (Value{Kind: Ref, Slot: "input", Field: "nope"}).Check(decl); err == nil || k != "" {
		t.Errorf("a ref to no field checks: %q %v", k, err)
	}
	if k, err := (Value{Kind: Ref, Slot: InputSlot, Field: "c"}).Check(map[string][]Field{ResourceSlot("meter"): nil}, reads.Inputs...); err != nil || k != "decimal" {
		t.Errorf("a ref to a computed input checks to %q %v, want a decimal", k, err)
	}
	var ce *Error
	if _, err := ParseValue([]byte(`{`)); !errors.As(err, &ce) || len(ce.Faults) != 1 || ce.Faults[0].Code != FaultInvalidJSON {
		t.Errorf("a value that is no JSON: %v, want its one fault", err)
	}
}

// 18.54 item 3: an input the caller gives is {"name", "type"}: a NULL of that kind until it is given, so a check reads its kind (an id is a
// ref, which takes no order), and it is written back as it was read.
func TestAnInputOfAKind(t *testing.T) {
	t.Parallel()
	in, err := ParseInputs([]byte(`[{"name":"t","type":"time"},{"name":"who","type":"ref"},{"name":"x","value":{"ref":"$input.t"}}]`))
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := InputKinds(nil, in)
	if err != nil || kinds["t"] != "time" || kinds["who"] != "ref" || kinds["x"] != "time" {
		t.Errorf("the kinds %v %v", kinds, err)
	}
	if b, err := json.Marshal(in); err != nil || !strings.HasPrefix(string(b), `[{"name":"t","type":"time"},{"name":"who","type":"ref"},{"name":"x","value":`) {
		t.Errorf("written back as %s %v", b, err)
	}
	later, _ := ParseNode([]byte(`{"field":"created_at","gt":{"ref":"$input.t"}}`))
	if err := later.Check(map[string][]Field{}, in...); err != nil {
		t.Errorf("a time input compared with a time: %v", err)
	}
	ordered, _ := ParseNode([]byte(`{"field":"$input.who","lt":"x"}`))
	if err := ordered.Check(map[string][]Field{}, in...); err == nil {
		t.Error("an id under lt checks")
	}
	for doc, field := range map[string]string{
		`[{"name":"t","type":"nope"}]`:          "/0/type",
		`[{"name":"t","type":5}]`:               "/0/type",
		`[{"name":"t","type":"int","value":1}]`: "/0",
		`[{"name":"t"}]`:                        "/0",
		`[{"value":1}]`:                         "/0",
	} {
		var ce *Error
		if _, err := ParseInputs([]byte(doc)); !errors.As(err, &ce) || len(ce.Faults) != 1 || ce.Faults[0].Field != field {
			t.Errorf("%s: %v, want one fault at %s", doc, err, field)
		}
	}
	// a literal an evaluate gives carries its kind too, and is written as its value
	if b, err := json.Marshal(Input{Name: "n", Value: Value{Kind: Literal, Text: "3", Typ: "int"}}); err != nil || string(b) != `{"name":"n","value":3}` {
		t.Errorf("a given literal is written as %s %v", b, err)
	}
}
