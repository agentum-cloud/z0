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
// catches a row a migration left without a live target. The reads are the write's targets (a create's fill has read some already).
// Two exceptions, for an app that partitions its data. The root edge of the entitlement resource (Partition.RootEdge, set by the assembly
// on that resource alone) is checked for the existence of the root and no more: the root is never read under the creator's scope and
// never returned, because the creator of a root has no seat yet, so under its own scope the root is invisible and the first seat could not
// be written. A seat is a grant, and who may write one is the rule of the entitlement resource, which is the app's; the exception reaches
// no other edge, not even the user edge of the same resource. An id that names no live root is refused as before. The partition edge of a
// partitioned record is not read at all: the judge's row proves the root is one the actor may enter, the live seat that entitles it keeps
// the root alive (checkNotNamed), and on PostgreSQL the key proves it again.
// ponytail: a patch of one field reads every Ref of the record; read only the changed ones when a hot path shows it.
func checkTargets(ctx context.Context, tx model.Tx, r model.Resource, rec model.Record) error {
	var errs []FieldError
	tg := targetsFrom(ctx)
	col := r.PartitionColumn()
	for _, f := range r.Fields {
		id, _ := rec[f.Name].(string)
		if f.Type != model.Ref || id == "" {
			continue
		}
		if f.Target == r.Name && id == rec["id"] {
			continue
		}
		if f.Name == col { // the partition edge: nothing to read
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
		target, seen, err := tg.get(ctx, tx, r.Peers, f.Target, id)
		if err != nil {
			return err
		}
		if seen && sameRowRequired(r, f) { // an actor of several partitions gets the target through its scope: the edge must still stay inside
			seen = samePartition(r, rec, r.Peers[f.Target], target)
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

// An edge stays inside the partition. A record of a partitioned resource that names a record of another partitioned resource must name
// one of its own partition, whatever the actor may enter: a record of another partition is answered as one that does not exist
// (unknown_reference, the same body). The edges that are no concern: to a Global resource (reachable from every partition), to the root (an
// ordinary reference, read through the root's get scope), and the partition edge itself. A Global resource that names a partitioned one never
// starts, and the flow tables have a stamp of their own.

// sameRowRequired says the edge f of a record of r is held to the partition of the record: r is partitioned, f is not its partition edge,
// and its target is a partitioned resource other than the root.
func sameRowRequired(r model.Resource, f model.Field) bool {
	col := r.PartitionColumn()
	if col == "" && !r.Partition.Judged { // not partitioned (the root is, by its own id)
		return false
	}
	return f.Name != col && r.Peers[f.Target].PartitionColumn() != ""
}

// samePartition says target, a record of t, is in the partition of rec, a record of r: both hold a partition (the stored column of each)
// and it is one. A record whose partition is unknown (an empty column) is in none.
func samePartition(r model.Resource, rec model.Record, t model.Resource, target model.Record) bool {
	id, known := rec["id"].(string)
	if col := r.PartitionColumn(); col != "" { // the root has no column: its partition is its own id
		id, known = rec[col].(string)
	}
	theirs, _ := target[t.PartitionColumn()].(string)
	return known && id != "" && id == theirs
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
