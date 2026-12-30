// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

func TestInputOrder(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{meter})
	doc := func(inputs string) []byte {
		return outputDoc(inputs, `{"name":"n","type":"decimal"}`, `{"n":0}`, `{"key":"r","then":{"n":1}}`)
	}
	const a = `{"name":"a","value":1}`
	const b = `{"name":"b","value":{"ref":"$input.a"}}`
	for _, s := range []string{a + "," + b, `{"name":"a","type":"decimal"},` + b, `{"name":"a","value":"$input.a"}`} {
		if _, err := CheckDecisionTable(cat, "", doc(s)); err != nil {
			t.Errorf("valid: %s: %v", s, err)
		}
	}
	for _, tc := range []struct {
		inputs string
		want   []string
	}{
		{`{"name":"net","value":{"ref":"$input.qty"}},{"name":"qty","value":{"+":[1,{"ref":"$input.tax"}]}},{"name":"tax","value":{"ref":"$input.qty"}},{"name":"self","value":{"ref":"$input.self"}}`,
			[]string{"input_forward_reference /inputs/0/value/ref", "input_cycle /inputs/1/value/+/1/ref", "input_cycle /inputs/2/value/ref", "input_cycle /inputs/3/value/ref"}},
		{b + "," + a, []string{"input_forward_reference /inputs/0/value/ref"}},
		{`{"name":"a","value":{"ref":"$input.a"}}`, []string{"input_cycle /inputs/0/value/ref"}},
		{`{"name":"a","value":{"+":[{"ref":"$input.b"},{"ref":"$input.c"}]}},` + b + `,{"name":"c","value":1}`, []string{"input_cycle /inputs/0/value/+/0/ref", "input_forward_reference /inputs/0/value/+/1/ref", "input_cycle /inputs/1/value/ref"}},
	} {
		data := doc(tc.inputs)
		_, err := CheckDecisionTable(cat, "", data)
		v, ok := errors.AsType[*condition.Error](err)
		if !ok || len(v.Faults) != len(tc.want) {
			t.Errorf("%s: %v", tc.inputs, err)
			continue
		}
		for i, x := range v.Faults {
			if x.Code+" "+x.Field != tc.want[i] {
				t.Errorf("fault %d: %+v, want %s", i, x, tc.want[i])
			}
		}
		if _, err := checkSavedTable(cat, "", data); err != nil {
			t.Errorf("stored version: %v", err)
		}
	}

	_, err := CheckDecisionTable(cat, "", doc(`{"name":"qty","value":{"ref":"$input.absent"}}`))
	v, ok := errors.AsType[*condition.Error](err)
	if !ok || len(v.Faults) == 0 || v.Faults[0].Code != FaultBadValue || !strings.Contains(v.Faults[0].Detail, "unknown_path at /inputs/0/value/ref") {
		t.Errorf("unknown name: %v", err)
	}
}

func TestInputFaultsAtTheTemplateChoice(t *testing.T) {
	t.Parallel()
	j := New([]model.Resource{meter}, nil, Options{ReadyMade: func(_ string, choice any) (any, any, bool, error) {
		var made map[string]any
		err := json.Unmarshal(outputDoc(`{"name":"broken","value":{"ref":"$input.broken"}}`, `{"name":"n","type":"decimal"}`, `{"n":0}`, `{"key":"r","then":{"n":1}}`), &made)
		return made, choice, true, err
	}})
	rec := map[string]any{"table": map[string]any{"template": map[string]any{"name": "sample"}}}
	_, err := j.spec().Check(t.Context(), model.Request{Op: model.OpCreate}, map[string]any{}, rec)
	f := model.FieldErrors(err)
	if len(f) != 1 || f[0].Field != "/table/template" || f[0].Code != "input_cycle" {
		t.Fatalf("template fault: %v (%+v)", err, f)
	}
}

// The 62 uses are 62 edges. Inlining each previous term twice would
// visit more than two billion leaves just to check the last output.
func TestADoubledInputChainStaysShared(t *testing.T) {
	t.Parallel()
	items := []string{`{"name":"v0","value":1}`}
	for i := 1; i < 32; i++ {
		prev := fmt.Sprintf(`{"ref":"$input.v%d"}`, i-1)
		items = append(items, fmt.Sprintf(`{"name":"v%d","value":{"+":[%s,%s]}}`, i, prev, prev))
	}
	doc := outputDoc(strings.Join(items, ","), `{"name":"answer","type":"int"}`, `{"answer":0}`, `{"key":"double","then":{"answer":{"ref":"$input.v31"}}}`)
	j := New([]model.Resource{meter}, nil, Options{})
	if _, err := CheckDecisionTable(j.App(), "", doc); err != nil {
		t.Fatal(err)
	}
	status, answer, err := j.Evaluate(t.Context(), valueInForce(t, doc), model.Request{Actor: "ann", At: time.Now()}, "d1", EvaluateBody{})
	if err != nil || status != 200 || mustOut(answer)["answer"] != json.Number("2147483648") {
		t.Fatalf("32 inputs: %d %v %v", status, answer, err)
	}
}

func TestTableErrorKeepsBothLocations(t *testing.T) {
	t.Parallel()
	rec := map[string]any{"table": map[string]any{"rows": []any{map[string]any{"when": true}}, "template": "owners"}}
	problem := &condition.Error{Faults: []condition.Fault{{Code: FaultTooMany, Field: "/rows/0/when", Detail: "too deep"}}}
	for _, generated := range []bool{false, true} {
		err := tableErrors(problem, rec, generated)
		at, detail := "/table/rows/0/when", problem.Error()
		if generated {
			at, detail = "/table/template", "too deep"
		}
		field, ok := errors.AsType[model.FieldError](err)
		if !ok || field.Code != FaultTooMany || field.Field != at || field.Detail != detail {
			t.Errorf("generated %v: got %#v, want %q and %q", generated, err, at, detail)
		}
	}
}
