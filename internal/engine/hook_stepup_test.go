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

// TestAHookStepUpComesAfterTheRows (Go-must 3, L7): a Hook's z0.StepUp is held as the Hook's ErrAsRule is held. The rows are asked first:
// a record the actor cannot get stays absent (the 404), a request a row refuses is a plain refusal (the 403), and only a request the rows
// allow ends in the step-up (the 401 with max_age). The same order on a create, a patch, an update, a delete and a restore.
func TestAHookStepUpComesAfterTheRows(t *testing.T) {
	var allow map[model.Op]bool
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	note.Policy = func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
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
	// each operation returns whether the record was found and the error
	ops := map[model.Op]func(ctx context.Context, tx model.Tx) (bool, error){
		model.OpCreate: func(ctx context.Context, tx model.Tx) (bool, error) {
			_, err := engine.OpCreate(ctx, tx, rs[0], model.Record{"title": "n"}, by)
			return true, err
		},
		model.OpPatch: func(ctx context.Context, tx model.Tx) (bool, error) {
			_, ok, err := engine.OpPatch(ctx, tx, rs[0], live, model.Record{"title": "p"}, by, 0)
			return ok, err
		},
		model.OpUpdate: func(ctx context.Context, tx model.Tx) (bool, error) {
			_, ok, err := engine.OpUpdate(ctx, tx, rs[0], live, model.Record{"title": "u"}, by, 0)
			return ok, err
		},
		model.OpDelete: func(ctx context.Context, tx model.Tx) (bool, error) {
			_, ok, err := engine.OpDelete(ctx, tx, rs[0], live, by, 0)
			return ok, err
		},
		model.OpRestore: func(ctx context.Context, tx model.Tx) (bool, error) {
			_, ok, err := engine.OpRestore(ctx, tx, rs[0], gone, by, 0)
			return ok, err
		},
	}
	for op, run := range ops {
		for name, c := range map[string]struct {
			allow    map[model.Op]bool
			found    bool // the record is there for the actor (a create always)
			stepUp   bool // the answer is the step-up
			refusal  bool // a refusal, the 403
			maxAge   int
			describe string
		}{
			"the rows allow":                {allow: map[model.Op]bool{op: true, model.OpGet: true}, found: true, stepUp: true, refusal: true, maxAge: 600},
			"a row refuses the write":       {allow: map[model.Op]bool{model.OpGet: true}, found: true, refusal: true},
			"the actor cannot get a record": {allow: map[model.Op]bool{op: true}, found: op == model.OpCreate, stepUp: op == model.OpCreate, refusal: op == model.OpCreate, maxAge: 600},
			"nothing is allowed":            {allow: map[model.Op]bool{}, found: op == model.OpCreate, refusal: op == model.OpCreate},
		} {
			t.Run(string(op)+"/"+name, func(t *testing.T) {
				allow = c.allow
				var found bool
				err := store.Do(t.Context(), func(tx model.Tx) (err error) {
					found, err = run(t.Context(), tx)
					return err
				})
				ref, refused := errors.AsType[*model.Refusal](err)
				switch {
				case c.refusal != refused || found != c.found:
					t.Fatalf("found %v, error %v; want found %v, a refusal %v", found, err, c.found, c.refusal)
				case !refused:
					return // a record the actor cannot get: 404, no error
				case c.stepUp != (ref.Why != nil && ref.Why.StepUp):
					t.Fatalf("the refusal is %+v, want the step-up %v", ref.Why, c.stepUp)
				case c.stepUp && (ref.Why.MaxAge != c.maxAge || ref.Why.Row != "" || ref.Cause != nil):
					t.Errorf("the step-up is %+v (cause %v), want max_age %d and no row", ref.Why, ref.Cause, c.maxAge)
				}
			})
		}
	}
}
