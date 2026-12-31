// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"slices"
	"strings"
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
	before := gridPlan(t, `{"key":"same","then":{"effect":"allow","fields":["stage"]}}`)
	after := gridPlan(t, `{"key":"same","then":{"effect":"allow","fields":["member"]}}`)
	for _, p := range []*Plan{after, gridPlan(t, `{"key":"same","then":{"effect":"allow"}}`)} {
		got := touched(before, p, []string{"stage", "member", "amount"})
		want := []string{"stage", "member"}
		if p != after {
			want = []string{"member", "amount"}
		}
		if len(got) == 0 || got[0].Before != certainYes || got[0].After != certainYes || !slices.Equal(got[0].Fields, want) {
			t.Fatal(got)
		}
	}
	input := func(name, word string) *Plan {
		raw := strings.Replace(gridTable, `"rows"`, `"inputs":[{"name":"`+name+`","value":"`+word+`"}],"rows"`, 1)
		p := PlanOf(gridApp(), "bill", []byte(raw+`{"key":"staff","when":{"field":"$input.`+name+`","eq":"a"},"then":{"effect":"allow"}}]}`))
		if p.Closed != "" {
			t.Fatal(p.Closed)
		}
		return p
	}
	if len(touched(input("list", "a"), input("list", "b"), nil)) == 0 || len(touched(input("list", "a"), input("renamed", "a"), nil)) != 0 {
		t.Fatal("input expansion")
	}
}
