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

const depthK = 3

// staff is employees that name a manager among themselves, with K = 3 in the store and in the resource (Z0laws Path.reparent_keeps_depth).
func staff(t *testing.T) (model.Resource, model.Store) {
	k := func(context.Context) int { return depthK }
	rs := model.Link([]model.Resource{{Name: "employee", Plural: "employees", PathDepth: k,
		Fields: []model.Field{{Name: "manager_id", Type: model.Ref, Target: "employee", Optional: true, Filter: true}, {Name: "note", Type: model.String, Optional: true}}}})
	return rs[0], testdb.NewStore(t, rs...)
}

// chain makes n employees, the first the root and each under the one before, and returns their ids.
func chain(t *testing.T, tx model.Tx, r model.Resource, n int) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		rec := model.Record{}
		if i > 0 {
			rec["manager_id"] = ids[i-1]
		}
		out, err := engine.OpCreate(t.Context(), tx, r, rec, model.Stamp{})
		if err != nil {
			t.Fatalf("employee %d of the chain: %v", i, err)
		}
		ids[i] = out["id"].(string)
	}
	return ids
}

func tooDeep(err error) bool {
	d, ok := errors.AsType[*model.TooDeep](err)
	return ok && d.Field == "manager_id" && d.K == depthK
}

// A create under a record K steps from its root is refused; one under a record K - 1 steps from it passes (U + 1 <= K).
func TestACreateThatPassesKIsRefused(t *testing.T) {
	t.Parallel()
	r, s := staff(t)
	err := s.Do(t.Context(), func(tx model.Tx) error {
		ids := chain(t, tx, r, depthK+1) // the last is K steps below the root: exactly K
		if _, err := engine.OpCreate(t.Context(), tx, r, model.Record{"manager_id": ids[depthK]}, model.Stamp{}); !tooDeep(err) {
			t.Errorf("a create K + 1 steps below the root: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A subtree moved under a parent that pushes its deepest leaf to K + 1 is refused by an update and by a patch, and one that lands at exactly K passes.
func TestAMoveThatPassesKIsRefused(t *testing.T) {
	t.Parallel()
	r, s := staff(t)
	err := s.Do(t.Context(), func(tx model.Tx) error {
		b := chain(t, tx, r, 3) // b[2] is 2 steps below b[0]
		a := chain(t, tx, r, 2) // a[1] is under a[0]: a[0] has a subtree of height 1
		by := model.Stamp{}
		if _, _, err := engine.OpPatch(t.Context(), tx, r, a[0], model.Record{"manager_id": b[2]}, by, 0); !tooDeep(err) {
			t.Errorf("a patch that puts the leaf at K + 1: %v", err)
		}
		if _, _, err := engine.OpUpdate(t.Context(), tx, r, a[0], model.Record{"manager_id": b[2]}, engine.NamesOf(model.Record{"manager_id": b[2]}), by, 0); !tooDeep(err) {
			t.Errorf("an update that puts the leaf at K + 1: %v", err)
		}
		if _, ok, err := engine.OpPatch(t.Context(), tx, r, a[0], model.Record{"manager_id": b[1]}, by, 0); err != nil || !ok {
			t.Errorf("a patch that puts the leaf at exactly K: %v", err)
		}
		// a second move in the same transaction is checked against the first: a[0] is now at depth 2, with a leaf at 3
		c := chain(t, tx, r, 1)
		if _, _, err := engine.OpPatch(t.Context(), tx, r, c[0], model.Record{"manager_id": a[1]}, by, 0); !tooDeep(err) {
			t.Errorf("a move under the leaf the first move put at K: %v", err)
		}
		// a write that leaves the parent alone is not checked
		if _, ok, err := engine.OpPatch(t.Context(), tx, r, a[1], model.Record{"note": "x"}, by, 0); err != nil || !ok {
			t.Errorf("a patch of another field: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
