// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A flow names no Private resource and restores no NoRestore one: a trigger on a Private resource, a step that writes it, and a step that
// restores a NoRestore record are refused when the definition is saved.
// Law: SetWrite.privateKid_of_fieldBlind
// Law: Reference.deleted_stays_deleted
func TestAFlowNamesNoPrivateResourceAndRestoresNoNoRestoreOne(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{
		{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int}}},
		{Name: "payout_key", Plural: "payout_keys", Private: true, NoRestore: true, Fields: []model.Field{{Name: "label", Type: model.String}}},
		{Name: "payout_seal", Plural: "payout_seals", NoRestore: true, Fields: []model.Field{{Name: "label", Type: model.String}}},
	}, nil)
	for name, def := range map[string]string{
		"a trigger on a Private resource": `{"trigger":{"type":"payout_key.delete"},"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1}}]}`,
		"a write of a Private resource":   `{"trigger":{"type":"payout.create"},"steps":[{"stepId":"a","operationId":"delete_payout_key","parameters":{"id":"$trigger.id"}}]}`,
		"a restore of a NoRestore record": `{"trigger":{"type":"payout.create"},"steps":[{"stepId":"a","operationId":"restore_payout_seal","parameters":{"id":"$trigger.id"}}]}`,
	} {
		if _, _, errs := validate([]byte(def), c, time.Now(), none); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := `{"trigger":{"type":"payout.create"},"steps":[{"stepId":"a","operationId":"delete_payout_seal","parameters":{"id":"$trigger.id"}}]}`
	if _, _, errs := validate([]byte(ok), c, time.Now(), none); len(errs) != 0 {
		t.Errorf("the delete of a NoRestore record: %v", errs)
	}
}
