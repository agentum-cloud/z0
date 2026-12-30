// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The parse, check and bound tests of expressions; the judging tests run on PostgreSQL in internal/postgres (suite_*_test.go).

package condition

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

var (
	approvals = model.Resource{Name: "approval", Fields: []model.Field{
		{Name: "refund", Type: model.Ref, Target: "refund", Optional: true},
		{Name: "n", Type: model.Int, Optional: true},
		{Name: "pin", Type: model.Int, Secret: true, Optional: true},
	}}
	refunds = model.Resource{Name: "refund", Fields: []model.Field{
		{Name: "amount", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true},
		{Name: "limit", Type: model.Int, Optional: true},
	}}
)

func exprEnv(inputs []Input) Env {
	return Env{At: at, Inputs: inputs, Slots: map[string]Slot{
		Subject:                  {Fields: FieldsOf(refunds)},
		ResourceSlot("approval"): {Fields: FieldsOf(approvals)},
		"request":                {Fields: []Field{{Name: "writers", Kind: "[]string"}}, Rec: map[string]any{"writers": []any{"a", "b"}}},
	}}
}

const isNull = `{"field":"$input.x","eq":null}`

func TestExprRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ inputs, doc, code string }{
		"aggregate in a row":   {`[]`, `{"field":"amount","eq":{"count":{"resource":"approval"}}}`, FaultNotScalar},
		"aggregate in a where": {`[{"name":"x","value":{"count":{"resource":"approval","where":{"field":"n","eq":{"count":{"resource":"approval"}}}}}}]`, isNull, FaultNotScalar},
		"unknown input":        {`[]`, isNull, FaultUnknownPath},
		"secret aggregated":    {`[{"name":"x","value":{"sum":{"resource":"approval","field":"pin"}}}]`, isNull, FaultSecretField},
		"sum of a ref":         {`[{"name":"x","value":{"sum":{"resource":"approval","field":"refund"}}}]`, isNull, FaultKindMismatch},
		"a string added":       {`[{"name":"x","value":{"+":[{"ref":"$record.id"},1]}}]`, isNull, FaultKindMismatch},
		"record outside":       {`[]`, `{"field":"amount","eq":{"+":[{"ref":"$record.limit"},1]}}`, FaultBadReference},
		"number with a string": {`[{"name":"x","value":"a"}]`, `{"field":"amount","eq":{"ref":"$input.x"}}`, FaultKindMismatch},
		"count with a field":   {`[{"name":"x","value":{"count":{"resource":"approval","field":"n"}}}]`, isNull, FaultUnknownKey},
		"an input twice":       {`[{"name":"x","value":1},{"name":"x","value":2}]`, isNull, FaultDuplicateKey},
		"one operand":          {`[{"name":"x","value":{"+":[1]}}]`, isNull, FaultWrongType},
	} {
		in, err := ParseInputs([]byte(tc.inputs))
		var n Node
		if err == nil {
			n, err = ParseNode([]byte(tc.doc))
		}
		if err == nil {
			err = n.Check(decl(exprEnv(nil)), in...)
		}
		if err == nil || !strings.Contains(strings.Join(codes(err), " "), tc.code) {
			t.Errorf("%s: %v (want %s)", name, err, tc.code)
		}
	}
}

// An input read twice by the next one doubles the tree: the scope's bound refuses it, and bind does not walk it.
func TestExprBounds(t *testing.T) {
	t.Parallel()
	in := []Input{{Name: "a0", Value: Value{Kind: Ref, Slot: RecordSlot, Field: "limit"}}}
	prev := "a0"
	for i := range 60 {
		name := "a" + strings.Repeat("x", i+1)
		r := Value{Kind: Ref, Slot: InputSlot, Field: prev}
		in, prev = append(in, Input{Name: name, Value: Value{Kind: Arith, Fn: "*", Args: []Value{r, r}}}), name
	}
	c, err := Node{Field: "$input." + prev, Atom: Atom{Op: model.Eq, Vals: []Value{{Kind: Literal, Text: "1"}}}}.Bind(exprEnv(in))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := refunds.Scope([]model.Cond{c}); err == nil {
		t.Fatal("a tree of 2^60 nodes was accepted")
	}
}

func TestOnlyNamedInputsCanBeDuplicates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		doc       string
		duplicate bool
	}{
		{`[{"value":1},{"value":2}]`, false},
		{`[{"name":"x","value":1},{"name":"x","value":2}]`, true},
	} {
		_, err := ParseInputs([]byte(tc.doc))
		if err == nil || hasCode(faultsOf(err), FaultDuplicateKey) != tc.duplicate {
			t.Errorf("inputs %s: %v, want duplicate=%t", tc.doc, err, tc.duplicate)
		}
	}
}

func TestInputsRoundTrip(t *testing.T) {
	t.Parallel()
	doc := `[{"name":"x","value":{"mean":{"resource":"approval","field":"n","where":{"field":"n","eq":{"+":[null,{"now":"-1h"}]}}}}},{"name":"y","value":null}]`
	in, err := ParseInputs([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(in); string(b) != doc {
		t.Fatalf("round trip: %s", b)
	}
}

// TestTheAggregatesAreReadByTheirNames: a stored table names each read of records by its letters, which docs/stability.md promises.
func TestTheAggregatesAreReadByTheirNames(t *testing.T) {
	t.Parallel()
	for _, value := range []string{
		`{"count":{"resource":"approval"}}`,
		`{"sum":{"resource":"approval","field":"n"}}`,
		`{"min":{"resource":"approval","field":"n"}}`,
		`{"max":{"resource":"approval","field":"n"}}`,
		`{"mean":{"resource":"approval","field":"n"}}`,
		`{"median":{"resource":"approval","field":"n"}}`,
		`{"values":{"resource":"approval","field":"n"}}`,
		`{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$record.folder_id"}}}`,
	} {
		doc := `[{"name":"x","value":` + value + `}]`
		in, err := ParseInputs([]byte(doc))
		if err != nil {
			t.Errorf("%s: %v", value, err)
			continue
		}
		if b, err := json.Marshal(in); err != nil || string(b) != doc {
			t.Errorf("%s is written back as %s %v", value, b, err)
		}
	}
}
