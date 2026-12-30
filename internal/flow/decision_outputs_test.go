// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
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
