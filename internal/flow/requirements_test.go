// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

func TestRequirementsObserveCriteria(t *testing.T) {
	t.Parallel()
	// A reference to the record is found by walking the criterion, independently of the trigger's input references.
	n, err := condition.ParseNode([]byte(`{"field":"amount","gt":{"ref":"$record.limit"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if fields := observed(&n, nil); !slices.Equal(fields, []string{"amount", "limit"}) {
		t.Errorf("fields of the comparison: %v", fields)
	}

	ops := NewOps([]model.Resource{{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "amount", Type: model.Int}, {Name: "limit", Type: model.Int}, {Name: "status", Type: model.String},
	}}})
	var def any
	if err := json.Unmarshal([]byte(`{
		"trigger":{"type":"order.patch","criteria":{"field":"$new.amount","gt":{"ref":"$old.limit"}}},
		"steps":[{"stepId":"w","wait":{"record":{"resource":"order","id":"$input.id"},"until":{"field":"status","eq":"$input.not_read"}}}]
	}`), &def); err != nil {
		t.Fatal(err)
	}
	got := ops.Requirements(def)
	trigger := []string{"amount", "id", "limit"}
	for phase, fields := range map[string][]string{"before": trigger, "manual": trigger, "wait": {"status"}} {
		if !slices.ContainsFunc(got, func(r model.Requirement) bool {
			return r.Phase == phase && r.Resource == "order" && r.Operation == "get" && slices.Equal(r.Fields, fields)
		}) {
			t.Errorf("%s needs %v, got %+v", phase, fields, got)
		}
	}
}

func TestRequirementsOfOwnedMove(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{{
		Name: "order", Plural: "orders",
		Fields:  []model.Field{{Name: "status", Type: model.String}, {Name: "note", Type: model.String}},
		Actions: []model.Action{{Name: "pay", Field: "status", From: []string{"open"}, To: "paid"}},
		Only:    map[string]string{"pay": "billing"},
	}})
	for _, c := range []struct {
		op, field   string
		unsupported bool
	}{
		{"update", "status", true},
		{"patch", "status", true},
		{"patch", "note", false},
	} {
		step := map[string]any{"stepId": "a", "operationId": c.op + "_order", "parameters": map[string]any{"id": model.NewID()}, "requestBody": map[string]any{c.field: "paid"}}
		got := ops.Requirements(map[string]any{"steps": []any{step}})
		if !slices.ContainsFunc(got, func(r model.Requirement) bool {
			return r.Operation == c.op && r.Unsupported == c.unsupported && slices.Equal(r.Written, []string{c.field})
		}) {
			t.Errorf("%s %s: want unsupported %t, got %+v", c.op, c.field, c.unsupported, got)
		}
	}
}

func TestRequirementOutputAndItemSources(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "note", Type: model.String}, {Name: "status", Type: model.String}}}})
	var def any
	if err := json.Unmarshal([]byte(`{"steps":[
		{"stepId":"make","operationId":"create_order","requestBody":{"note":"new"},"outputs":{"state":"$response.body#/status"}},
		{"stepId":"loop","each":{"operationId":"list_orders"},"steps":[
			{"stepId":"read","compute":{"a":"$item.status","b":{"ref":"$item.note"}}}]}]}`), &def); err != nil {
		t.Fatal(err)
	}
	got := ops.Requirements(def)
	for _, want := range []struct{ phase, step, field string }{
		{"step", "make", "0/requestBody/note"}, {"step", "make", "0/outputs/state"},
		{"each", "loop", "1/each/operationId"}, {"each", "read", "1/steps/0/compute/a"}, {"each", "read", "1/steps/0/compute/b/ref"},
	} {
		if !slices.ContainsFunc(got, func(n model.Requirement) bool {
			return n.Phase == want.phase && slices.Contains(n.Sources, model.RequirementSource{StepID: want.step, Field: base + "/steps/" + want.field})
		}) {
			t.Errorf("missing %v in %+v", want, got)
		}
	}
}
