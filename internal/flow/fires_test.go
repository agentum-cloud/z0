// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A JSON field has no order, so its change is the change of what it marshals to: a []string and a []any of the same members are one value.
func TestFiresReadsAJSONFieldAsItMarshals(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{{Name: "order", Fields: []model.Field{{Name: "tags", Type: model.JSON}}}})
	def := map[string]any{"trigger": map[string]any{"type": "order.update", "fields": []any{"tags"}}}
	at := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	same, err := ops.Fires("order", def, at, map[string]any{"tags": []any{"a"}}, map[string]any{"tags": []string{"a"}})
	if err != nil || same {
		t.Errorf("a json field of the same members: fires %v (%v), want false", same, err)
	}
	diff, err := ops.Fires("order", def, at, map[string]any{"tags": []any{"a"}}, map[string]any{"tags": []string{"b"}})
	if err != nil || !diff {
		t.Errorf("a json field that changed: fires %v (%v), want true", diff, err)
	}
}

// TestFiresReadsAChangeAsTheEngineDoes: a trigger that lists fields fires when one of them differs by the order of its type (Int -0 is 0),
// and by the stored form for a field the app no longer declares (D2).
func TestFiresReadsAChangeAsTheEngineDoes(t *testing.T) {
	t.Parallel()
	ops := NewOps([]model.Resource{{Name: "order", Fields: []model.Field{{Name: "amount", Type: model.Int}}}})
	def := map[string]any{"trigger": map[string]any{"type": "order.update", "fields": []any{"amount", "gone"}}}
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		old, new map[string]any
		fires    bool
	}{
		"Int -0 is 0":                      {map[string]any{"amount": json.Number("0")}, map[string]any{"amount": json.Number("-0")}, false},
		"an Int that changed":              {map[string]any{"amount": json.Number("1")}, map[string]any{"amount": json.Number("2")}, true},
		"an undeclared field that changed": {map[string]any{"amount": json.Number("1"), "gone": "a"}, map[string]any{"amount": json.Number("1"), "gone": "b"}, true},
		"nothing changed":                  {map[string]any{"amount": json.Number("1"), "gone": "a"}, map[string]any{"amount": json.Number("1"), "gone": "a"}, false},
	} {
		if got, err := ops.Fires("order", def, at, c.old, c.new); err != nil || got != c.fires {
			t.Errorf("%s: fires %v, want %v (%v)", name, got, c.fires, err)
		}
	}
}
