// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// A value table types a $actor and $request slot as the judge does: from the one list of the facts. (A set is no scalar: no input is one.)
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

// What a body of an evaluate has to hold is asked before anything of the table, and of a file by the names of its routes.
func TestTheShapeOfAnEvaluateIsAskedFirst(t *testing.T) {
	t.Parallel()
	cat := AppOf(model.Link([]model.Resource{{Name: "bill", Plural: "bills", Fields: []model.Field{{Name: "stage", Type: model.String, Enum: []string{"new", "done"}}, {Name: "scan", Type: model.File, Optional: true}},
		Actions: []model.Action{{Name: "approve", Field: "stage", From: []string{"new"}, To: "done"}}}}))
	record := map[string]any{"stage": "new"}
	for name, c := range map[string]struct {
		resource string
		body     EvaluateBody
		said     string // "" for none
	}{
		"a value table with a record":      {"", EvaluateBody{RecordID: "x"}, "a value table is evaluated with inputs"},
		"a value table":                    {"", EvaluateBody{}, ""},
		"no action":                        {"bill", EvaluateBody{Record: record}, "action is required"},
		"an action that is none":           {"bill", EvaluateBody{Action: "pay", Record: record}, "one of approve, create, delete, download_scan"},
		"a list":                           {"bill", EvaluateBody{Action: "list", Record: record}, "not an action"},
		"the inputs of a permission table": {"bill", EvaluateBody{Action: "get", Record: record, Inputs: map[string]any{"a": 1}}, "are computed"},
		"a create of a record":             {"bill", EvaluateBody{Action: "create", Record: record}, "a create finds no record"},
		"no record":                        {"bill", EvaluateBody{Action: "get"}, "either record_id or record"},
		"two records":                      {"bill", EvaluateBody{Action: "get", RecordID: "x", Record: record}, "either record_id or record"},
		"a patch with nothing to change":   {"bill", EvaluateBody{Action: "patch", Record: record}, "new: patch takes"},
		"a get that sends something":       {"bill", EvaluateBody{Action: "get", Record: record, New: record}, "new: get takes nothing"},
		"a step":                           {"bill", EvaluateBody{Action: "approve", Record: record}, ""},
		"a download":                       {"bill", EvaluateBody{Action: "download_scan", Record: record}, ""},
	} {
		err := (&evaluation{j: &Judge{cat: cat}, resource: c.resource, body: c.body}).shape()
		if (err == nil) != (c.said == "") || err != nil && !strings.Contains(err.Error(), c.said) {
			t.Errorf("%s: %v, want %q", name, err, c.said)
		}
	}
}
