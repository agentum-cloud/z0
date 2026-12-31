// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The operation says each refusal of its own.
func TestATrialSaysItsRefusals(t *testing.T) {
	t.Parallel()
	var got []string
	for _, o := range new(Judge).Read().Outcomes {
		if o.Status == 422 {
			got = append(got, o.Code)
		}
	}
	if want := []string{model.CodeNotShown, model.CodeListNotShown, model.CodeHookRefused}; !slices.Equal(got, want) {
		t.Errorf("422 of %v, want %v", got, want)
	}
}

func billPlan(t *testing.T, rows string) *Plan {
	t.Helper()
	cat := AppOf(model.Link([]model.Resource{{Name: "bill", Plural: "bills", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}}}}))
	p := PlanOf(cat, "bill", []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[`+rows+`]}`))
	if p.Closed != "" {
		t.Fatal(p.Closed)
	}
	return p
}

// An allow row that an empty fact of the request keeps from being TRUE is no part of its judging; a deny row that the same fact leaves unknown stays, for it refuses.
func TestAnEmptyFactDropsAnAllowRowAndNoDenyRow(t *testing.T) {
	t.Parallel()
	const when = `"when":{"all":[{"field":"$actor.id","eq":"ana"},{"field":"title","eq":"a"}]}`
	as, ds, _, _, err := billPlan(t, `{"key":"lets",`+when+`,"then":{"effect":"allow"}},{"key":"stops",`+when+`,"then":{"effect":"deny"}}`).Gather(model.Request{Resource: "bill", Op: model.OpGet, At: time.Now()}, Credential{})
	if err != nil || len(as) != 0 || len(ds) != 1 {
		t.Errorf("%d allow rows and %d deny rows, %v: want none and one", len(as), len(ds), err)
	}
}

// What no answer shows is hidden in a trial by the rows of everybody: a secret, and who wrote a record. In the word on a refusal the writers are asked for by another way.
func TestNoAnswerShowsTheWritersInATrial(t *testing.T) {
	t.Parallel()
	req := model.Request{Resource: "bill", Op: model.OpGet, Actor: "ana", At: time.Now()}
	s := func(tried *Facts) *sight {
		return &sight{p: billPlan(t, `{"key":"all","then":{"effect":"allow"}}`), req: req, tried: tried}
	}
	for field, want := range map[string][2]bool{"title": {false, false}, "pin": {true, true}, model.WritersName: {true, false}} {
		for i, tried := range []*Facts{new(Facts), nil} {
			if got, err := s(tried).hidden(field); err != nil || got != want[i] {
				t.Errorf("%s, in a trial %v: hidden %v %v, want %v", field, tried != nil, got, err, want[i])
			}
		}
	}
}
