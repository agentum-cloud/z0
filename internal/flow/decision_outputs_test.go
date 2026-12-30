// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

func TestDecisionOutputNames(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{{Name: model.ResDecision, Plural: "decisions"}, {Name: "note", Plural: "notes"}})
	for _, tc := range []struct{ name, expect, code string }{
		{"row", "", "reserved_decision_output"},
		{"version_id", "", "reserved_decision_output"},
		{"answer", "", ""},
		{"row", `,"expect":["action_refused"]`, "bad_name"},
	} {
		step := `{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"sample"},"outputs":{"` + tc.name + `":"$response.body#/outputs/row"}` + tc.expect + `}`
		for _, s := range []string{step, `{"stepId":"loop","each":{"operationId":"list_notes"},"steps":[` + step + `]}`} {
			var def any
			if err := json.Unmarshal([]byte(`{"steps":[`+s+`]}`), &def); err != nil {
				t.Fatal(err)
			}
			got := ops.Unfit(def, time.Now())
			if tc.code == "" && len(got) != 0 || tc.code != "" && (len(got) != 1 || !strings.Contains(got[0], "/outputs/"+tc.name+": "+tc.code+":")) {
				t.Errorf("%s: %v", s, got)
			}
			if _, err := StepsOf(def); (err != nil) != (tc.name != "answer") {
				t.Errorf("reading %s: %v", s, err)
			}
		}
	}
}

