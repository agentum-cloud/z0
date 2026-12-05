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
// A join resource is checked the same way when it declares the unique pair (child edge, parent edge), two edges to one resource: a write
// that makes a live link (a create, a restore, a change of either edge) is refused when U, the levels above the parent over live links,
// plus one, plus H, the levels below the child, pass K. The order of the pair does not matter: the other walk swaps U and H.
// ponytail: with a cycle (the new parent is below the record) the sum is an upper bound, so a write may be refused whose walk would
// compute; so it is for a join resource whose walks meet (a shortest walk may skip the new link). A pair of edges with no unique pair
// (an event such as transfers(from, to)) is checked at read only: the rule that a walked join resource declares one is the save's (15.7).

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
	for _, u := range r.Uniques {
		child, parent, ok := joinPair(r, u)
		if !ok {
			continue
		}
		c, _ := rec[child].(string)
		p, _ := rec[parent].(string)
		if c == "" || p == "" || old != nil && model.IsLive(old) && old[child] == c && old[parent] == p {
			continue
		}
		up, err := height(tx, walk{r.Name, child, parent, false}, p, k-1)
		if err == nil && up <= k-1 {
			var down int
			down, err = height(tx, walk{r.Name, parent, child, false}, c, k-1-up)
			up += down
		}
		if err != nil {
			return err
		}
		if up > k-1 {
			return &model.TooDeep{Field: parent, K: k}
		}
	}
	return nil
}

// joinPair is the child and the parent field of a unique pair u of two edges to one resource.
func joinPair(r model.Resource, u []string) (child, parent string, ok bool) {
	if len(u) != 2 {
		return "", "", false
	}
	c, okc := r.Member(u[0])
	p, okp := r.Member(u[1])
	if !okc || !okp || c.Type != model.Ref || p.Type != model.Ref || c.Target != p.Target {
		return "", "", false
	}
	return c.Name, p.Name, true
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
	h, err := height(tx, walk{resource, field, "id", true}, id, room)
	return h > room, err
}

func pathFrom(resource, field, from string, down bool) *model.Expr {
	return &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: resource, Field: field, Down: down,
		Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: from}}}
}

// walk is one direction of a walk: a step reads the rows of resource whose match names an id of the level and takes their take.
type walk struct {
	resource, match, take string
	deleted               bool // deleted rows are walked too (a self edge); a join resource walks live rows only
}

// height is the levels of the walk w from start, at most most + 1: more than most says the walk goes deeper than most. An id is
// counted at its first level, so a cycle stops.
func height(tx model.Tx, w walk, start string, most int) (int, error) {
	seen := map[string]bool{start: true}
	level := []string{start}
	for h := 0; h <= most; h++ {
		next, err := w.next(tx, level, seen)
		if err != nil || len(next) == 0 {
			return h, err
		}
		level = next
	}
	return most + 1, nil
}

// next is the ids one step from ids that are not in seen yet; they are added to it.
// ponytail: one read for each level and each MaxLimit of its ids; a table of the closure when a subtree of 100,000 records is moved.
func (w walk) next(tx model.Tx, ids []string, seen map[string]bool) ([]string, error) {
	var out []string
	for len(ids) > 0 {
		n := min(len(ids), model.MaxLimit)
		in := make([]any, n)
		for i, id := range ids[:n] {
			in[i] = id
		}
		ids = ids[n:]
		q := model.Query{
			Filters:   []model.Where{{Field: w.match, Type: model.Ref, Cmp: model.In, Value: in}},
			SortField: "created_at", SortType: model.Time, Limit: model.MaxLimit, IncludeDeleted: w.deleted,
		}
		for {
			rows, err := tx.List(w.resource, q)
			if err != nil {
				return nil, err
			}
			for _, rec := range rows {
				if id, _ := rec[w.take].(string); id != "" && !seen[id] {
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
