// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/agentum-cloud/z0/internal/model"
)

// The depth of a self edge at write (Z0laws Path.reparent_keeps_depth). A path walks at most K steps (z0.policy.path_depth), so a write
// that sets a self edge of a record is refused when the walk from the deepest record of the subtree it moves would pass K: U + 1 + H > K,
// with U the steps above the new parent and H the height of the subtree below the record (0 for a create), both read before the write,
// in its transaction. Checking only U + 1 would let a leaf under the moved record pass K (reparent_parent_only_breaks). A write that leaves
// the edge as it is, a delete and a restore are not checked: the tree does not change (a deleted record is walked as a live one).
// ponytail: with a cycle (the new parent is below the record) the sum is an upper bound, so a write may be refused whose walk would
// compute; a join resource (a path with a key) is checked at read only.

// checkDepth refuses with *model.TooDeep the write of rec (old is the stored record, nil for a create) that would pass K.
func checkDepth(ctx context.Context, tx model.Tx, r model.Resource, old, rec model.Record) error {
	k := model.DefaultPathDepth
	if r.PathDepth != nil {
		k = r.PathDepth(ctx)
	}
	id, _ := rec["id"].(string)
	for _, f := range r.Fields {
		parent, _ := rec[f.Name].(string)
		if f.Type != model.Ref || f.Target != r.Name || parent == "" || old != nil && old[f.Name] == parent {
			continue
		}
		deep, err := tooDeep(tx, r.Name, f.Name, id, parent, k, old != nil)
		if err != nil {
			return err
		}
		if deep {
			return &model.TooDeep{Field: f.Name, K: k}
		}
	}
	return nil
}

// tooDeep says that making parent the value of the edge of record id would pass K; moved is false for a record that is new, with no subtree.
func tooDeep(tx model.Tx, resource, field, id, parent string, k int, moved bool) (bool, error) {
	// the walk up from the parent: the store refuses it past K steps, and else its ids are the chain, one for each step (a cycle repeats none)
	up, ok, err := tx.Members(pathFrom(resource, field, parent, false))
	if err != nil || !ok {
		return !ok, err
	}
	seen := map[any]bool{}
	for _, v := range up {
		seen[v] = true
	}
	room := k - len(seen) // H may be this much: U + 1 + H <= K with U = len(seen) - 1
	if room < 0 {
		return true, nil
	}
	if !moved {
		return false, nil
	}
	below := map[string]bool{id: true}
	level := []string{id}
	for h := 1; ; h++ {
		next, err := children(tx, resource, field, level, below)
		if err != nil || len(next) == 0 {
			return false, err
		}
		if h > room {
			return true, nil
		}
		level = next
	}
}

func pathFrom(resource, field, from string, down bool) *model.Expr {
	return &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: resource, Field: field, Down: down,
		Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: from}}}
}

// children are the records, deleted ones too, whose edge names one of ids and that are not in seen yet; they are added to it.
// ponytail: one read for each level of the subtree and each MaxLimit of its ids; a table of the closure when a subtree of 100,000 records is moved.
func children(tx model.Tx, resource, field string, ids []string, seen map[string]bool) ([]string, error) {
	var out []string
	for len(ids) > 0 {
		n := min(len(ids), model.MaxLimit)
		in := make([]any, n)
		for i, id := range ids[:n] {
			in[i] = id
		}
		ids = ids[n:]
		q := model.Query{
			Filters:   []model.Where{{Field: field, Type: model.Ref, Cmp: model.In, Value: in}},
			SortField: "created_at", SortType: model.Time, Limit: model.MaxLimit, IncludeDeleted: true,
		}
		for {
			rows, err := tx.List(resource, q)
			if err != nil {
				return nil, err
			}
			for _, rec := range rows {
				if id, _ := rec["id"].(string); !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			}
			if len(rows) < model.MaxLimit {
				break
			}
			last := rows[len(rows)-1]
			q.After = &model.Position{Value: last["created_at"], ID: last["id"].(string)}
		}
	}
	return out, nil
}
