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

// TestAHookStepUpComesAfterTheRows (L7): a Hook's z0.StepUp is held as the Hook's ErrAsRule is held. The rows are asked first:
// a record the actor cannot get stays absent (the 404), a request a row refuses is a plain refusal (the 403), and only a request the rows
// allow ends in the step-up (the 401 with max_age). The same order on a create, a patch, an update, a delete and a restore.
func TestAHookStepUpComesAfterTheRows(t *testing.T) {
	t.Parallel()
	var allow map[model.Op]bool
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	note.Judge = func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if allow[req.Op] {
			return model.Allow(), nil
		}
		return model.Deny(), nil
	}
	note.Hook = func(context.Context, model.Request, map[string]any) error { return &model.StepUpError{MaxAge: 600} }
	rs := model.Link([]model.Resource{note})
	store := testdb.NewStore(t, rs...)
	seed := func(deleted bool) string {
		rec := model.NewRecord(model.Record{"title": "t"}, model.Stamp{})
		if deleted {
			rec = model.StampDelete(rec, model.Stamp{})
		}
		if err := store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("note", rec) }); err != nil {
			t.Fatal(err)
		}
		return rec["id"].(string)
	}
	live, gone := seed(false), seed(true)
	by := model.Stamp{}
	ops := map[model.Op]func(ctx context.Context, tx model.Tx) error{
		model.OpCreate: func(ctx context.Context, tx model.Tx) error {
			_, err := engine.OpCreate(ctx, tx, rs[0], model.Record{"title": "n"}, by)
			return err
		},
		model.OpPatch: func(ctx context.Context, tx model.Tx) error {
			_, _, err := engine.OpPatch(ctx, tx, rs[0], live, model.Record{"title": "p"}, by, 0)
			return err
		},
		model.OpUpdate: func(ctx context.Context, tx model.Tx) error {
			_, _, err := engine.OpUpdate(ctx, tx, rs[0], live, model.Record{"title": "u"}, engine.NamesOf(model.Record{"title": "u"}), by, 0)
			return err
		},
		model.OpDelete: func(ctx context.Context, tx model.Tx) error {
			_, _, err := engine.OpDelete(ctx, tx, rs[0], live, by, 0)
			return err
		},
		model.OpRestore: func(ctx context.Context, tx model.Tx) error {
			_, _, err := engine.OpRestore(ctx, tx, rs[0], gone, by, 0)
			return err
		},
	}
	const (
		none  = iota // no error: the record is absent for the actor (the 404)
		plain        // a refusal with no step-up (the 403)
		step         // the step-up (the 401 with max_age)
	)
	for op, run := range ops {
		create := op == model.OpCreate
		for name, c := range map[string]struct {
			allow map[model.Op]bool
			want  int
		}{
			"the rows allow":                {map[model.Op]bool{op: true, model.OpGet: true}, step},
			"a row refuses the write":       {map[model.Op]bool{model.OpGet: true}, plain},
			"the actor cannot get a record": {map[model.Op]bool{op: true}, map[bool]int{true: step, false: none}[create]},
			"nothing is allowed":            {map[model.Op]bool{}, map[bool]int{true: plain, false: none}[create]},
		} {
			t.Run(string(op)+"/"+name, func(t *testing.T) {
				allow = c.allow
				err := store.Do(t.Context(), func(tx model.Tx) error { return run(t.Context(), tx) })
				ref, refused := errors.AsType[*model.Refusal](err)
				if c.want == none {
					if err != nil {
						t.Fatalf("error %v, want none (not found)", err)
					}
					return
				}
				if !refused {
					t.Fatalf("error %v, want a refusal", err)
				}
				if got := ref.Why != nil && ref.Why.StepUp; got != (c.want == step) {
					t.Fatalf("the refusal is %+v, want the step-up %v", ref.Why, c.want == step)
				}
				if c.want == step && (ref.Why.MaxAge != 600 || ref.Why.Row != "" || ref.Cause != nil) {
					t.Errorf("the step-up is %+v (cause %v), want max_age 600 and no row", ref.Why, ref.Cause)
				}
			})
		}
	}
}
