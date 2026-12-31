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
	visible, broken, owner := false, false, "d"
	c.read = func(_ context.Context, r, id string, run map[string]any) (map[string]any, bool, error) {
		if r == model.ResDecision && id == "d" && run == nil {
			return pointer, true, nil
		}
		if r != model.ResDecisionVersion || id != "v" || run != nil {
			t.Fatal(r, id, run)
		}
		row := map[string]any{"decision_id": owner}
		if visible {
			row["table"] = map[string]any{"outputs": []any{map[string]any{"name": "cost", "type": "decimal"}, map[string]any{"name": "unused", "type": "int"}}}
		}
		if broken {
			row["table"] = "none"
		}
		return row, true, nil
	}
	c.lookup = func(id string) (versionlife.Signature, string, bool) { return c.tableShape(ctx, id, false) }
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
	visible, broken = true, true
	check(def, "unknown_decision") // a version whose table declares nothing that can be read
	broken, owner = false, "other"
	check(def, "unknown_decision") // a version of another table
	visible, owner = false, "d"
	pointer["resource"] = "payout"
	const ask = `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"d"},"requestBody":{"action":"get","record_id":"$input.id"}}],"trigger":{"type":"payout.create"}}`
	check(ask, "")
	for _, action := range []string{"missing", "read", "list", "create", "restore", "erase"} { // those of a stored record alone
		check(strings.Replace(ask, `"get"`, `"`+action+`"`, 1), faultSchema)
	}
	check(strings.Replace(ask, `"get"`, `{"literal":"missing"}`, 1), faultSchema)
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

// A consumer guard cannot replace the table's own write checks.
func TestDecisionGuardPreservesHook(t *testing.T) {
	t.Parallel()
	refused := context.Canceled
	next := func(context.Context, model.Request, map[string]any) error { return refused }
	if err := guardTable(next, nil)(t.Context(), model.Request{Action: model.ActionActivate}, nil); err != refused {
		t.Fatal(err)
	}
}

func TestDecisionCheckUsesStoredTables(t *testing.T) {
	t.Parallel()
	table := map[string]any{"outputs": []any{map[string]any{"name": "n", "type": "decimal"}}}
	tx := guardTx{recs: map[string]model.Record{
		"d": {"id": "d", "active_version_id": "v"},
		"v": {"id": "v", "decision_id": "d", "table": table},
		"p": {"id": "p", "resource": "note"},
	}}
	seed := Ops{testCatalogue()}
	ops := seed.WithTables(tx)
	const query = `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"d"},"outputs":{"number":"$response.body#/outputs/n"}}]}`
	const permission = `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"p"},"requestBody":{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get"},"outputs":{"effect":"$response.body#/effect"}}]}`
	check := func(validator Ops, text, reason string) {
		t.Helper()
		var def any
		if err := json.Unmarshal([]byte(text), &def); err != nil {
			t.Fatal(err)
		}
		lines := validator.Unfit(def, time.Now())
		if reason == "" && len(lines) != 0 || reason != "" && (len(lines) == 0 || !strings.Contains(lines[0], reason)) {
			t.Fatalf("want %q for %s, got %v", reason, text, lines)
		}
	}
	check(seed, query, "")
	check(ops, query, "missing_signature")
	check(ops, permission, "")
	check(ops, strings.Replace(permission, `,"action":"get"`, "", 1), "permission table needs")
	check(ops, strings.Replace(permission, `"action":"get"`, `"action":"get","inputs":{}`, 1), "permission table takes")
	patch := strings.Replace(permission, `"action":"get"`, `"action":"patch"`, 1)
	check(ops, patch, "say in new what it would send")
	check(ops, strings.Replace(patch, `"action":"patch"`, `"action":"patch","new":{}`, 1), "")
	sig := versionlife.SignatureOf(table)
	b, _ := json.Marshal(sig)
	signed := strings.Replace(query, `"outputs":`, `"signature":`+string(b)+`,"outputs":`, 1)
	check(ops, signed, "")
	check(ops, strings.Replace(signed, sig.Revision, strings.Repeat("a", model.DigestLen), 1), "incompatible_signature")
	tx.recs["d"]["deleted_at"] = time.Now()
	check(ops, signed, "unknown_decision")
}

func TestDecisionRestored(t *testing.T) {
	t.Parallel()
	vid := model.NewID()
	sig := versionlife.SignatureOf(map[string]any{"outputs": []any{map[string]any{"name": "n", "type": "decimal"}}})
	s := Step{ID: "ask", Operation: EvaluateID, Signature: &sig, Outputs: map[string]string{"amount": "outputs/n"}, Parameters: map[string]any{"id": "d"}}
	lookup := func(id string) (versionlife.Evaluation, error) {
		return versionlife.Evaluation{Decision: "d", Version: vid, Signature: sig}, nil
	}
	var def any
	if err := json.Unmarshal([]byte(`{"steps":[{"stepId":"read","operationId":"create_payout","requestBody":{"amount":"$steps.ask.amount"}}]}`), &def); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value   any
		version string
		want    bool
	}{
		{json.Number("0"), vid, true}, {json.Number("10.5"), vid, true}, {"10.5", vid, false}, {nil, vid, false}, {json.Number("1"), model.NewID(), false}, {json.Number("1"), "", false},
	} {
		saved := map[string]any{"amount": tc.value, "version_id": tc.version, "row": "chosen"}
		for _, status := range []string{StepCompleted, StepCompensated} {
			got, err := s.Restored(def, map[string]any{"status": status, "outcome": map[string]any{"ok": saved}}, lookup)
			if got != tc.want || err != nil {
				t.Fatal(status, tc, err)
			}
		}
	}
	row := map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": map[string]any{}}}
	if ok, _ := s.Restored(def, row, lookup); ok {
		t.Fatal("missing observed result")
	}
	if ok, err := s.Restored(map[string]any{"steps": []any{}}, row, lookup); !ok || err != nil {
		t.Fatal("unused blind settlement", err)
	}
}

func TestDecisionBoundArguments(t *testing.T) {
	t.Parallel()
	sig := versionlife.Signature{Inputs: map[string]string{"x": "decimal", "yes": "bool", "name": "string"}}
	args := map[string]any{"x": json.Number("0"), "yes": false, "name": ""}
	s := Step{Signature: &sig, Body: map[string]any{"inputs": args}}
	if !s.ArgumentsFit() {
		t.Fatal("zero, false or empty string rejected")
	}
	for _, x := range []any{nil, "0", json.Number(strings.Repeat("1", 1004))} {
		args["x"] = x
		if s.ArgumentsFit() {
			t.Fatal("accepted invalid argument", x)
		}
	}
	delete(args, "x")
	args["extra"] = json.Number("1")
	if s.ArgumentsFit() {
		t.Fatal("substituted key")
	}
}
