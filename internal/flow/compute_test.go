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
	"github.com/agentum-cloud/z0/internal/versionlife"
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
		if failed != nil || got["a"] != json.Number("9007199254740993") || got["b"] != "$input.name" {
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
	if failed != nil || out["x"] != limit {
		t.Fatal("exact limit refused", failed)
	}
	s.Compute["x"] = limit + "x"
	if got, no := Compute(s, env); got != nil || len(no) != 1 || no["code"] != "too_large" {
		t.Fatal("oversized result accepted")
	}
	for _, bad := range []map[string]any{{}, {"x": nil, "extra": false}, {"x": []any{}}, {"x": limit + "x"}} {
		if s.computed(map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": bad}}) {
			t.Error("accepted a wrong outcome")
		}
	}
	for _, bad := range []map[string]any{{"cell": "x", "code": "too_large"}, {"cell": "absent", "code": "value"}, {"cell": "x", "code": "other"}, {"cell": "x", "code": "value", "extra": false}} {
		if s.computed(map[string]any{"status": StepFailed, "outcome": map[string]any{"no": bad}}) {
			t.Error(bad)
		}
	}
}

func TestComputeNumberDestinations(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{{Name: "price", Plural: "prices", Fields: []model.Field{
		{Name: "qty", Type: model.Int, Filter: true}, {Name: "cost", Type: model.Decimal, Precision: 12, Scale: 2, Filter: true},
	}}})
	for _, ref := range []string{`"$steps.a.k"`, `{"ref":"$steps.a.k"}`} {
		for _, tc := range []struct{ cell, kind, want string }{
			{"5", "int", "5"}, {`{"literal":5}`, "int", "5"}, {`{"+":[2,1]}`, "decimal", "3"}, {"1.5", "decimal", "1.5"},
		} {
			def, _, errs := validate([]byte(`{"steps":[{"stepId":"a","compute":{"k":`+tc.cell+`}},
				{"stepId":"b","operationId":"create_price","requestBody":{"qty":`+ref+`,"cost":`+ref+`}},
				{"stepId":"c","operationId":"list_prices","parameters":{"qty_gt":`+ref+`,"cost":`+ref+`}}]}`), ops.c, time.Now(), none)
			if len(errs) > 0 {
				t.Errorf("%s via %s: %v", tc.cell, ref, errs)
			}
			steps, err := StepsOf(def)
			if err != nil {
				t.Fatal(err)
			}
			out, _ := Compute(steps[0], ops.Env(def, steps, Reading{}, time.Now()))
			env := ops.Env(def, steps, Reading{Done: map[string]map[string]any{"a": out}}, time.Now())
			slot := env.Slots["steps.a"]
			if slot.Fields[0].Kind != tc.kind {
				t.Errorf("%s: %v", tc.cell, slot.Fields)
			}
			for i, values := range []map[string]any{steps[1].Body, steps[2].Parameters} {
				got, ok := ops.Values(steps[i+1].Operation, values, env)
				if !ok || got["cost"] != tc.want || got[[]string{"qty", "qty_gt"}[i]] != json.Number(tc.want) {
					t.Errorf("%s via %s: %#v", tc.cell, ref, got)
				}
			}
		}
	}
}

