// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// What a document says of a step that the rows refuse: the row that the told facts settle on the record the step leaves and on the stored one, with its title,
// and nothing where they do not settle both, where two rows refuse the two, or where the refusal is not the rows' own.
// Law: Controls.refused_is_so
func TestAStepThatIsRefusedNamesTheOneRow(t *testing.T) {
	t.Parallel()
	type told struct {
		row  model.RowName
		told bool
		err  error
	}
	first, second := model.RowName{Key: "not-your-own", Title: "Người khác phải duyệt"}, model.RowName{Key: "large"}
	none := model.RowName{}
	why := &model.Why{Table: "bills", Row: first.Key, RowTitle: first.Title, Code: model.CodeForbidden}
	for name, c := range map[string]struct {
		left, stored told
		why          *model.Why
		noTells      bool
		want         *engine.Step
	}{
		"one row refuses both":                {left: told{row: first, told: true}, stored: told{row: first, told: true}, why: why, want: &engine.Step{Table: "bills", Row: first.Key, RowTitle: first.Title}},
		"a row refuses what it leaves":        {left: told{row: second, told: true}, stored: told{row: none, told: true}, why: why, want: &engine.Step{Table: "bills", Row: second.Key}},
		"a row refuses what is stored":        {left: told{row: none, told: true}, stored: told{row: second, told: true}, why: why, want: &engine.Step{Table: "bills", Row: second.Key}},
		"two rows refuse the two":             {left: told{row: first, told: true}, stored: told{row: second, told: true}, why: why},
		"no row is told to refuse":            {left: told{row: none, told: true}, stored: told{row: none, told: true}, why: why},
		"the one is not settled":              {left: told{row: first, told: true}, stored: told{row: none}, why: why},
		"the other is not settled":            {left: told{row: none}, stored: told{row: first, told: true}, why: why},
		"a row that is named and not settled": {left: told{row: first}, stored: told{row: first, told: true}, why: why},
		"the question cannot be answered":     {left: told{row: first, told: true}, stored: told{row: first, told: true, err: errors.New("a table nobody can compute")}, why: why},
		"nobody can say which row":            {why: why, noTells: true},
		"no row had a word in it":             {left: told{row: first, told: true}, stored: told{row: first, told: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bill := model.Resource{Name: "bill", Plural: "bills", Fields: []model.Field{{Name: "status", Type: model.String, Enum: []string{"open", "paid"}}},
				Actions: []model.Action{{Name: "pay", Field: "status", From: []string{"open"}, To: "paid"}},
				Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
					if req.Op == model.OpGet {
						return model.Allow(), nil
					}
					d := model.Deny()
					d.Why = c.why
					return d, nil
				}}
			if !c.noTells {
				bill.Tells = func(_ context.Context, _ model.Reader, _ model.Request, rec model.Record, _ func(model.Cond) (bool, error)) (model.RowName, bool, error) {
					said := c.stored
					if rec["status"] == "paid" { // the record that the step leaves
						said = c.left
					}
					return said.row, said.told, said.err
				}
			}
			rs := model.Link([]model.Resource{bill})
			store := testdb.NewStore(t, rs...)
			rec := model.NewRecord(model.Record{"status": "open"}, model.Stamp{})
			if err := store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("bill", rec) }); err != nil {
				t.Fatal(err)
			}
			id := rec["id"].(string)
			ctx := model.WithActor(t.Context(), model.Actor{ID: "ana"})
			d, err := engine.Probe(ctx, store, rs[0], id, func(string, model.Record) []model.Op { return []model.Op{"pay"} })
			if err != nil || !d.Has("bill", id, "pay") {
				t.Fatalf("the step is offered: %v", err)
			}
			step, ok := d.Refused("bill", id, "pay")
			if ok != (c.want != nil) || c.want != nil && step != *c.want {
				t.Errorf("the document says %+v (%t), want %+v", step, ok, c.want)
			}
		})
	}
}
