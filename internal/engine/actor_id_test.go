// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The id of an Actor resource is z0's: a create from outside that names one is the fault /id invalid_id; an own write (a Do's) keeps it; a
// resource that is no actor's keeps the id of a client.
func TestPrepareCreateActorID(t *testing.T) {
	t.Parallel()
	id := model.NewID()
	actor := model.Resource{Name: "flow", Actor: true, Fields: []model.Field{{Name: "name", Type: model.String}}}
	plain := model.Resource{Name: "note", Fields: actor.Fields}
	for _, c := range []struct {
		what string
		r    model.Resource
		own  bool
		ok   bool
	}{
		{"an actor's, from outside", actor, false, false},
		{"an actor's, an own write", actor, true, true},
		{"no actor's, from outside", plain, false, true},
	} {
		rec := model.Record{"id": id, "name": "x"}
		err := PrepareCreate(c.r, rec, c.own)
		if c.ok {
			if err != nil || rec["id"] != id {
				t.Errorf("%s: %v id %v, want the id kept", c.what, err, rec["id"])
			}
			continue
		}
		inv, isInv := errors.AsType[*Invalid](err)
		if !isInv || len(inv.Errs) != 1 || inv.Errs[0].Field != "/id" || inv.Errs[0].Code != model.CodeInvalidID {
			t.Errorf("%s: %v, want the fault /id invalid_id", c.what, err)
		}
	}
	rec := model.Record{"name": "x"} // no id: nothing to refuse
	if err := PrepareCreate(actor, rec, false); err != nil {
		t.Errorf("an actor's create with no id: %v", err)
	}
}
