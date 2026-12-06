// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// noRows is a reader of an app with no decision table.
type noRows struct{}

func (noRows) Get(string, string) (map[string]any, bool, error)          { return nil, false, nil }
func (noRows) List(string, int, ...model.Cond) ([]map[string]any, error) { return nil, nil }

func testCatalogue() *catalogue {
	return newCatalogue([]model.Resource{
		{Name: "refund_request", Plural: "refund_requests", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "status", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}}},
		{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int}}},
		{Name: ResDecision, Plural: "decisions", Fields: []model.Field{{Name: "name", Type: model.String}}},
	})
}

// FuzzValidate: whatever the bytes, the check answers and never panics, and a definition it accepts is accepted again as it stands (the check of
// an activation reads what the save wrote), with every fault at a pointer that names a member of the document.
func FuzzValidate(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `[]`, `null`, `{"steps":[]}`, `{"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"steps":[{"stepId":"a","delay":"1h"},{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"type":"refund_request.create","criteria":{"field":"$input.amount","gt":1}},"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$input.amount"}}]}`,
		`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"p","operationId":"create_payout"}]}`,
		`{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}}]}`,
		`{"trigger":{"type":"refund_request.update","fields":["amount"]},"steps":[{"stepId":"w","delay":"1h","end":{"field":"$input.amount","gt":1}}]}`,
		`{"steps":[{"stepId":"a","delay":"1h","stepId":"b"}]}`,
		`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"x"}}]}`,
	} {
		f.Add([]byte(s))
	}
	c := testCatalogue()
	f.Fuzz(func(t *testing.T, def []byte) {
		root, _, errs := validate(def, c, noRows{})
		if len(errs) > 0 {
			for _, e := range errs {
				if e.Field == "" || e.Code == "" {
					t.Fatalf("a fault with no pointer or code: %+v", e)
				}
			}
			return
		}
		if _, _, again := validate(def, c, noRows{}); len(again) > 0 {
			t.Fatalf("a valid definition is refused when it is checked again: %v (%v)", again, root)
		}
	})
}
