// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// A Hook that creates, as a service, a record naming a parent only the person can get, in the write of that person: the service is told the
// parent does not exist (the 400 unknown_reference of an id that names nothing), even though the person's own write, in the same Hook call,
// found the parent a moment before. What the person can get is never what the service can.
func TestAHookCreatingAsAServiceDoesNotSeeTheParentsOfThePerson(t *testing.T) {
	var (
		tx                    model.Tx
		item                  model.Resource
		personErr, serviceErr error
		person                           = model.Actor{ID: "person", Kind: model.KindPerson}
		service                          = model.Actor{ID: "service", Kind: model.KindService}
		stamp                            = func(a model.Actor) model.Stamp { return model.Stamp{At: listAt, By: a.ID} }
		hook                  model.Hook = func(ctx context.Context, _ model.Request, rec map[string]any) error {
			if rec["note"] != "outer" {
				return nil
			}
			as := func(a model.Actor) error {
				_, err := engine.OpCreate(model.WithActor(ctx, a), tx, item, model.Record{"bin_id": rec["bin_id"], "note": "inner"}, stamp(a))
				return err
			}
			personErr = as(person) // reads the bin as the person
			serviceErr = as(service)
			return nil
		}
	)
	allow := func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	rs := []model.Resource{
		{Name: "bin", Plural: "bins", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}},
			Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) { // the get scope of a service is empty
				if req.Kind == model.KindService {
					return model.Deny(), nil
				}
				return model.Allow(), nil
			}},
		{Name: "item", Plural: "items", Fields: []model.Field{{Name: "bin_id", Type: model.Ref, Target: "bin", Immutable: true}, {Name: "note", Type: model.String, MaxLength: 20, Optional: true}}, Policy: allow, Hook: hook},
	}
	peers := map[string]model.Resource{}
	for _, r := range rs {
		peers[r.Name] = r
	}
	for i := range rs {
		rs[i].Peers = peers
	}
	item = rs[1]
	store := memstore.New(rs...)
	ctx := model.WithActor(t.Context(), person)
	if err := store.Do(ctx, func(t2 model.Tx) error {
		tx = t2
		bin, err := engine.OpCreate(ctx, tx, rs[0], model.Record{"name": "b"}, stamp(person))
		if err != nil {
			return err
		}
		_, err = engine.OpCreate(ctx, tx, item, model.Record{"bin_id": bin["id"], "note": "outer"}, stamp(person))
		return err
	}); err != nil {
		t.Fatalf("the person's own write: %v", err)
	}
	if personErr != nil {
		t.Errorf("the person's create in the Hook: %v, want it made", personErr)
	}
	inv, ok := errors.AsType[*engine.Invalid](serviceErr)
	if !ok || inv.Code != model.CodeUnknownReference {
		t.Errorf("the service's create in the Hook: %v, want 400 unknown_reference", serviceErr)
	}
}
