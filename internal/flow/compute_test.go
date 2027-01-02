// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestComputeImported(t *testing.T) {
	t.Parallel()
	cells := map[string]any{}
	for i := range 33 {
		cells[fmt.Sprintf("cell%d", i)] = i
	}
	many, _ := json.Marshal(cells)
	const first = `{"stepId":"b","delay":"1s"},`
	const prefix = `{"stepId":"calc","compute":`
	const c = `{"field":"$input.amount","gt":1}`
	for _, tc := range []struct{ steps, code, p string }{
		{prefix + `{"x":1},"operationId":"create_payout"}`, "one_action", "0"},
		{prefix + `{"x":1},"parameters":{}}`, "one_action", "0/parameters"},
		{prefix + `{"x":1},"outputs":{}}`, "one_action", "0/outputs"},
		{prefix + `{"x":1},"requestBody":{}}`, "one_action", "0/requestBody"},
		{prefix + `{"x":1,"x":2}}`, "duplicate_key", "0/compute/x"},
		{prefix + `{"x":1},"expect":[]}`, "one_action", "0/expect"},
		{prefix + `{"x":1},"compensate":{}}`, "one_action", "0/compensate"},
		{prefix + `{"a/b":1}}`, "bad_name", "0/compute/a~1b"},
		{prefix + `{}}`, "wrong_type", "0/compute"},
		{prefix + `{"x":{"literal":[]}}}`, "wrong_type", "0/compute/x/literal"},
		{prefix + string(many) + "}", "too_large", "0/compute"},
		{prefix + `{"x":"` + strings.Repeat("a", 65536) + `"}}`, "too_large", "0/compute"},
		{prefix + `{"x":"$steps.calc.y","y":1}}`, "unknown_path", "0/compute/x"},
		{prefix + `{"x":{"ref":"$steps.calc.x"}}}`, "unknown_path", "0/compute/x/ref"},
		{prefix + `{"x":{"ref":"$input.pin"}}}`, "secret_field", "0/compute/x/ref"},
		{prefix + `{"x":{"+":[{"ref":"$input.status"},1]}}}`, "kind_mismatch", "0/compute/x/+/0"},
		{prefix + `{"x":"$input.pin"}}`, "secret_field", "0/compute/x"},
		{prefix + `{"x":"$input.id"}},{"stepId":"read","operationId":"get_payout","parameters":{"id":"$steps.calc.x"}}`, "wrong_target", "1/parameters/id"},
		{first + `{"stepId":"b","compute":{"a":1}}`, "duplicate_name", "1/stepId"},
		{first + `{"stepId":"d","delay":"1s","when":{"field":"$steps.b.created_kind","eq":"x"}}`, "unknown_path", "1/when/field"},
		{first + `{"stepId":"d","delay":"1s","when":{"field":"$input.status","eq":{"ref":"$steps.b.created_kind"}}}`, "unknown_path", "1/when/eq/ref"},
		{prefix + `{"x":1},"when":` + c + `},{"stepId":"d","compute":{"n":{"ref":"$steps.calc.x"}},"when":{"not":` + c + `}}`, "step_never_ran", "1/compute/n/ref"},
	} {
		_, _, errs := validate([]byte(`{"trigger":{"type":"refund_request.create"},"steps":[`+tc.steps+`]}`), testCatalogue(), time.Now(), none)
		if !slices.ContainsFunc(errs, func(e model.FieldError) bool { return e.Field == base+"/steps/"+tc.p && e.Code == tc.code }) {
			t.Errorf("want %s at %s, got %+v", tc.code, tc.p, errs)
		}
	}
}

func TestComputePermutation(t *testing.T) {
	t.Parallel()
	for _, cells := range []string{`"a":9007199254740993,"b":{"literal":"$input.name"}`, `"b":{"literal":"$input.name"},"a":9007199254740993`} {
		def, _, errs := validate([]byte(`{"steps":[{"stepId":"c","compute":{`+cells+`},"end":{"field":"$steps.c.a","gt":0}},{"stepId":"d","compute":{"x":"$steps.c.a"}}]}`), testCatalogue(), time.Now(), none)
		if len(errs) != 0 || !readsStep(def, "c") {
			t.Fatalf("cells: %v", errs)
		}
		steps, err := StepsOf(def)
		if err != nil {
			t.Fatal(err)
		}
		env := NewOps(nil).Env(def, steps, Reading{}, time.Now())
		got, failed := Compute(steps[0], env)
		if failed != "" || got["a"] != json.Number("9007199254740993") || got["b"] != "$input.name" {
			t.Fatal(got, failed)
		}
	}
}

func TestComputeBoundaries(t *testing.T) {
	t.Parallel()
	const overhead = len(`{"ok":{"x":""}}`)
	limit := strings.Repeat("x", maxComputedBytes-overhead)
	s := Step{Compute: map[string]any{"x": limit}}
	env := NewOps(nil).Env(nil, nil, Reading{}, time.Now())
	out, failed := Compute(s, env)
	if failed != "" || out["x"] != limit {
		t.Fatal("exact limit refused", failed)
	}
	s.Compute["x"] = limit + "x"
	if got, name := Compute(s, env); got != nil || name != "x" {
		t.Fatal("oversized result accepted")
	}
	for _, bad := range []map[string]any{{}, {"x": nil, "extra": false}, {"x": []any{}}, {"x": limit + "x"}} {
		if s.computed(map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": bad}}) {
			t.Error("accepted a wrong outcome")
		}
	}
	for _, bad := range []map[string]any{{"cell": "absent", "code": "value"}, {"cell": "x", "code": "other"}, {"cell": "x", "code": "value", "extra": false}} {
		if s.computed(map[string]any{"status": StepFailed, "outcome": map[string]any{"no": bad}}) {
			t.Error(bad)
		}
	}
}
