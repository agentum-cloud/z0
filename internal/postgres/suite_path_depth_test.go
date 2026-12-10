// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"math/rand/v2"

	"github.com/agentum-cloud/z0/internal/model"
)

// The depth of a path and its downward form. The tests are named after Z0laws.Path pathK_exact, pathK_cycle_stops, down_reverses
// and the control down_live_only_breaks.

// folders makes n folders, the first the root, each under the one before: the i-th is i steps below the root.
func folders(w *listWorld, n int) []string {
	ids := make([]string, n)
	for i := range ids {
		rec := model.Record{}
		if i > 0 {
			rec["parent"] = ids[i-1]
		}
		ids[i] = w.id("folder", rec)
	}
	return ids
}

// A walk that finds an id more than K steps from its start cannot be computed, and a chain of exactly K steps can; a cycle still stops.
func pathDepth(w *listWorld) {
	k := model.DefaultPathDepth
	ids := folders(w, k+2) // the last is K + 1 steps from the root
	exact := w.add("item", model.Record{"folder": ids[k], "other": ids[0]})
	deep := w.add("item", model.Record{"folder": ids[k+1], "other": ids[0]})
	near := w.add("item", model.Record{"folder": ids[k+1], "other": ids[k+1]})
	w.in("a chain of exactly K steps", upInput, "other", "up", exact, model.TriTrue)
	w.in("a chain of K + 1 steps", upInput, "other", "up", deep, model.TriUnknown)
	w.in("K + 1 steps, the id asked is the start", upInput, "other", "up", near, model.TriUnknown)
	// a cycle within K computes: it finds no id deeper than K that it has not seen
	a := w.add("folder", model.Record{})
	b := w.id("folder", model.Record{"parent": a["id"]})
	a["parent"] = b
	w.set("folder", a)
	w.in("a cycle", upInput, "other", "up", w.add("item", model.Record{"folder": a["id"], "other": b}), model.TriTrue)
}

// members of the path from id along the edge parent of folder, up or down.
func (w *listWorld) walk(id string, down bool) map[any]bool {
	w.t.Helper()
	out := map[any]bool{}
	err := w.s.View(ctx, func(tx model.Tx) error {
		ms, ok, err := tx.Members(&model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent", Down: down,
			Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: id}}})
		if !ok {
			w.t.Errorf("the walk from %s (down %v) cannot be computed", id, down)
		}
		for _, m := range ms {
			out[m] = true
		}
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// On a forest, r is below x exactly when x is above r, a deleted middle node included (Path down_reverses).
func pathDownReverses(w *listWorld) {
	rng := rand.New(rand.NewPCG(5, 7)) // #nosec G404 -- a fixed seed: the forests must repeat, nothing here is secret
	for round := range 3 {
		var ids []string
		var recs []model.Record
		for i := range 12 {
			rec := model.Record{}
			if i > 0 && rng.IntN(4) > 0 {
				rec["parent"] = ids[rng.IntN(i)]
			}
			r := w.add("folder", rec)
			ids, recs = append(ids, r["id"].(string)), append(recs, r)
		}
		w.set("folder", deleted(recs[1+rng.IntN(len(recs)-1)]))
		up := map[string]map[any]bool{}
		for _, id := range ids {
			up[id] = w.walk(id, false)
		}
		for _, x := range ids {
			down := w.walk(x, true)
			for _, r := range ids {
				if down[r] != up[r][x] {
					w.t.Errorf("round %d: %s below %s is %v, %s above %s is %v", round, r, x, down[r], x, r, up[r][x])
				}
			}
		}
	}
}

// A list read downward holds what the upward form holds, and walks a deleted middle node as it does.
func pathDown(w *listWorld) {
	a, b, c := chain(w)
	out := w.id("folder", model.Record{})
	w.add("grant", model.Record{"folder": a["id"], "who": "u"})
	w.set("folder", deleted(b))
	inputs := mineInput + `,{"name":"dn","value":{"path":{"resource":"folder","edge":"parent","down":true,"from":{"ref":"$input.mine"}}}}`
	w.in("the start itself", inputs, "folder", "dn", w.add("item", model.Record{"folder": a["id"]}), model.TriTrue)
	w.in("below a deleted node", inputs, "folder", "dn", w.add("item", model.Record{"folder": c}), model.TriTrue)
	w.in("beside", inputs, "folder", "dn", w.add("item", model.Record{"folder": out}), model.TriFalse)
	w.in("a record with no folder", inputs, "folder", "dn", w.add("item", model.Record{}), model.TriUnknown)
}

// A downward walk of exactly K steps computes; one that finds an id K + 1 steps down cannot.
func pathDownDepth(w *listWorld) {
	k := model.DefaultPathDepth
	inputs := mineInput + `,{"name":"dn","value":{"path":{"resource":"folder","edge":"parent","down":true,"from":{"ref":"$input.mine"}}}}`
	ids := folders(w, k+1)
	w.add("grant", model.Record{"folder": ids[0], "who": "u"})
	last := w.add("item", model.Record{"folder": ids[k]})
	w.in("K steps below", inputs, "folder", "dn", last, model.TriTrue)
	w.id("folder", model.Record{"parent": ids[k]})
	w.in("one step more", inputs, "folder", "dn", last, model.TriUnknown)
}
