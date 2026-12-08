// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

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
	// RootEdge is set by the assembly on the entitlement resource alone, to the field that holds its edge to the root. A reference through it
	// is checked for the existence of the root and nothing more (the engine's checkTargets), so a creator with no seat yet can write the
	// first one.
	RootEdge string
	// Judged is set by the assembly on every resource the judge adds the partition row to (a resource of a path, and the root): the engine
	// then asks the get scope of a record before it calls the app's Hook on it, so a record of another partition is not found and the Hook
	// (raw Reader and Writer) never runs on it.
	Judged bool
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
		if r.Partition.Kind == PartitionPath && root != "" {
			ps = append(ps, pathProblems(byName, r, root)...)
			ps = append(ps, uniqueProblems(byName, r)...)
		}
		if r.Partition.Kind == PartitionGlobal {
			for _, f := range r.Fields {
				if t, ok := byName[f.Target]; ok && f.Type == Ref && t.Name != root && (t.Partition.Kind == PartitionPath || t.Partition.Kind == PartitionStamp) {
					ps = append(ps, bad(r.Name, f.Name, "resource %q is Global and has the edge %q to %q, which is partitioned: a Global resource is no way round the partition (only the root may be its target)", r.Name, EdgeName(f), t.Name))
				}
			}
		}
	}
	return joinProblems(ps)
}

// MaxPartitionHops is the most hops of a path: its edges less the first, which is the record's own.
const MaxPartitionHops = 4

// pathProblems is the faults of the path of r: edges that are no edge, optional or mutable, too many hops, a return to a resource, and an
// end that is not the root.
func pathProblems(byName map[string]Resource, r Resource, root string) (ps []*Problem) {
	path := r.Partition.Path
	fault := func(format string, args ...any) []*Problem {
		return append(ps, bad(r.Name, "", "resource %q: PartitionBy(%q): "+format, append([]any{r.Name, path}, args...)...))
	}
	edges := strings.Split(path, ".")
	if slices.Contains(edges, "") {
		return fault("a path is edge names separated by dots, such as \"invoice.company\"")
	}
	if len(edges)-1 > MaxPartitionHops {
		return fault("%d edges are %d hops: at most %d hops (%d edges) are allowed", len(edges), len(edges)-1, MaxPartitionHops, MaxPartitionHops+1)
	}
	visited := map[string]bool{r.Name: true}
	cur := r
	for i, name := range edges {
		f, ok := cur.Member(name)
		if !ok || f.Type != Ref {
			return fault("%q is no edge of %q", name, cur.Name)
		}
		if f.Optional {
			ps = fault("edge %q of %q is Optional: every edge of a path must be required", name, cur.Name)
		}
		if !f.Immutable {
			ps = fault("edge %q of %q is not Immutable(): a record would change partition with it", name, cur.Name)
		}
		next, ok := byName[f.Target]
		if !ok {
			return ps // ValidateAll names a target that is no resource
		}
		switch {
		case next.Name == root && i < len(edges)-1:
			return fault("the path passes through the root %q before its end", root)
		case next.Name == root:
			return ps
		case visited[next.Name]:
			return fault("the path is a cycle: it returns to %q", next.Name)
		}
		visited[next.Name], cur = true, next
	}
	return fault("the path does not end at the root %q (it ends at %q)", root, cur.Name)
}

// uniqueProblems is the faults of the unique constraints of r, a resource partitioned by a path: each must hold the first edge of the
// path (two partitions may each have an invoice number 1), or be one edge that is one-to-one with a partitioned resource. Any other one
// would let a partition learn, by a 409, that another holds a value. Each fault names the constraint and the Unique to write.
func uniqueProblems(byName map[string]Resource, r Resource) (ps []*Problem) {
	first, ok := r.Member(strings.Split(r.Partition.Path, ".")[0])
	if !ok {
		return nil // pathProblems says the edge is none
	}
	check := func(names []string) {
		held := slices.ContainsFunc(names, func(n string) bool { f, ok := r.Member(n); return ok && f.Name == first.Name })
		if !held && len(names) == 1 {
			f, ok := r.Member(names[0])
			t := byName[f.Target]
			held = ok && f.Type == Ref && t.Partition.Kind == PartitionPath // one-to-one with a record of a partition: the same partition
		}
		if held {
			return
		}
		fix := `z0.Unique(` + strconv.Quote(EdgeName(first)) + `, "` + strings.Join(names, `", "`) + `")`
		ps = append(ps, bad(r.Name, "", "resource %q: Unique(%s) is over every partition: a record of another partition would clash with it; write %s", r.Name, strconv.Quote(strings.Join(names, ", ")), fix))
	}
	for _, f := range r.Fields {
		if f.Unique {
			check([]string{f.Name})
		}
	}
	for _, u := range r.Uniques {
		check(u.Names)
	}
	return ps
}

// checkEntitlement is the faults of the entitlement resource of the app and the name of the root, "" when it cannot be told.
func checkEntitlement(byName map[string]Resource, ent Entitlement) (root string, ps []*Problem) {
	e, ok := byName[ent.Resource]
	if !ok {
		return "", []*Problem{bad(ent.Resource, "", "Entitled names the resource %q, which is no resource of the app", ent.Resource)}
	}
	fault := func(format string, args ...any) {
		ps = append(ps, bad(e.Name, "", "resource %q: Entitled: "+format, append([]any{e.Name}, args...)...))
	}
	edge := func(name, what string) (Field, bool) {
		f, ok := e.Member(name)
		if !ok || f.Type != Ref {
			fault("%q, the edge to the %s, is no edge of the resource", name, what)
			return Field{}, false
		}
		if f.Optional {
			fault("edge %q (to the %s) is Optional: it must be required, or a record of it admits nobody and blocks nobody", name, what)
		}
		return f, true
	}
	if e.Partition.Kind != PartitionGlobal {
		fault("the resource must be Global(): isolated, it would hide every membership from the person it admits")
	}
	if uf, ok := edge(ent.User, "user"); ok {
		if u, ok := byName[uf.Target]; ok && u.Partition.Kind != PartitionGlobal {
			ps = append(ps, bad(u.Name, "", "resource %q is the user of Entitled and must be Global()", u.Name))
		}
	}
	rf, ok := edge(ent.Root, "root")
	if !ok {
		return "", ps
	}
	if r, ok := byName[rf.Target]; ok && r.Partition.Kind != PartitionUndeclared {
		ps = append(ps, bad(r.Name, "", "resource %q is the root of the partitioning and declares nothing (its records are partitioned by their own id): drop its Partition()", r.Name))
	}
	if !e.hasUniquePair(ent.User, ent.Root) {
		fault("a record for a user and a root is unique: declare Unique(%s, %s) with no WhereNull, WhereIn or Deferred", ent.User, ent.Root)
	}
	return rf.Target, ps
}

// hasUniquePair says r holds a plain unique tuple of exactly the members a and b, in either order.
func (r Resource) hasUniquePair(a, b string) bool {
	same := func(x, y string) bool {
		f, ok := r.Member(x)
		g, ok2 := r.Member(y)
		return ok && ok2 && f.Name == g.Name
	}
	return slices.ContainsFunc(r.Uniques, func(u Unique) bool {
		return u.Field == "" && len(u.In) == 0 && !u.Deferred && len(u.Names) == 2 &&
			(same(u.Names[0], a) && same(u.Names[1], b) || same(u.Names[0], b) && same(u.Names[1], a))
	})
}

func joinProblems(ps []*Problem) error {
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}
