// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A write a Hook makes as another actor (a service) runs in the context of the write around it: the targets that write found for its actor
// (the parents it can GET, one read each) are never the ones the nested write reads, whose actor sees other records. The same actor keeps
// them (one read of each target); a write that makes no targets of its own gets a fresh, empty one.
func TestANestedWriteByAnotherActorDoesNotReadTheTargetsOfTheOuterOne(t *testing.T) {
	person := model.Actor{ID: "person", Kind: model.KindPerson}
	service := model.Actor{ID: "service", Kind: model.KindService}
	outer := withTargets(model.WithActor(t.Context(), person))
	mine := targetsFrom(outer)
	mine.seen = map[[2]string]seenTarget{{"parent", "x"}: {rec: model.Record{"id": "x"}, ok: true}} // what the person found

	if got := targetsFrom(outer); got != mine {
		t.Fatal("the same actor reads another targets: its parents would be read twice")
	}
	nested := targetsFrom(model.WithActor(outer, service))
	if nested == mine || len(nested.seen) != 0 {
		t.Errorf("a nested write by a service reads the targets of the person: %+v", nested)
	}
	if got := targetsFrom(model.WithActor(outer, model.Actor{ID: "person", Kind: model.KindAgent, Via: "service"})); got == mine {
		t.Error("an agent acting for the person reads the targets of the person alone")
	}
	if got := targetsFrom(t.Context()); got == nil || len(got.seen) != 0 {
		t.Errorf("a write that made no targets gets %+v, want an empty one", got)
	}
}
