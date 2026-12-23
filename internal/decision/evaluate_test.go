// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// TestTheRecordsAnEvaluateJudges: the version in force is judged on the stored record for a get and a delete, and, for an action, on the
// record the action leaves (its field set to its To) then the stored one, with Old and New set; no record is a 404.
func TestTheRecordsAnEvaluateJudges(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "status", Type: model.String}},
		Actions: []model.Action{{Name: "approve", Field: "status", From: []string{"new"}, To: "approved"}}}
	j := New([]model.Resource{item}, nil, Options{})
	rec := map[string]any{"id": "r", "status": "new"}
	for _, op := range []model.Op{model.OpGet, model.OpDelete} {
		e := &Evaluator{req: model.Request{Op: op}}
		if got := j.stored(e, &Evaluation{record: rec}, "item"); len(got) != 1 || got[0]["status"] != "new" {
			t.Errorf("%s: judged on %v, want the stored record", op, got)
		}
	}
	e := &Evaluator{req: model.Request{Op: model.OpPatch, Action: "approve"}}
	got := j.stored(e, &Evaluation{record: rec}, "item")
	if len(got) != 2 || got[0]["status"] != "approved" || got[1]["status"] != "new" || e.req.New["status"] != "approved" || e.req.Old["status"] != "new" {
		t.Errorf("an action: judged on %v (old %v new %v), want the record it leaves then the stored one", got, e.req.Old, e.req.New)
	}
	if rec["status"] != "new" {
		t.Errorf("the stored record was changed: %v", rec)
	}
	ev := &Evaluation{}
	if got := j.stored(&Evaluator{req: model.Request{Op: model.OpGet}}, ev, "item"); got != nil || ev.status != 404 {
		t.Errorf("no record: %v, status %d, want none and 404", got, ev.status)
	}
}

// The draft contract types a $actor and $request slot as the judge does: from the one list of the facts. (A set is no scalar: no input is one.)
func TestSlotKindsAreTheFactsOwn(t *testing.T) {
	t.Parallel()
	e := &Evaluator{res: model.Resource{Name: "value table"}}
	env := FactsOf(e.res, e.req, e.cr).env(e.res)
	for _, slot := range []string{"actor", "request"} {
		for _, f := range env.Slots[slot].Fields {
			if strings.HasPrefix(f.Kind, "[]") {
				continue
			}
			kinds, err := e.kinds([]condition.Input{{Name: "x", Value: condition.Value{Kind: condition.Ref, Slot: slot, Field: f.Name}}})
			if err != nil || kinds["x"] != f.Kind {
				t.Errorf("$%s.%s: %q %v, the judge has %s", slot, f.Name, kinds["x"], err, f.Kind)
			}
		}
	}
}

// A version the caller may not get, or that is of another decision, is a 404 as one that is not there.
func TestAnEvaluateOfAVersionThatIsNotThereIsNotFound(t *testing.T) {
	t.Parallel()
	ev := &Evaluation{status: 200}
	noVersion(ev)
	if a, ok := ev.problem().(*model.Answer); !ok || a.Status != 404 || a.Code != model.CodeNotFound {
		t.Errorf("%+v, want a 404 %s", ev.problem(), model.CodeNotFound)
	}
}
