// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/agentum-cloud/z0/internal/model"
)

// The depth of a self edge at write. A path walks at most K steps (z0.policy.path_depth), so a write
// that sets a self edge of a record is refused when the walk from the deepest record of the subtree it moves would pass K: U + 1 + H > K,
// with U the steps above the new parent and H the height of the subtree below the record (0 for a create), both read before the write,
// in its transaction. Checking only U + 1 would let a leaf under the moved record pass K (reparent_parent_only_breaks). A write that leaves
// the edge as it is, a delete and a restore are not checked: the tree does not change (a deleted record is walked as a live one).
// A join resource is checked the same way when it declares the unique pair (child edge, parent edge), two edges to one resource: a write
// that makes a live link (a create, a restore, a change of either edge) is refused when U, the levels above the parent over live links,
// plus one, plus H, the levels below the child, pass K. The order of the pair does not matter: the other walk swaps U and H.
// ponytail: with a cycle (the new parent is below the record) the sum is an upper bound, so a write may be refused whose walk would
// compute; so it is for a join resource whose walks meet (a shortest walk may skip the new link). A pair of edges with no unique pair
// (an event such as transfers(from, to)) is checked at read only: the rule that a walked join resource declares one is the save's (15.7).

// checkDepth refuses with *model.TooDeep the write of rec (old is the stored record, nil for a create) that would pass K. An edge the caller's
// mask hides (hidden: reader.named) is left as it is when, and only when, the write does not name it, never by comparing values.
// Law: Path.reparent_keeps_depth
func checkDepth(ctx context.Context, tx model.Tx, r model.Resource, old, rec model.Record, hidden map[string]bool) error {
	k := model.DefaultPathDepth
	if r.PathDepth != nil {
		k = r.PathDepth(ctx)
	}
	// Law: MaskWrite.noninterference_any_order
	kept := func(name string, v any) bool {
		if changed, isHidden := hidden[name]; isHidden {
			return !changed
		}
		return old[name] == v
	}
	id, _ := rec["id"].(string)
	for _, f := range r.Fields {
		parent, _ := rec[f.Name].(string)
		if f.Type != model.Ref || f.Target != r.Name || parent == "" || old != nil && kept(f.Name, parent) {
			continue
		}
		var down *model.Expr
		if old != nil {
			down = pathFrom(r.Name, "", f.Name, id, true)
		}
		deep, err := tooDeep(tx, k, pathFrom(r.Name, "", f.Name, parent, false), down)
		if err != nil {
			return err
		}
		if deep {
			return &model.TooDeep{Field: f.Name, K: k}
		}
	}
	for _, u := range r.Uniques {
		child, parent, ok := r.JoinPair(u.Names)
		if !ok {
			continue
		}
		c, _ := rec[child].(string)
		p, _ := rec[parent].(string)
		if c == "" || p == "" || old != nil && model.IsLive(old) && kept(child, c) && kept(parent, p) {
			continue
		}
		// U over the links from the parent up, H over the links from the child down: the down walk is the up walk with key and edge swapped
		deep, err := tooDeep(tx, k, pathFrom(r.Name, child, parent, p, false), pathFrom(r.Name, parent, child, c, false))
		if err != nil {
			return err
		}
		if deep {
			return &model.TooDeep{Field: parent, K: k}
		}
	}
	return nil
}

// tooDeep says that U + 1 + H passes K, U the levels of the walk up and H of the walk down (nil: a new record, with no subtree). Each is
// one statement of the level walk, which reads each link once and stops past K (Tx.Depth).
// ponytail: a walk reads every link within K levels, the whole component of a connected graph (50,000 links: about 20 ms a walk); a table
// of the closure when a write must not read that much.
func tooDeep(tx model.Tx, k int, up, down *model.Expr) (bool, error) {
	u, err := tx.Depth(up)
	if err != nil || u+1 > k || down == nil {
		return u+1 > k, err
	}
	h, err := tx.Depth(down)
	return u+1+h > k, err
}

// pathFrom is the path of resource from the id from: key is the column of a row's own end ("" for a self edge: id), field the other end.
func pathFrom(resource, key, field, from string, down bool) *model.Expr {
	return &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: resource, Key: key, Field: field, Down: down,
		Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: from}}}
}
