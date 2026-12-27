// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"net/http/httptest"
	"strings"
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

// The words of a resource with no table in force are for who is signed in, and of a resource their request names: never for a visitor or a request with no
// actor, nor of a resource that a Hook or the code of a route wrote to. Another refusal keeps the plain words.
func TestOnlyARequestsOwnResourceIsToldToHaveNoRule(t *testing.T) {
	t.Parallel()
	const word = "no rule is in force for job"
	job := model.Resource{Name: "job"}
	for name, c := range map[string]struct {
		h     resourceHandler
		actor model.Actor
		ref   model.Refusal
		told  bool
	}{
		"signed in":               {resourceHandler{r: job}, model.Actor{ID: "a"}, model.Refusal{Resource: "job", NoTable: true, Top: true}, true},
		"an operation of a batch": {resourceHandler{batched: []model.Resource{{Name: "x"}, job}}, model.Actor{ID: "a"}, model.Refusal{Resource: "job", NoTable: true, Top: true}, true},
		"no actor":                {resourceHandler{r: job}, model.Actor{}, model.Refusal{Resource: "job", NoTable: true, Top: true}, false},
		"a visitor":               {resourceHandler{r: job}, model.Actor{Anonymous: true}, model.Refusal{Resource: "job", NoTable: true, Top: true}, false},
		"a write of a Hook":       {resourceHandler{r: job}, model.Actor{ID: "a"}, model.Refusal{Resource: "job", NoTable: true}, false},
		"a write of a route":      {resourceHandler{r: model.Resource{Name: "x"}}, model.Actor{ID: "a"}, model.Refusal{Resource: "job", NoTable: true, Top: true}, false},
		"another refusal":         {resourceHandler{r: job}, model.Actor{ID: "a"}, model.Refusal{Resource: "job", Undecided: true, Top: true}, false},
	} {
		w := httptest.NewRecorder()
		c.h.forbidden(w, httptest.NewRequestWithContext(model.WithActor(t.Context(), c.actor), "GET", "/jobs", nil), &c.ref)
		if got := strings.Contains(w.Body.String(), word); got != c.told || c.actor.Anonymous != (w.Code == 401) {
			t.Errorf("%s: %d %s; told %t, want %t", name, w.Code, w.Body, got, c.told)
		}
	}
}

// A module's own refusal is an error of its own, with no resource and no row: the 403 has the plain words.
func TestA403OfARefusalThatIsNotTheTablesHasThePlainWords(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	ctx := model.WithActor(t.Context(), model.Actor{ID: "a"})
	resourceHandler{r: model.Resource{Name: "job"}}.forbidden(w, httptest.NewRequestWithContext(ctx, "GET", "/jobs", nil), fmt.Errorf("not now: %w", model.ErrForbidden))
	if w.Code != 403 || strings.Contains(w.Body.String(), "no rule is in force") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
