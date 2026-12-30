// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"errors"
	"strings"
	"testing"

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
