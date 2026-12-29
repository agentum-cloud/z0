// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A flow names no Private resource and restores no NoRestore one: a trigger on a Private resource, a step that writes it, and a step that
// restores a NoRestore record are refused when the definition is saved, each at the name it gives; the delete of a NoRestore record is accepted.
// Law: SetWrite.privateKid_of_fieldBlind
// Law: Reference.deleted_stays_deleted
func TestAFlowNamesNoPrivateResourceAndRestoresNoNoRestoreOne(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{
		{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int}}},
		{Name: "payout_key", Plural: "payout_keys", Private: true, NoRestore: true, Fields: []model.Field{{Name: "label", Type: model.String}, {Name: "due_at", Type: model.Time, Filter: true}}},
		{Name: "payout_seal", Plural: "payout_seals", NoRestore: true, Fields: []model.Field{{Name: "label", Type: model.String}}},
	}, nil)
	// a seal made by the first step, then op on it by the second
	def := func(trigger, op string) string {
		return `{"trigger":{"type":"` + trigger + `"},"steps":[{"stepId":"s","operationId":"create_payout_seal","requestBody":{"label":"l"},"outputs":{"sid":"$response.body#/id"}},` +
			`{"stepId":"a","operationId":"` + op + `","parameters":{"id":"$steps.s.sid"}}]}`
	}
	for name, c2 := range map[string]struct{ def, at string }{
		"a trigger on a Private resource": {def("payout_key.delete", "delete_payout_seal"), "/trigger"},
		"a write of a Private resource":   {def("payout.create", "delete_payout_key"), "/steps/1/operationId"},
		"a restore of a NoRestore record": {def("payout.create", "restore_payout_seal"), "/steps/1/operationId"},
		"a date of a Private record": {`{"trigger":{"at":{"resource":"payout_key","field":"due_at"}},"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1}}]}`,
			"/trigger/at/resource"},
		"a wait on a Private record": {`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"w","wait":{"record":{"resource":"payout_key","id":"$input.id"},"until":{"field":"label","eq":"x"},"timeout":"1h"}}]}`,
			"/steps/0/wait/record/resource"},
	} {
		_, _, errs := validate([]byte(c2.def), c, time.Now(), none)
		if !strings.Contains(fmt.Sprint(errs), c2.at) {
			t.Errorf("%s: %v, want a fault at %s", name, errs, c2.at)
		}
	}
	if _, _, errs := validate([]byte(def("payout.create", "delete_payout_seal")), c, time.Now(), none); len(errs) != 0 {
		t.Errorf("the delete of a NoRestore record: %v", errs)
	}
}

func TestRequirementsCannotPromiseAHiddenCascadeOrADeletedTarget(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{
		{Name: "payout", Plural: "payouts", Inbound: []model.Inbound{{From: "key", Cascade: true}}},
		{Name: "key", Plural: "keys", Private: true},
	})
	for _, op := range []string{"delete", "restore", "erase"} {
		id := op + "_payout"
		if _, _, ok := ops.Find(id); !ok {
			t.Fatalf("missing %s", id)
		}
		got := ops.Requirements(map[string]any{"steps": []any{map[string]any{"stepId": "a", "operationId": id, "parameters": map[string]any{"id": "$input.id"}}}})
		unknown := false
		for _, r := range got {
			if r.Resource == "key" {
				t.Error("named a private child")
			}
			if r.Phase == "step" && r.Unsupported && (op != "delete" || r.Resource == "") {
				unknown = true
			}
		}
		if !unknown {
			t.Errorf("%s: %v", op, got)
		}
	}
}
