// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestRequirementsLeaveMembershipAndDerivedActionsOpen(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "stage", Type: model.String}, {Name: "member", Type: model.String}},
		Actions: []model.Action{{Name: "finish", Field: "stage", From: []string{"open"}, To: "done"}}}
	cat := AppOf(model.Link([]model.Resource{res}))
	check := func(when, op, field, want string) {
		t.Helper()
		p := PlanOf(cat, "item", []byte(`{"hit":"PRIORITY","inputs":[{"name":"mine","value":{"count":{"resource":"item","where":{"field":"member","eq":{"ref":"$actor.id"}}}}}],"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"no","when":`+when+`,"then":{"effect":"deny"}},{"key":"yes","then":{"effect":"allow"}}]}`))
		if p.Closed != "" {
			t.Fatal(p.Closed)
		}
		n := model.Requirement{Operation: op, Fields: []string{field}, Written: []string{field}}
		if got := (review{ctx: t.Context()}).required(p, "account", n); got != want {
			t.Errorf("%s %s: got %s, want %s", op, field, got, want)
		}
	}
	check(`{"field":"$input.mine","gte":1}`, "patch", "member", uncertain)
	check(`{"field":"$request.action","eq":"finish"}`, "patch", "stage", uncertain)
	check(`{"field":"$request.action","eq":"finish"}`, "patch", "member", certainYes)
	check(`{"field":"$request.action","eq":"patch"}`, "finish", "member", uncertain)
	res.Hook = func(_ context.Context, _ model.Request, rec map[string]any) error {
		rec["stage"] = "done"
		return nil
	}
	cat = AppOf(model.Link([]model.Resource{res}))
	check(`{"field":"$request.action","eq":"finish"}`, "patch", "member", uncertain)
}

func TestReplacementComparesMasksAndMembership(t *testing.T) {
	t.Parallel()
	row := func(key string, fields ...string) map[string]any {
		then := map[string]any{}
		if fields != nil {
			then["fields"] = fields
		}
		return map[string]any{"key": key, "then": then}
	}
	a, b := row("same", "name"), row("same", "name")
	b["description"] = "new"
	table := func(person string, rows ...any) map[string]any {
		return map[string]any{"rows": rows, "inputs": []any{map[string]any{"name": "staff", "values": []string{person}}}}
	}
	out := map[string]any{}
	lost(out, table("a", a, row("narrow"), row("gone", "name")), table("b", b, row("narrow", "name")))
	if !slices.Equal(out["changed_masks"].([]string), []string{"narrow", "gone"}) || !slices.Equal(out["lost_inputs"].([]string), []string{"staff"}) {
		t.Fatal(out)
	}
}
