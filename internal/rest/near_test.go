// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// 18.41 R5: a refusal that carries a near is a 403 with it for a person, and for a visitor the 401 and nothing more; a step-up 401 has none.
func TestNearIsOnlyForAPersonsForbidden(t *testing.T) {
	near := &model.Near{Row: "sell", Version: "v1", Failed: []model.Failed{{Pointer: "/rows/1/when/all/1", Own: []string{"price"}}}}
	answer := func(actor model.Actor, why *model.Why) (int, string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/sales", nil)
		req = req.WithContext(model.WithActor(req.Context(), actor))
		w := httptest.NewRecorder()
		resourceHandler{}.forbidden(w, req, &model.Refusal{Why: why})
		return w.Code, w.Body.String()
	}
	why := func(stepUp bool) *model.Why {
		return &model.Why{Decision: "sale-access", Row: "default", Code: model.CodeRefused, Near: near, StepUp: stepUp}
	}

	code, body := answer(model.Actor{ID: "ann"}, why(false))
	var p struct {
		Near struct {
			Row       string   `json:"row"`
			VersionID string   `json:"version_id"`
			Failed    []string `json:"failed"`
		} `json:"near"`
	}
	if err := json.Unmarshal([]byte(body), &p); err != nil || code != 403 || p.Near.Row != "sell" || p.Near.VersionID != "v1" || len(p.Near.Failed) != 1 || p.Near.Failed[0] != "/rows/1/when/all/1" {
		t.Errorf("a person: %d %s, want a 403 with the near and its pointer only", code, body)
	}
	if strings.Contains(body, "price") { // the fields the conjunct reads are not sent
		t.Errorf("a person: the answer names a field the conjunct reads: %s", body)
	}
	if code, body = answer(model.Actor{Anonymous: true}, why(false)); code != 401 || strings.Contains(body, "near") || strings.Contains(body, "sale-access") {
		t.Errorf("a visitor: %d %s, want a 401 and nothing of the table", code, body)
	}
	if code, body = answer(model.Actor{ID: "ann"}, why(true)); code != 401 || strings.Contains(body, "near") {
		t.Errorf("a step-up: %d %s, want a 401 with no near", code, body)
	}
}
