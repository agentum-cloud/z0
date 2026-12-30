// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestStepReadsOnlyReferences(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		step  string
		reads bool
	}{
		{`"requestBody":{"label":"from $steps.ask.answer"}`, false},
		{`"requestBody":{"data":{"literal":{"ref":"$steps.ask.answer"}}}`, false},
		{`"requestBody":{"label":{"literal":"$steps.ask.answer"}}`, false},
		{`"parameters":{"id":"$steps.asker.answer"}`, false},
		{`"when":{"field":"$input.name","eq":"$steps.ask.answer"}`, false},
		{`"parameters":{"id":"$steps.ask.answer"}`, true},
		{`"requestBody":{"n":{"+":[{"ref":"$steps.ask.answer"},1]}}`, true},
		{`"operationId":"evaluate_decision","requestBody":{"inputs":{"literal":"$steps.ask.answer"}}`, true},
		{`"when":{"field":"$steps.ask.answer","eq":"yes"}`, true},
		{`"end":{"field":"$input.name","eq":{"ref":"$steps.ask.answer"}}`, true},
		{`"compensate":{"operationId":"delete_task","parameters":{"id":"$steps.ask.answer"}}`, true},
		{`"each":{"operationId":"list_tasks"},"steps":[{"stepId":"sub","requestBody":{"name":"$steps.ask.answer"}}]`, true},
		{`"wait":{"record":{"resource":"task","id":"$steps.ask.answer"},"until":{"field":"status","eq":"yes"},"timeout":"1h"}`, true},
		{`"wait":{"record":{"resource":"task","id":"$input.id"},"until":{"field":"status","eq":"yes"},"deadline":"$steps.ask.answer"}`, true},
	} {
		var def any
		if err := json.Unmarshal([]byte(`{"steps":[{"stepId":"use",`+tc.step+`}]}`), &def); err != nil {
			t.Fatal(err)
		}
		if readsStep(def, "ask") != tc.reads || readsStep(def, "absent") {
			t.Errorf("wrong reads in %s", tc.step)
		}
	}
	var invalid any
	if err := json.Unmarshal([]byte(`{"steps":[{"stepId":"use","parameters":{"x":{"invalid":true}}}]}`), &invalid); err != nil {
		t.Fatal(err)
	}
	if !readsStep(invalid, "ask") {
		t.Fatal("cannot settle blind with an unreadable term")
	}
}

func TestSnapshotOnlyTakesItemFieldsReadByTheBody(t *testing.T) {
	t.Parallel()
	var def any
	if err := json.Unmarshal([]byte(`{"steps":[{"stepId":"send","each":{"operationId":"list_tasks"},"steps":[
 {"stepId":"sub","requestBody":{"label":{"literal":"$item.secret"},"title":"$item.note"}}
 ]}]}`), &def); err != nil {
		t.Fatal(err)
	}
	steps, err := StepsOf(def)
	if err != nil {
		t.Fatal(err)
	}
	if got := steps[0].Each.Fields; !slices.Equal(got, []string{"id", "note"}) {
		t.Errorf("fields %v", got)
	}
}
