// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// What a create of a partitioned resource does about its partition column. The column of a record is the body's value (or the Hook's), else
// the one of the first parent the record names that the actor can GET (the required edges first, in the order they are declared, then the
// optional ones), else the one partition the actor may enter, else the create is refused with 400 required, naming the column. A parent that
// is absent, deleted or outside the get scope of the actor gives nothing, so a create naming the parent of another company answers as one
// naming an id that does not exist (no oracle of existence across partitions). The judge then asks about the filled record, and checkTargets
// holds every other edge to the same value.

// targets is what the actor can get of the records a write names, found once for the write: the fill reads the parents through it and
// checkTargets reuses what it read, one read of each target.
type targets struct {
	views map[string]targetView // by target resource, asked once
	seen  map[[2]string]seenTarget
}

// targetView is what the actor can get of a target resource: the records that satisfy fs, none when !can.
type targetView struct {
	fs  []model.Where
	can bool
}

// seenTarget is the answer for one target: ok when it is live and the get scope of the actor holds it.
type seenTarget struct {
	rec model.Record
	ok  bool
}

type targetsKey struct{}

// withTargets is ctx with a fresh targets for the one write that runs in it.
func withTargets(ctx context.Context) context.Context {
	return context.WithValue(ctx, targetsKey{}, &targets{})
}

// targetsFrom is the targets of the write, a fresh one when the write made none.
func targetsFrom(ctx context.Context) *targets {
	if t, ok := ctx.Value(targetsKey{}).(*targets); ok {
		return t
	}
	return &targets{}
}

// get is the live record id of resource when the actor can get it, ok false for an absent one, a deleted one and one the get scope hides.
// peers are the resources of the app (those of the record that names it).
func (t *targets) get(ctx context.Context, tx model.Tx, peers map[string]model.Resource, resource, id string) (model.Record, bool, error) {
	if s, done := t.seen[[2]string{resource, id}]; done {
		return s.rec, s.ok, nil
	}
	v, asked := t.views[resource]
	if !asked {
		p, known := peers[resource]
		if !known {
			p = model.Resource{Name: resource, Policy: model.Closed} // a target the app does not know has no rule: closed
		}
		p.Peers = peers // a peer has none of its own
		fs, can, _, err := canGet(ctx, tx, p)
		if err != nil {
			return nil, false, err
		}
		v = targetView{fs, can}
		if t.views == nil {
			t.views = map[string]targetView{}
		}
		t.views[resource] = v
	}
	var s seenTarget
	if v.can {
		rec, ok, err := GetLive(tx, resource, id)
		if err != nil {
			return nil, false, err
		}
		if ok {
			if s.ok, err = model.Matches(tx, v.fs, rec); err != nil {
				return nil, false, err
			}
			if s.ok {
				s.rec = rec
			}
		}
	}
	if t.seen == nil {
		t.seen = map[[2]string]seenTarget{}
	}
	t.seen[[2]string{resource, id}] = s
	return s.rec, s.ok, nil
}

// fillPartition gives rec, a record about to be created in r, its partition column when it has none (see above). It changes nothing for a
// resource that is not partitioned by a column, and keeps a value that is there, whatever it is: the judge and the keys refuse a wrong one.
func fillPartition(ctx context.Context, tx model.Tx, r model.Resource, rec model.Record) error {
	col := r.PartitionColumn()
	if col == "" || rec[col] != nil {
		return nil
	}
	tg := targetsFrom(ctx)
	for _, optional := range []bool{false, true} { // the required edges first, each group in declaration order
		for _, f := range r.Fields {
			id, _ := rec[f.Name].(string)
			tcol := r.Peers[f.Target].PartitionColumn()
			if f.Type != model.Ref || f.Optional != optional || f.Name == col || id == "" || tcol == "" || f.Target == r.Name && id == rec["id"] {
				continue
			}
			parent, ok, err := tg.get(ctx, tx, r.Peers, f.Target, id)
			if err != nil {
				return err
			}
			if v, _ := parent[tcol].(string); ok && v != "" {
				rec[col] = v
				return nil
			}
		}
	}
	// ponytail: the request's bound (a handler's or a flow step's create) is the next source here when core binds a request.
	roots, err := entitledRoots(ctx, tx, r)
	if err != nil {
		return err
	}
	if len(roots) == 1 {
		rec[col] = roots[0]
		return nil
	}
	return newInvalid([]FieldError{{Field: "/" + col, Code: model.CodeRequired, Detail: "name the partition: this actor may enter several, or none"}})
}

// maxSeats is the most entitlement rows of one member of the chain that entitledRoots reads: an actor with more than that holds many
// partitions and must name the one, as any actor of several does.
const maxSeats = 1000

// entitledRoots are the partitions the actor of ctx may enter, found from the entitlement rows: the roots every member of the chain holds
// (the actor, and for an agent the accounts it acts for). A member that is no id holds nothing, so the list is empty. It is the list the
// judge's partition row reads, as the entitlement rows are now.
func entitledRoots(ctx context.Context, tx model.Tx, r model.Resource) ([]string, error) {
	a := model.ActorFrom(ctx)
	members := []string{a.ID}
	if a.Kind == model.KindAgent {
		members = append(members, model.ViaIDs(a.Via)...)
	}
	var ids []string
	n, seen := 0, map[string]bool{}
	for _, m := range members {
		id := model.CanonicalID(m)
		if m == "" || seen[cmp.Or(id, m)] {
			continue
		}
		seen[cmp.Or(id, m)] = true
		n++
		if id != "" {
			ids = append(ids, id)
		}
	}
	e, user, root, ok := entitlement(r.Peers)
	if !ok || n == 0 || len(ids) < n {
		return nil, nil
	}
	var meet map[string]bool
	for _, id := range ids {
		seats, err := tx.List(e.Name, model.Query{
			Filters:   []model.Where{{Field: user, Type: model.Ref, Cmp: model.Eq, Value: id}},
			SortField: "created_at", SortType: model.Time, Limit: maxSeats + 1,
		})
		if err != nil {
			return nil, err
		}
		if len(seats) > maxSeats {
			return nil, nil
		}
		held := map[string]bool{}
		for _, s := range seats {
			if v, _ := s[root].(string); v != "" && model.IsLive(s) {
				held[v] = true
			}
		}
		if meet == nil {
			meet = held
			continue
		}
		for k := range meet {
			if !held[k] {
				delete(meet, k)
			}
		}
	}
	return slices.Sorted(maps.Keys(meet)), nil
}

// entitlement is the resource that says which partitions a user may enter, with the names of the fields that hold the user and the root: the
// assembly marks it by its root edge, and the unique of its user and root names the other.
func entitlement(peers map[string]model.Resource) (e model.Resource, user, root string, ok bool) {
	for _, p := range peers {
		if p.Partition.RootEdge == "" {
			continue
		}
		for _, u := range p.Uniques {
			if u.Field != "" || len(u.In) != 0 || u.Deferred || len(u.Names) != 2 {
				continue
			}
			for i, name := range u.Names {
				if f, found := p.Member(name); found && f.Name == p.Partition.RootEdge {
					if other, found := p.Member(u.Names[1-i]); found {
						return p, other.Name, f.Name, true
					}
				}
			}
		}
	}
	return model.Resource{}, "", "", false
}
