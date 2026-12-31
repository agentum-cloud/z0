// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// The title of a row stands beside its key, in the refusal, in what it says of the row nearest and in a step of a document, and nowhere when there is none.
func TestATitleStandsBesideItsKey(t *testing.T) {
	t.Parallel()
	answer := func(title, near string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/sales", nil)
		w := httptest.NewRecorder()
		resourceHandler{}.forbidden(w, req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "ann"})), &model.Refusal{Why: &model.Why{Table: "sale-access", Row: "large", RowTitle: title, Code: model.CodeForbidden,
			Near: &model.Near{Row: "sell", RowTitle: near, Version: "v1"}}})
		var p map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p["row"] != "large" {
			t.Fatalf("%v: %s", err, w.Body)
		}
		return p
	}
	p := answer("Hai người", "Bán")
	if n := p["near"].(map[string]any); p["row_title"] != "Hai người" || n["row_title"] != "Bán" {
		t.Errorf("both have one: %v", p)
	}
	p = answer("", "")
	_, own := p["row_title"]
	_, its := p["near"].(map[string]any)["row_title"]
	if own || its {
		t.Errorf("neither has one: %v", p)
	}
	op := operation{Operation: model.Operation{Name: "pay", Action: &model.Action{Name: "pay", Field: "status"}}}
	want := map[string]any{"name": "pay", "sets": "status", "decision": "bills", "row": "large", "row_title": "Hai người"}
	if got := refusedDoc(op, engine.Step{Table: "bills", Row: "large", RowTitle: "Hai người"}); !maps.Equal(got, want) {
		t.Errorf("a step: %v", got)
	}
	delete(want, "row_title")
	if got := refusedDoc(op, engine.Step{Table: "bills", Row: "large"}); !maps.Equal(got, want) {
		t.Errorf("a step of a row with no title: %v", got)
	}
}

// R5: a refusal that carries a near is a 403 with it for a person, and for a visitor the 401 and nothing more; a step-up 401 has none.
func TestNearIsOnlyForAPersonsForbidden(t *testing.T) {
	t.Parallel()
	near := &model.Near{Row: "sell", Version: "v1", Failed: []model.Failed{{Pointer: "/rows/1/when/all/1"}}}
	answer := func(actor model.Actor, why *model.Why) (int, string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/sales", nil)
		req = req.WithContext(model.WithActor(req.Context(), actor))
		w := httptest.NewRecorder()
		resourceHandler{}.forbidden(w, req, &model.Refusal{Why: why})
		return w.Code, w.Body.String()
	}
	why := func(stepUp bool) *model.Why {
		return &model.Why{Table: "sale-access", Row: "default", Code: model.CodeForbidden, Near: near, StepUp: stepUp}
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
	if code, body = answer(model.Actor{Anonymous: true}, why(false)); code != 401 || strings.Contains(body, "near") || strings.Contains(body, "sale-access") {
		t.Errorf("a visitor: %d %s, want a 401 and nothing of the table", code, body)
	}
	if code, body = answer(model.Actor{ID: "ann"}, why(true)); code != 401 || strings.Contains(body, "near") {
		t.Errorf("a step-up: %d %s, want a 401 with no near", code, body)
	}
}
