// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Go-must (Lean ConfirmFact fact_admit_is_holder, rows_judge_the_rest, fact_skips_no_guard's effect check, story 18.48): confirmsFact is true
// only for the PATCH of an action its owner declared confirming, with the owner's mark, nobody behind it, no parent and no other action's
// effect in the record. Each case turns one condition of the base request.
func TestConfirmsFactAdmitsOnlyTheOwnersOwnFact(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "dossier",
		Fields: []model.Field{
			{Name: "state", Type: model.String, Enum: []string{"new", "proved", "locked"}, Default: "new", Strict: true},
			{Name: "note", Type: model.String, Optional: true}, {Name: "ref", Type: model.String, Optional: true},
		},
		Actions: []model.Action{
			{Name: "prove", Field: "state", To: "proved", From: []string{"new"}, Input: []string{"note"}},
			{Name: "lock", Field: "state", To: "locked", From: []string{"new", "proved"}},
			{Name: "tag", Input: []string{"ref"}},
		},
		Only:     map[string]string{"prove": "h", "lock": "h", "tag": "h"},
		Confirms: map[string]bool{"prove": true},
	}
	old := model.Record{"id": "1", "state": "new"}
	base := model.Request{Resource: "dossier", Op: model.OpPatch, Action: "prove", Handler: "h", Old: old, New: model.Record{"id": "1", "state": "proved", "note": "x"}}
	for name, c := range map[string]struct {
		mut  func(*model.Request)
		want bool
	}{
		"the handler's own fact":           {func(*model.Request) {}, true},
		"a PUT (L1)":                       {func(q *model.Request) { q.Op = model.OpUpdate }, false},
		"an action not in Confirms":        {func(q *model.Request) { q.Action = "lock" }, false},
		"no action":                        {func(q *model.Request) { q.Action = "" }, false},
		"another handler's mark":           {func(q *model.Request) { q.Handler = "rival" }, false},
		"no mark":                          {func(q *model.Request) { q.Handler = "" }, false},
		"an actor behind it":               {func(q *model.Request) { q.Actor = "ann" }, false},
		"a visitor behind it (L2)":         {func(q *model.Request) { q.Anonymous = true }, false},
		"a kind behind it":                 {func(q *model.Request) { q.Kind = model.KindPerson }, false},
		"an agent behind it":               {func(q *model.Request) { q.Via = "bot" }, false},
		"a Hook's inner write":             {func(q *model.Request) { q.Outer = &model.Request{Resource: "x"} }, false},
		"a create":                         {func(q *model.Request) { q.Old, q.New = nil, model.Record{"id": "1", "state": "new"} }, false}, // New at the Default: Old alone refuses it
		"no record left":                   {func(q *model.Request) { q.New = nil }, false},                                                 // here effectFault refuses it too (state is Strict); the solo case below holds the New conjunct alone
		"another action's Input too (M1)":  {func(q *model.Request) { q.New = model.Record{"id": "1", "state": "proved", "ref": "y"} }, false},
		"its own Input and another's (M1)": {func(q *model.Request) { q.New = model.Record{"id": "1", "state": "proved", "note": "x", "ref": "y"} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := base
			c.mut(&q)
			if got := confirmsFact(t.Context(), r, q); got != c.want {
				t.Errorf("confirmsFact = %v, want %v", got, c.want)
			}
		})
	}
	// an owner "" would equal the empty mark: the empty mark alone refuses it
	unowned := r
	unowned.Only = map[string]string{"prove": ""}
	q := base
	q.Handler = ""
	if confirmsFact(t.Context(), unowned, q) {
		t.Error("confirmsFact with no mark: true, want false (the owner \"\" must not admit it)")
	}
	// a resource whose only action is the confirming one and whose field is not Strict: effectFault has nothing to refuse, so only the
	// req.New != nil conjunct refuses a record that is gone (the control: the same request with its record is admitted)
	solo := model.Resource{Name: "solo",
		Fields:   []model.Field{{Name: "state", Type: model.String, Enum: []string{"new", "proved"}, Default: "new"}},
		Actions:  []model.Action{{Name: "prove", Field: "state", To: "proved", From: []string{"new"}}},
		Only:     map[string]string{"prove": "h"},
		Confirms: map[string]bool{"prove": true},
	}
	soloReq := model.Request{Resource: "solo", Op: model.OpPatch, Action: "prove", Handler: "h", Old: old, New: model.Record{"id": "1", "state": "proved"}}
	if !confirmsFact(t.Context(), solo, soloReq) {
		t.Error("solo: the confirming write of its own handler is refused, so the case below proves nothing")
	}
	soloReq.New = nil
	if confirmsFact(t.Context(), solo, soloReq) {
		t.Error("solo with no record left: true, want false (the New conjunct alone refuses it)")
	}
	bare := r
	bare.Confirms = nil
	if confirmsFact(t.Context(), bare, base) {
		t.Error("confirmsFact with no Confirms: true, want false (Only alone admits nothing)")
	}
}
