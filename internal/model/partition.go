// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"slices"
)

// PartitionKind says how a resource is declared in the partitioning of an app.
type PartitionKind uint8

const (
	// PartitionUndeclared is a resource that declares nothing: in an app that partitions, [AddPartitionEdges] makes it PartitionPath
	// (the root, the entitlement and its user stay as they are).
	PartitionUndeclared PartitionKind = iota
	// PartitionPath is a resource partitioned by its one edge to the root, its own column (Partition.Path names the edge).
	PartitionPath
	// PartitionGlobal is a resource that belongs to no partition.
	PartitionGlobal
	// PartitionStamp is a core resource partitioned by a column the engine writes once (the field in Partition.Field).
	PartitionStamp
)

// Partition is what a resource says of its partition: Global, or the name of its one edge to the root (the column), or (core's flow
// tables only) a stamp column. The assembly sets it; a schema says only Global.
type Partition struct {
	Kind  PartitionKind
	Path  string // PartitionPath: the edge to the root, "company"
	Field string // PartitionStamp: "partition_id"
	// RootEdge is set by the assembly on the entitlement resource alone, to the field that holds its edge to the root. A reference through it
	// is checked for the existence of the root and nothing more (the engine's checkTargets), so a creator with no seat yet can write the
	// first one.
	RootEdge string
	// UserEdge is set by the assembly on the entitlement resource alone, to the field that holds its edge to the user, the one Entitled
	// names: the list of the partitions of a user reads the seats whose UserEdge is the user, never another reference to a person.
	UserEdge string
	// Judged is set by the assembly on every resource the judge adds the partition row to (a resource of a path, and the root): the engine
	// then asks the get scope of a record before it calls the app's Hook on it, so a record of another partition is not found and the Hook
	// (raw Reader and Writer) never runs on it.
	Judged bool
}

// Entitlement names the resource that says which partitions a user may enter: its edge to the user (a Global resource) and its edge
// to the root, as edge names.
type Entitlement struct{ Resource, User, Root string }

// PartitionColumn is the column that holds the partition of a record of r, "" for a resource that is not partitioned by an edge: every
// unique constraint of r starts with it.
func (r Resource) PartitionColumn() string {
	if r.Partition.Kind != PartitionPath {
		return ""
	}
	f, _ := r.Member(r.Partition.Path)
	return f.Name
}

// rootOf is the name of the root of the partitioning: the target of the root edge of the entitlement resource, "" when it cannot be told
// (CheckPartition names the fault).
func rootOf(byName map[string]Resource, ent Entitlement) string {
	if f, ok := byName[ent.Resource].Member(ent.Root); ok && f.Type == Ref {
		return f.Target
	}
	return ""
}

// AddPartitionEdges returns rs, linked, with the partition column of an app that partitions: every resource that says nothing and is
// neither the root, the entitlement nor its user is partitioned, and gets one required Immutable edge to the root, named like the root
// edge of the entitlement (the column company_id for the edge company), unless it declares an edge of that name already (that one is
// the column; CheckPartition says what it must be). A partitioned Unstored resource has no table, so it gets the column as a field of
// the kind of a reference to the root with no edge behind it (Link leaves it out of the inbound links of the root, and no key is
// made): the judge compares it with the seats of the asker like a stored column, and nothing else reads it; this is accepted. A field
// of the column's name that is no edge is left alone, and CheckPartition refuses it. It leaves rs alone, and returns it as it is for an
// app with no entitlement or whose entitlement names no root.
func AddPartitionEdges(rs []Resource, ent *Entitlement) []Resource {
	if ent == nil {
		return rs
	}
	byName := make(map[string]Resource, len(rs))
	for _, r := range rs {
		byName[r.Name] = r
	}
	root := rootOf(byName, *ent)
	if root == "" {
		return rs
	}
	rf, _ := byName[ent.Resource].Member(ent.Root)
	uf, _ := byName[ent.Resource].Member(ent.User)
	edge := EdgeName(rf)
	out := slices.Clone(rs)
	for i, r := range out {
		if r.Partition.Kind != PartitionUndeclared || r.Name == root || r.Name == ent.Resource || r.Name == uf.Target {
			continue
		}
		out[i].Partition = Partition{Kind: PartitionPath, Path: edge}
		column := Field{Name: edge + "_id", Type: Ref, Target: root, Filter: true, Immutable: true}
		if r.Unstored {
			// the kind of an id, so the judge compares it with the seats of the actor as it does a stored column; no edge: Link leaves an
			// Unstored resource out of the inbound links of the root, and unstoredProblems lets this field be
			column = Field{Name: edge + "_id", Type: Ref, Target: root, Immutable: true, Comment: "The partition of the record: the id of its root."}
			out[i].Partition.Path = column.Name
		}
		if _, taken := r.Member(edge); !taken && !slices.ContainsFunc(r.Fields, func(f Field) bool { return f.Name == column.Name }) {
			out[i].Fields = append(slices.Clone(r.Fields), column)
		}
	}
	return Link(out)
}

