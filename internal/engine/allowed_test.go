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
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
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
