// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// W5-F F2 (606 M2): the node of an undo is "undo:<id>", so a step named `undo` is refused with bad_name, as any other id the rows cannot hold.
func TestAStepIdUndoIsRefused(t *testing.T) {
	c := newCatalogue([]model.Resource{{Name: "other", Plural: "others", Fields: []model.Field{{Name: "name", Type: model.String}}}}, nil)
	for id, want := range map[string]bool{"undo": true, "undone": false, "undo_1": false} {
		def := `{"trigger":{"type":"other.create"},"steps":[{"stepId":"` + id + `","operationId":"create_other","requestBody":{"name":"a"}}]}`
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		refused := len(errs) == 1 && errs[0].Code == faultBadName && strings.HasSuffix(errs[0].Field, "/stepId")
		if refused != want || !want && len(errs) > 0 {
			t.Errorf("stepId %q: faults %+v, want refused=%v", id, errs, want)
		}
	}
}

// W5-F F1 (606 M1): the plan a list would make is bounded before the items run: 16 compensating body steps of 40-character ids over 800 items of
// an each of 40 characters do not fit a JSON value, and the same body over a short list does; a body with no compensate adds nothing.
func TestEachPlanBytes(t *testing.T) {
	id := strings.Repeat("x", 40)
	body := make([]Step, 16)
	for i := range body {
		body[i] = Step{ID: id, Undo: &Undo{Operation: "delete_other"}}
	}
	each := Step{ID: id, Each: &EachOf{Body: body}}
	if got := EachPlanBytes(each, 800); got <= model.MaxJSONBytes {
		t.Errorf("800 items: %d bytes, want more than %d", got, model.MaxJSONBytes)
	}
	if got := EachPlanBytes(each, 10); got > model.MaxJSONBytes {
		t.Errorf("10 items: %d bytes, want a plan that fits", got)
	}
	plain := Step{ID: id, Each: &EachOf{Body: []Step{{ID: id}}}}
	if got := EachPlanBytes(plain, 100000); got != 0 {
		t.Errorf("a body with no compensate: %d bytes, want 0", got)
	}
	if got := EachPlanBytes(Step{ID: id}, 5); got != 0 {
		t.Errorf("no each: %d", got)
	}
}