// PartitionWarnings are what the start says of the partitioned resources that are not wrong: a required edge to the root under another name
// than the partition edge (it is an ordinary reference, beside a second column the app did not mean).
func PartitionWarnings(rs []Resource, ent *Entitlement) (ws []string) {
	if ent == nil {
		return nil
	}
	byName := make(map[string]Resource, len(rs))
	for _, r := range rs {
		byName[r.Name] = r
	}
	root := rootOf(byName, *ent)
	for _, r := range rs {
		if r.Partition.Kind != PartitionPath || r.Unstored {
			continue
		}
		for _, f := range r.Fields {
			if f.Type == Ref && f.Target == root && !f.Optional && EdgeName(f) != r.Partition.Path {
				ws = append(ws, bad(r.Name, f.Name, "resource %q: the required edge %q goes to the root %q, and the partition edge is %q: rename it to %q, or it is an ordinary reference", r.Name, EdgeName(f), root, r.Partition.Path, r.Partition.Path).Msg)
			}
		}
	}
	return ws
}

// CheckPartition returns every fault of the partition declarations of rs (after [AddPartitionEdges]) as an errors.Join of *Problem, or
// nil. ent is the app's entitlement: nil when the app has no partitioning.
func CheckPartition(rs []Resource, ent *Entitlement) error {
	if ent == nil {
		return nil
	}
	byName := make(map[string]Resource, len(rs))
	for _, r := range rs {
		byName[r.Name] = r
	}
	root, ps := checkEntitlement(byName, *ent)
	for _, r := range rs {
		if r.Name == root {
			continue
		}
		if r.Partition.Kind == PartitionPath && root != "" {
			ps = append(ps, columnProblems(r, root)...)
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

// columnProblems is the faults of the partition column of r, a partitioned resource: a field of its name that is no edge, an edge of
// that name that does not go to the root, is optional or is not Immutable. An Unstored resource has the plain field and no more to say.
func columnProblems(r Resource, root string) (ps []*Problem) {
	edge, column := r.Partition.Path, r.Partition.Path+"_id"
	if r.Unstored {
		return nil
	}
	f, ok := r.Member(edge)
	switch {
	case !ok:
		return append(ps, bad(r.Name, column, "resource %q: the field %q is the partition column, which z0 adds: rename the field, or declare the edge %q to %q (required, Immutable) in its place", r.Name, column, edge, root))
	case f.Type != Ref || f.Target != root:
		return append(ps, bad(r.Name, f.Name, "resource %q: %q is the name of the partition edge, and it is not an edge to the root %q: rename it", r.Name, edge, root))
	}
	if f.Optional {
		ps = append(ps, bad(r.Name, f.Name, "resource %q: the partition edge %q is Optional: a record would have no partition; it must be required", r.Name, edge))
	}
	if !f.Immutable {
		ps = append(ps, bad(r.Name, f.Name, "resource %q: the partition edge %q is not Immutable(): a record would change partition with it", r.Name, edge))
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
		u, found := byName[uf.Target]
		switch {
		case !found:
			fault("the edge %q to the user goes to %q, which is no resource of the app", ent.User, uf.Target)
		case u.Partition.Kind != PartitionGlobal:
			ps = append(ps, bad(u.Name, "", "resource %q is the user of Entitled and must be Global()", u.Name))
		}
	}
	rf, ok := edge(ent.Root, "root")
	if !ok {
		return "", ps
	}
	if r, ok := byName[rf.Target]; ok && r.Partition.Kind != PartitionUndeclared {
		ps = append(ps, bad(r.Name, "", "resource %q is the root of the partitioning and declares nothing (its records are partitioned by their own id): drop its Global()", r.Name))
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
