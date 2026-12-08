// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "errors"

// PartitionKind says how a resource is declared in the partitioning of an app.
type PartitionKind uint8

const (
	// PartitionUndeclared is a resource that declares nothing.
	PartitionUndeclared PartitionKind = iota
	// PartitionPath is a resource partitioned by the root its path of edges leads to.
	PartitionPath
	// PartitionGlobal is a resource that belongs to no partition.
	PartitionGlobal
	// PartitionStamp is a core resource partitioned by a column the engine writes once (the field in Partition.Field).
	PartitionStamp
)

// Partition is what a resource declares of its partition: a path of edge names from the resource to the root, separated by dots,
// or Global, or (core's flow tables only) a stamp column.
type Partition struct {
	Kind  PartitionKind
	Path  string // PartitionPath: "invoice.company"
	Field string // PartitionStamp: "partition_id"
}

// Entitlement names the resource that says which partitions a user may enter: its edge to the user (a Global resource) and its edge
// to the root, as edge names.
type Entitlement struct{ Resource, User, Root string }

// CheckPartition returns every fault of the partition declarations of rs as an errors.Join of *Problem, or nil. ent is the app's
// entitlement: nil when the app has no partitioning, in which case a path is refused (Global alone is allowed).
func CheckPartition(rs []Resource, ent *Entitlement) error {
	var ps []*Problem
	if ent == nil {
		for _, r := range rs {
			if r.Partition.Kind == PartitionPath {
				ps = append(ps, bad(r.Name, "", "resource %q declares PartitionBy(%q) but the app has no WithPartitioning: give the option, or drop the declaration", r.Name, r.Partition.Path))
			}
		}
		return joinProblems(ps)
	}
	byName := make(map[string]Resource, len(rs))
	for _, r := range rs {
		byName[r.Name] = r
	}
	root, eps := checkEntitlement(byName, *ent)
	ps = append(ps, eps...)
	for _, r := range rs {
		if r.Name == root {
			continue
		}
		if r.Partition.Kind == PartitionUndeclared {
			ps = append(ps, bad(r.Name, "", "resource %q declares no partition, and the app is Strict: write Partition() returning z0.PartitionBy(path to the root) or z0.Global()", r.Name))
		}
	}
	return joinProblems(ps)
}

// checkEntitlement is the faults of the entitlement resource of the app and the name of the root, "" when it cannot be told.
func checkEntitlement(byName map[string]Resource, ent Entitlement) (root string, ps []*Problem) {
	e, ok := byName[ent.Resource]
	if !ok {
		return "", []*Problem{bad(ent.Resource, "", "Entitled names the resource %q, which is no resource of the app", ent.Resource)}
	}
	f, ok := e.Member(ent.Root)
	if !ok || f.Type != Ref {
		return "", []*Problem{bad(e.Name, "", "resource %q: Entitled names %q as the edge to the root, which is no edge of the resource", e.Name, ent.Root)}
	}
	return f.Target, nil
}

func joinProblems(ps []*Problem) error {
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}
