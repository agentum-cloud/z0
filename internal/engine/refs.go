// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
)

// The law of references: a live record names only live targets (INV). Two checks keep it, both inside the write's
// transaction. A write that makes a record live (create, update, patch, restore) reads each target and refuses one that is not
// live; a delete reads the live records that name the one deleted and refuses while there is one. Under SERIALIZABLE the two
// reads and the writes cannot all happen: PostgreSQL aborts one of a create and a delete that cross, and the retry sees the other.
// The foreign key of the table is a second line: its violation means these checks were missed.

// Referenced is a delete that would leave a live record naming the deleted one.
type Referenced struct{ Resource, Field string }

func (e *Referenced) Error() string {
	return fmt.Sprintf("a live record of %s still names this one in %s", e.Resource, e.Field)
}

// checkTargets (check A) refuses a record that names a target the actor cannot get: one that is not live, or that the get scope of
// its own resource hides (it is refused as if absent). A record that names itself is skipped (it counts as live), so one that
// does so can be restored. A record that is deleted names nothing that matters, but its targets are checked all the same:
// the only writes that reach here make it live. It reads every target of the record, also one a patch did not change: that
// catches a row a migration left without a live target.
// One exception, for an app that partitions its data: the root edge of the entitlement resource (Partition.RootEdge, set by the assembly
// on that resource alone) is checked for the existence of the root and no more. The root is never read under the creator's scope and
// never returned: the creator of a root has no seat yet, so under its own scope the root is invisible and the first seat could not be
// written. A seat is a grant, and who may write one is the rule of the entitlement resource, which is the app's; the exception reaches
// no other edge, not even the user edge of the same resource. An id that names no live root is refused as before.
// ponytail: a patch of one field reads every Ref of the record; read only the changed ones when a hot path shows it.
func checkTargets(ctx context.Context, tx model.Tx, r model.Resource, rec model.Record) error {
	var errs []FieldError
	type view struct { // what the actor can get of a target resource: the records that satisfy fs, none when !can
		fs  []model.Where
		can bool
	}
	views := map[string]view{} // asked once for each target resource
	for _, f := range r.Fields {
		id, _ := rec[f.Name].(string)
		if f.Type != model.Ref || id == "" {
			continue
		}
		if f.Target == r.Name && id == rec["id"] {
			continue
		}
		if f.Name == r.Partition.RootEdge { // the one exception: the root edge of the entitlement is checked for existence alone
			_, ok, err := GetLive(tx, f.Target, id)
			if err != nil {
				return err
			}
			if !ok {
				errs = append(errs, unknownReference(f))
			}
			continue
		}
		v, asked := views[f.Target]
		if !asked {
			t, known := r.Peers[f.Target]
			if !known {
				t = model.Resource{Name: f.Target, Policy: model.Closed} // a target the app does not know has no rule: closed
			}
			t.Peers = r.Peers // a peer has none of its own
			fs, can, _, err := canGet(ctx, tx, t)
			if err != nil {
				return err
			}
			v = view{fs, can}
			views[f.Target] = v
		}
		seen := false
		if v.can {
			target, ok, err := GetLive(tx, f.Target, id)
			if err != nil {
				return err
			}
			if ok {
				if seen, err = model.Matches(tx, v.fs, target); err != nil {
					return err
				}
			}
		}
		if !seen {
			errs = append(errs, unknownReference(f))
		}
	}
	if errs == nil {
		return nil
	}
	inv := newInvalid(errs)
	inv.Code = model.CodeUnknownReference
	return inv
}

func unknownReference(f model.Field) FieldError {
	return FieldError{Field: "/" + f.Name, Code: model.CodeUnknownReference, Detail: fmt.Sprintf("field %q must name a record of %s that exists and is not deleted", f.Name, f.Target)}
}

// checkNotNamed (check B) refuses to delete record id of r while a live record names it. A record of r that names itself is not
// counted: it goes with the one deleted.
func checkNotNamed(tx model.Tx, r model.Resource, id string) error {
	for _, in := range r.Inbound {
		recs, err := tx.List(in.From, model.Query{
			Filters:   []model.Where{{Field: in.Field, Type: model.Ref, Cmp: model.Eq, Value: id}},
			SortField: "created_at", SortType: model.Time, Limit: 2,
		})
		if err != nil {
			return err
		}
		for _, rec := range recs {
			if in.From != r.Name || rec["id"] != id {
				return &Referenced{in.From, in.Field}
			}
		}
	}
	return nil
}
