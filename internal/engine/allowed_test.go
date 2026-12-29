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

// Policy.deny_by_default at the question: AllowedIn answers nil only for the request its rule allows, and a refusal for the one it denies.
func TestAllowedInAnswersTheRule(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String, Optional: true}},
		Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
			if req.Actor == "mallory" {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}})
	s := testdb.NewStore(t, rs...)
	peers := map[string]model.Resource{"note": rs[0]}
	for actor, ok := range map[string]bool{"alice": true, "mallory": false} {
		ctx := model.WithActor(t.Context(), model.Actor{ID: actor})
		var err error
		if serr := s.Do(ctx, func(tx model.Tx) error {
			err = engine.AllowedIn(ctx, tx, peers, model.Request{Resource: "note", Op: model.OpCreate, New: model.Record{"text": "x"}})
			return nil
		}); serr != nil {
			t.Fatal(serr)
		}
		if ok != (err == nil) || !ok && !errors.Is(err, model.ErrForbidden) {
			t.Errorf("%s's create: %v, want allowed %v", actor, err, ok)
		}
	}
}

func TestRequiredReadFields(t *testing.T) {
	t.Parallel()
	note := model.Resource{Name: "note", Writers: true, Fields: []model.Field{
		{Name: "title", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}, {Name: "text", Type: model.String},
	}, Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
		v := model.Allow()
		v.Mask = map[string]model.Cond{"text": model.CondAny()}
		return v, nil
	}}
	peers := map[string]model.Resource{"note": note}
	rec := model.NewRecord(model.Record{"title": "a", "text": "b", "pin": "c"}, model.Stamp{By: "alice"})
	for field, visible := range map[string]bool{"title": true, "id": true, model.WritersField: false, "missing": false, "pin": false, "text": false} {
		req := model.Request{Resource: "note", Op: model.OpGet, Old: rec, RequireFields: []string{field}}
		err := engine.AllowedOn(t.Context(), nil, peers, req)
		if visible && err != nil || !visible && !errors.Is(err, model.ErrForbidden) {
			t.Errorf("require %s: %v, want visible %t", field, err, visible)
		}
	}
}