// The same declaration can be implemented by two versions. Only the version
// that actually ran can answer, with every selected result present and typed.
func TestDecisionWitness(t *testing.T) {
	t.Parallel()
	sig := versionlife.SignatureOf(map[string]any{"outputs": []any{map[string]any{"name": "cost", "type": "decimal"}}})
	step := Step{Operation: EvaluateID, Parameters: map[string]any{"id": "d"}, Signature: &sig}
	e := versionlife.Evaluation{Decision: "d", Version: "v", Signature: sig}
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"version_id":"v","outputs":{"cost":9007199254740993}}`, true},
		{`{"version_id":"v","outputs":{"cost":0}}`, true},
		{`{"version_id":"v","outputs":{"cost":"10.5"}}`, false},
		{`{"version_id":"v","outputs":{"cost":null}}`, false},
		{`{"version_id":"v","outputs":{}}`, false},
		{`{"version_id":"v","outputs":{"cost":false}}`, false},
		{`{"version_id":"wrong","outputs":{"cost":10.5}}`, false},
		{`{"outputs":{"cost":10.5}}`, false},
	} {
		var body map[string]any
		d := json.NewDecoder(strings.NewReader(tc.body))
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			t.Fatal(err)
		}
		if step.CheckedAnswer(e, body) != tc.ok {
			t.Errorf("answer %s", tc.body)
		}
		for _, wrong := range []versionlife.Evaluation{{}, {Decision: "d", Version: "v"}, {Decision: "other", Version: "v", Signature: sig}} {
			if step.CheckedAnswer(wrong, body) {
				t.Errorf("wrong evaluation %+v accepted %s", wrong, tc.body)
			}
		}
	}
}

func TestDecisionWitnessDomain(t *testing.T) {
	t.Parallel()
	table := map[string]any{"outputs": []any{map[string]any{"name": "tier", "values": []any{"gold", "silver"}}}}
	sig := versionlife.SignatureOf(table)
	step := Step{Operation: EvaluateID, Parameters: map[string]any{"id": "d"}, Signature: &sig}
	e := versionlife.Evaluation{Decision: "d", Version: "v", Signature: sig}
	for _, value := range []string{"gold", "bronze", "silver", ""} {
		if step.CheckedAnswer(e, map[string]any{"version_id": "v", "outputs": map[string]any{"tier": value}}) != (value == "gold" || value == "silver") {
			t.Error(value)
		}
	}
}

// A hidden version, including a version whose table field is masked, is
// indistinguishable from a missing table. Supplied signatures grant no access.
func TestDecisionSignature(t *testing.T) {
	t.Parallel()
	c := testCatalogue()
	ctx := t.Context()
	pointer := map[string]any{"id": "d", "active_version_id": "v"}
	visible := false
	c.read = func(_ context.Context, r, id string, run map[string]any) (map[string]any, bool, error) {
		if r == model.ResDecision && id == "d" && run == nil {
			return pointer, true, nil
		}
		if r != model.ResDecisionVersion || id != "v" || run != nil {
			t.Fatal(r, id, run)
		}
		row := map[string]any{"decision_id": "d"}
		if visible {
			row["table"] = map[string]any{"outputs": []any{map[string]any{"name": "cost", "type": "decimal"}, map[string]any{"name": "unused", "type": "int"}}}
		}
		return row, true, nil
	}
	c.lookup = func(id string) (versionlife.Signature, bool, bool) { return c.tableShape(ctx, id, false) }
	const def = `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"d"},"outputs":{"amount":"$response.body#/outputs/cost"}}]}`
	check := func(text, reason string) string {
		t.Helper()
		root, _, errs := validate([]byte(text), c, time.Now(), func(string) (string, bool) { return "d", true })
		if reason == "" && len(errs) != 0 || reason != "" && (len(errs) == 0 || errs[0].Code != reason) {
			t.Fatalf("wanted %q for %s, got %v", reason, text, errs)
		}
		doc, _ := json.Marshal(root)
		return string(doc)
	}
	check(def, "unknown_decision")
	pointer["resource"] = "payout"
	check(def, faultSchema)
	check(`{"steps":[{"stepId":"loop","each":{"operationId":"list_payouts"},"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"d"},"outputs":{"price":"$response.body#/outputs/cost"}}]}]}`, faultSchema)
	delete(pointer, "resource")
	visible = true
	saved := check(def, "")
	if strings.Contains(saved, "unused") || !strings.Contains(saved, "decimal") {
		t.Fatal(saved)
	}
	nested := check(`{"steps":[{"stepId":"loop","each":{"operationId":"list_payouts"},"steps":[{"stepId":"pay","operationId":"create_payout","requestBody":{"amount":1},"compensate":{"operationId":"evaluate_decision","parameters":{"id":"d"}}}]}]}`, "")
	var tree map[string]any
	if err := json.Unmarshal([]byte(nested), &tree); err != nil {
		t.Fatal(err)
	}
	steps, err := StepsOf(tree)
	if err != nil || steps[0].Each.Body[0].Undo.Signature == nil || !callsTable(anyList(tree["steps"]), "d") || callsTable(anyList(tree["steps"]), "other") {
		t.Fatal(nested, err)
	}
	c.activating = true
	check(nested, "")
	check(saved, "")
	check(def, "missing_signature")
	check(strings.Replace(saved, "decimal", "string", 1), "incompatible_signature")
	visible = false
	check(saved, "unknown_decision")
	visible = true
	delete(pointer, "active_version_id")
	check(saved, "unknown_decision")
}

func TestUnsignedTableCalls(t *testing.T) {
	t.Parallel()
	permission := Step{Operation: EvaluateID, Body: map[string]any{"record_id": "$input.id", "action": "get"}, Outputs: map[string]string{"result": "effect"}}
	legacy := Step{Operation: EvaluateID, Outputs: map[string]string{"price": "outputs/price"}}
	for _, pair := range []struct {
		step    Step
		missing bool
	}{
		{Step{}, false},
		{permission, false},
		{legacy, true},
		{Step{Operation: EvaluateID}, true},
		{Step{Operation: EvaluateID, Body: map[string]any{"inputs": map[string]any{}}}, true},
		{Step{Operation: EvaluateID, Body: permission.Body, Outputs: legacy.Outputs}, true},
		{Step{Each: &EachOf{Body: []Step{permission, legacy}}}, true},
		{Step{Undo: &Undo{Operation: EvaluateID}}, true},
		{Step{Undo: &Undo{Operation: EvaluateID, Body: permission.Body}}, false},
		{Step{Undo: &Undo{Operation: EvaluateID, Signature: &versionlife.Signature{}}}, false},
	} {
		if pair.step.MissingSignature() != pair.missing {
			t.Errorf("incorrect signature requirement for %+v", pair.step)
		}
	}
	if !permission.CheckedAnswer(versionlife.Evaluation{}, map[string]any{"effect": "deny"}) || legacy.CheckedAnswer(versionlife.Evaluation{}, map[string]any{"outputs": map[string]any{"price": json.Number("10.5")}}) {
		t.Fatal("only a permission answer needs no signature")
	}
}
