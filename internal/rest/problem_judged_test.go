// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestA403HandsItsRefusalToItsCaller (FlowExpect rule 1): the 403 of a request hands the refusal it renders, as the engine made it (its
// resource, its row, its Top mark), to the Judged its caller put on the request, and to none put below; the problem keeps only its wire members.
func TestA403HandsItsRefusalToItsCaller(t *testing.T) {
	t.Parallel()
	ref := &model.Refusal{Resource: "job", Top: true, Why: &model.Why{Table: "job", Row: "locked", Code: model.CodeForbidden}}
	j := new(model.Judged)
	ctx := model.Answering(model.WithAnswered(model.WithActor(t.Context(), model.Actor{ID: "a"}), j))
	w := httptest.NewRecorder()
	resourceHandler{}.forbidden(w, httptest.NewRequestWithContext(ctx, "POST", "/jobs/x/go", nil), ref)
	if w.Code != 403 || j.Refusal != ref {
		t.Errorf("%d, handed %v", w.Code, j.Refusal)
	}
	below := model.Answering(ctx) // a request made in process under the first one's context
	resourceHandler{}.forbidden(httptest.NewRecorder(), httptest.NewRequestWithContext(below, "POST", "/jobs/y/go", nil), &model.Refusal{Resource: "job"})
	if j.Refusal != ref {
		t.Errorf("a 403 below the request handed %v", j.Refusal)
	}
}
