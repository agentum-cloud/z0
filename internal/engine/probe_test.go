// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// A resource with no rule while another has one refuses every write, so the probe leaves every control of its records out.
func TestTheProbeLeavesOutEveryControlOfAClosedResource(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	tag := model.NewRecord(model.Record{"name": "x"}, model.Stamp{})
	if err := a.store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("tag", tag) }); err != nil {
		t.Fatal(err)
	}
	ops := []model.Op{model.OpUpdate, model.OpPatch, model.OpDelete}
	d, err := engine.Probe(as(t, "alice"), a.store, a.tag, tag["id"].(string), func(string, model.Record) []model.Op { return ops })
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		if !d.Has("tag", tag["id"].(string), op) {
			t.Errorf("%s of a record of a closed resource is offered", op)
		}
	}
}

func TestProbeOmitsRefusedRead(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	a.doc.Reads = []model.ReadOp{{Name: "preview", Required: []string{"title"}}}
	a.deny[model.OpPatch] = true
	id := a.id["da"]
	d, err := engine.Probe(as(t, "alice"), a.store, a.doc, id, func(string, model.Record) []model.Op { return []model.Op{"preview"} })
	if err != nil || !d.Has("doc", id, "preview") {
		t.Errorf("preview: denied %t, error %v", d.Has("doc", id, "preview"), err)
	}
}
