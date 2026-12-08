// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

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
	who   string                // the actor (and the agent behind it) the reads are for: another actor never reads them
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

// whoOf names the actor of ctx as the reads of targets depend on it: the id, the kind and the agent behind it.
func whoOf(ctx context.Context) string {
	a := model.ActorFrom(ctx)
	return string(a.Kind) + "|" + a.ID + "|" + a.Via
}

// withTargets is ctx with a fresh targets for the one write that runs in it, whose actor is the one of ctx. Every operation makes its own, so
// a write made inside another (a Hook's, a handler's, a flow step's) never reads what the write around it found.
func withTargets(ctx context.Context) context.Context {
	return context.WithValue(ctx, targetsKey{}, &targets{who: whoOf(ctx)})
}

// targetsFrom is the targets of the write, a fresh one when the write made none or when ctx now holds another actor (WithPrincipal).
func targetsFrom(ctx context.Context) *targets {
	if t, ok := ctx.Value(targetsKey{}).(*targets); ok && t.who == whoOf(ctx) {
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
	roots, _, err := partitionsOf(tx, r.Peers, request(ctx, r, model.OpCreate), "") // the list the judge reads, from the same memo
	if err != nil {
		return err
	}
	if len(roots) == 1 {
		rec[col] = roots[0]
		return nil
	}
	return newInvalid([]FieldError{{Field: "/" + col, Code: model.CodeRequired, Detail: "name the partition: this actor may enter several, or none"}})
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