func TestComputeTableInputsAndWait(t *testing.T) {
	t.Parallel()
	c := testCatalogue()
	c.lookup = func(string) (versionlife.Signature, string, bool) {
		return versionlife.Signature{Revision: strings.Repeat("a", model.DigestLen), Inputs: map[string]string{"n": "int", "d": "decimal"}}, "", true
	}
	for _, ref := range []string{`"$steps.a.k"`, `{"ref":"$steps.a.k"}`} {
		for _, cell := range []string{"5", `{"+":[2,1]}`, "1.5"} {
			raw := `{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"a","compute":{"k":` + cell + `,"id":"$input.id","at":{"now":"1h"}}},
				{"stepId":"b","operationId":"evaluate_decision","parameters":{"id":"table"},"requestBody":{"inputs":{"n":` + ref + `,"d":` + ref + `}}},
				{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$steps.a.id"},"deadline":"$steps.a.at","until":{"field":"amount","gt":1}}}]}`
			def, _, errs := validate([]byte(raw), c, time.Now(), func(string) (string, bool) { return "table", true })
			if len(errs) != 0 {
				t.Errorf("%s via %s: %v", cell, ref, errs)
				continue
			}
			steps, err := StepsOf(def)
			if err != nil {
				t.Fatal(err)
			}
			o := Ops{c}
			out, _ := Compute(steps[0], o.Env(def, steps, Reading{Input: map[string]any{"id": model.NewID()}}, time.Now()))
			env := o.Env(def, steps, Reading{Done: map[string]map[string]any{"a": out}}, time.Now())
			steps[1].Body, _ = o.Values(EvaluateID, steps[1].Body, env)
			if steps[1].ArgumentsFit() != (cell != "1.5") {
				t.Errorf("%s: %#v", cell, steps[1].Body)
			}
			for _, bad := range []string{strings.Replace(raw, "$steps.a.id", "$steps.a.k", 1), strings.Replace(raw, "$steps.a.at", "$steps.a.k", 1)} {
				if _, _, errs := validate([]byte(bad), c, time.Now(), func(string) (string, bool) { return "table", true }); len(errs) == 0 {
					t.Error("numeric wait accepted")
				}
			}
		}
	}
}

func TestComputeFailureOrder(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 40000)
	div := map[string]any{"/": []any{1, 0}}
	step := Step{Compute: map[string]any{"a": big, "b": big, "z": div, "c": div}}
	env := NewOps(nil).Env(nil, nil, Reading{}, time.Now())
	for _, want := range []string{`{"cell":"c","code":"value"}`, `{"code":"too_large"}`} {
		out, no := Compute(step, env)
		b, _ := json.Marshal(no)
		if out != nil || string(b) != want || !step.computed(map[string]any{"status": StepFailed, "outcome": map[string]any{"no": no}}) {
			t.Errorf("got %s, want %s", b, want)
		}
		delete(step.Compute, "c")
		delete(step.Compute, "z")
	}
}

func TestComputeStepUsesStoredDefinition(t *testing.T) {
	t.Parallel()
	cell := map[string]any{"stepId": "calc", "compute": map[string]any{"x": true}}
	def := map[string]any{"steps": []any{map[string]any{"stepId": "loop", "each": map[string]any{}, "steps": []any{cell}}}}
	rd := &txReader{recs: map[string]map[string]any{"v": {"definition": def}}}
	ctx := model.WithHooked(t.Context(), &model.Hooked{Reader: rd})
	run := map[string]any{"flow_version_id": "v"}
	for _, node := range []string{"loop:10:calc", "loop:01:calc", "loop:-1:calc", "other:10:calc", "calc", "loop:items"} {
		s, err := computeStep(ctx, run, node)
		if err != nil || (s.Compute != nil) != (node == "loop:10:calc") {
			t.Errorf("%s: %v %v", node, s, err)
		}
	}
	cell["operationId"] = "create_payout"
	if _, err := computeStep(ctx, run, "loop:10:calc"); err == nil {
		t.Error("accepted an invalid computation")
	}
}

func TestComputeTextAndNull(t *testing.T) {
	t.Parallel()
	const start = `{"steps":[{"stepId":"a","compute":{"x":null,"s":"2026-10-01"}},`
	c := newCatalogue([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "day", Type: model.Date}}}}, nil)
	for _, tc := range []struct {
		step string
		ok   bool
	}{
		{`{"stepId":"b","operationId":"create_note","requestBody":{"day":"$steps.a.s"}}`, false},
		{`{"stepId":"b","operationId":"create_note","requestBody":{"day":"2026-10-01"}}`, true},
		{`{"stepId":"b","operationId":"create_note","requestBody":{"day":"$steps.a.x"}}`, true},
		{`{"stepId":"b","delay":"1s","when":{"field":"$steps.a.x","eq":null}}`, true},
		{`{"stepId":"b","delay":"1s","when":{"field":"$steps.a.x","gt":1}}`, false},
	} {
		if _, _, errs := validate([]byte(start+tc.step+`]}`), c, time.Now(), none); (len(errs) == 0) != tc.ok {
			t.Errorf("%s: %v", tc.step, errs)
		}
	}
}
