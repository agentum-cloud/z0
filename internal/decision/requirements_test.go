// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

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

// A step of a flow comes through no module, which is known. The kind of token
// that reads before there is a run is not.
func TestRequirementsKnowWhatAFlowHasNot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ when, phase, want string }{
		{`{"field":"$request.handler","eq":"mail"}`, "step", certainNo},
		{`{"field":"$request.handler","eq":"mail"}`, "before", certainNo},
		{`{"field":"$request.handler","ne":"mail"}`, "step", certainYes},
		{`{"field":"$request.token","eq":"run"}`, "step", certainYes},
		{`{"field":"$request.token","eq":"run"}`, "before", uncertain},
	} {
		p := gridPlan(t, `{"key":"r","when":`+c.when+`,"then":{"effect":"allow"}}`)
		if got := (review{ctx: t.Context()}).required(p, "account", model.Requirement{Operation: "get", Phase: c.phase}); got != c.want {
			t.Errorf("%s in the phase %s: %s, want %s", c.when, c.phase, got, c.want)
		}
	}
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

func TestRequirementSourcesAndMasks(t *testing.T) {
	t.Parallel()
	j := New([]model.Resource{gridApp().Resources["bill"]}, nil, Options{})
	rd := inForceReads{d: map[string]map[string]any{"d": {"id": "d", "active_version_id": "v"}}, versions: map[string]map[string]any{
		"v":    {"decision_id": "d", "table": storedForm(t, []byte(gridTable+`{"key":"some","then":{"effect":"allow","fields":["stage"]}}]}`))},
		"flow": {"id": "flow"},
	}}
	ask := model.Asks{Allowed: func(model.Request) error { return nil }, Hidden: func(string, model.Record) (map[string]bool, error) { return nil, nil }}
	v := model.Record{"flow_id": "flow"}
	always := []string{"id", "version", "created_kind"}
	warn := j.SourceWarnings("z0_flow", func(_ any, visit func(string, string, string, bool)) {
		for _, name := range append(always, "amount") {
			visit("bill", name, "/"+name, true)
		}
	})
	ws := warn(t.Context(), rd, model.Request{}, ask, v)
	if len(ws) != 1 || ws[0].(model.Record)["field"] != "/amount" {
		t.Errorf("warnings: %v", ws)
	}
	r := review{j: j, ctx: t.Context(), rd: rd, ask: ask, req: model.Request{Actor: "reader", At: time.Now()}}
	src := model.RequirementSource{StepID: "remove", Field: "/definition/steps/0/operationId"}
	n := model.Requirement{Resource: "bill", Phase: "step", Operation: "get", Fields: always, Sources: []model.RequirementSource{src}}
	if r.required(j.compiled("bill", rd.versions["v"]["table"]), "flow", n) != certainYes {
		t.Error("system fields made a get uncertain")
	}
	rows := r.requirements(v, []model.Requirement{n, n})["requirements"].([]model.Record)
	if len(rows) != 1 || rows[0]["verdict"] != certainYes || !slices.Equal(rows[0]["sources"].([]model.RequirementSource), n.Sources) {
		t.Errorf("group: %v", rows)
	}
	for _, name := range []string{"created_by", "updated_by", "amount"} {
		n.Fields = []string{name}
		if r.required(j.compiled("bill", rd.versions["v"]["table"]), "flow", n) != uncertain {
			t.Errorf("%s cannot be assumed visible", name)
		}
	}
}

func TestDriverReadsSkipSourceWarnings(t *testing.T) {
	t.Parallel()
	walks := 0
	warn := new(Judge).SourceWarnings("z0_flow", func(any, func(string, string, string, bool)) { walks++ })
	warn(t.Context(), nil, model.Request{Handler: "z0_flow"}, model.Asks{}, nil)
	run := model.WithActor(t.Context(), model.Actor{Token: &model.Token{Claims: map[string]any{"token_kind": TokenRun}}})
	warn(run, nil, model.Request{}, model.Asks{}, nil)
	warn(t.Context(), nil, model.Request{}, model.Asks{}, nil)
	if walks != 1 {
		t.Fatalf("%d walks, want one for the reader alone", walks)
	}
}
