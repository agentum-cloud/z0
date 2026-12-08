// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The generated partition row: for a resource of an app that partitions its data, the compiler adds to the plan of every table one deny
// row, "the record's partition is not one the asker is entitled to". The row is a function of the declaration of the app and of nothing a
// table says, so no edit or version of a table lists it, changes it or drops it; it is judged by the one judge (three-valued: a NULL
// partition denies, as every deny row does), so the answer of a get, a list, a count and a write agree.
const (
	// PartitionRow is the key of the generated row.
	PartitionRow = "z0-partition"
)

// partitionOf says how res is partitioned in the app: ok is false for a resource the row does not judge (no partitioning, Global, a
// resource partitioned by a stamp). col is the field of the record that holds its partition (its edge to the root), the id for the root of
// the partitioning. An edge that is no member, or does not lead to the root, is an error: the plan is closed (the start refuses it first).
func (a App) partitionOf(res model.Resource) (col string, root, ok bool, err error) {
	ent := a.Entitlement
	if ent == nil {
		return "", false, false, nil
	}
	er, found := a.Resources[ent.Resource]
	rf, rooted := er.Member(ent.Root)
	if !found || !rooted {
		return "", false, false, fmt.Errorf("the entitlement %q has no edge %q to the root", ent.Resource, ent.Root)
	}
	switch {
	case res.Name == rf.Target && res.Partition.Kind == model.PartitionUndeclared:
		return "id", true, true, nil
	case res.Partition.Kind != model.PartitionPath:
		return "", false, false, nil
	}
	f, found := res.Member(res.Partition.Path)
	switch {
	case !found:
		return "", false, false, fmt.Errorf("%s: the partition edge %q is no member", res.Name, res.Partition.Path)
	case f.Target != rf.Target:
		return "", false, false, fmt.Errorf("%s: the partition edge %q ends at %q, not at the root %q", res.Name, res.Partition.Path, f.Target, rf.Target)
	}
	return f.Name, false, true, nil
}

// withPartition is t with the generated row and the inputs of the row after the author's own: t itself for a resource the row does not
// judge. A resource whose partition the judge cannot read is an error, which closes the plan (fail closed).
func (a App) withPartition(res model.Resource, t Table) (Table, error) {
	t, _, err := a.guardAggregates(t) // every aggregate and list over a partitioned resource reads the list of the request itself
	if err != nil {
		return t, err
	}
	col, root, ok, err := a.partitionOf(res)
	if err != nil || !ok {
		return t, err
	}
	// the column of the record against the one list of the request: the row is one atom and reads no input
	t.Rows = append(slices.Clone(t.Rows), Row{Key: PartitionRow, When: columnWhen(col, root), Then: Then{Effect: deny}})
	return t, nil
}

// guardAggregates is t with every aggregate and every list over a partitioned resource kept to the entitled view: its where becomes
// all[the partition of the row is one the asker is entitled to, the author's where], the partition first, so a row of another partition
// whose where is NULL is FALSE and not a NULL that makes the answer undetermined. It reads every shape an aggregate can have in an
// input: at the top, as an operand of an arithmetic, in the where of another. marked says the table reads a partitioned resource. A path
// input over a partitioned resource is an error (it is no aggregate and reads raw), so the plan is closed. A table that reads none is
// returned as it is.
func (a App) guardAggregates(t Table) (_ Table, marked bool, err error) {
	if a.Entitlement == nil || len(t.Inputs) == 0 {
		return t, false, nil
	}
	in, err := condition.ParseInputs(t.Inputs)
	if err != nil {
		return t, false, err
	}
	g := &guarder{a: a, guards: map[string][]condition.Node{}}
	for i := range in {
		g.value(&in[i].Value)
	}
	if g.err != nil || !g.found {
		return t, false, g.err
	}
	if t.Inputs, err = json.Marshal(in); err != nil {
		return t, false, err
	}
	return t, true, nil
}

// A guarder rewrites the aggregates of the inputs of one table: found says one read a partitioned resource.
type guarder struct {
	a      App
	guards map[string][]condition.Node // by resource: the conditions that keep its rows to the entitled view, none for an unpartitioned one
	found  bool
	err    error
}

// value walks v and guards the aggregates inside it.
func (g *guarder) value(v *condition.Value) {
	switch v.Kind {
	case condition.Arith:
		for i := range v.Args {
			g.value(&v.Args[i])
		}
	case condition.Aggregate, condition.Values:
		if v.Where != nil {
			g.node(v.Where)
		}
		g.guard(v)
	case condition.Path:
		if res, found := g.a.Resources[v.Resource]; found && g.err == nil {
			if _, _, partitioned, err := g.a.partitionOf(res); err != nil || partitioned {
				g.err = cmp.Or(err, fmt.Errorf("a path over %q, a partitioned resource, is not read: a path reads rows raw", v.Resource))
			}
		}
		for i := range v.Args {
			g.value(&v.Args[i])
		}
	}
}

// node walks a condition for the aggregates in the values of its atoms.
func (g *guarder) node(n *condition.Node) {
	for i := range n.Subs {
		g.node(&n.Subs[i])
	}
	for i := range n.Vals {
		g.value(&n.Vals[i])
	}
}

// guard puts the conditions of the resource of the aggregate v before its where.
func (g *guarder) guard(v *condition.Value) {
	conds, ok := g.guardOf(v.Resource)
	if !ok {
		return
	}
	g.found = true
	subs := slices.Clone(conds)
	switch w := v.Where; {
	case w == nil:
	case w.Op == model.All: // spliced, so the guard costs no level of nesting
		subs = append(subs, w.Subs...)
	default:
		subs = append(subs, *w)
	}
	v.Where = &condition.Node{Atom: condition.Atom{Op: model.All}, Subs: subs}
}

// entitledAt is the conditions that the column col of a row is a partition the request may enter: not NULL, and in the list of the request
// (the meet of the chain with the bound). The NOT NULL comes first, so a NULL column of another partition is FALSE and never makes the
// answer undetermined. A request with no list makes the second NULL: the aggregate counts nothing it can answer for.
func entitledAt(col string) []string {
	return []string{
		fmt.Sprintf(`{"field":%q,"ne":null}`, col),
		fmt.Sprintf(`{"field":%q,"in":{"ref":%q}}`, col, listRef),
	}
}

// guardOf is the conditions that keep the rows of resource name to the entitled view, and false for a resource that is not partitioned.
func (g *guarder) guardOf(name string) ([]condition.Node, bool) {
	if c, done := g.guards[name]; done {
		return c, c != nil
	}
	res, found := g.a.Resources[name]
	if !found {
		return nil, false
	}
	col, _, ok, err := g.a.partitionOf(res)
	if err != nil {
		g.err = cmp.Or(g.err, err)
		return nil, false
	}
	if !ok {
		g.guards[name] = nil
		return nil, false
	}
	texts := entitledAt(col)
	conds := make([]condition.Node, len(texts))
	for i, s := range texts {
		n, err := condition.ParseNode([]byte(s))
		if err != nil {
			g.err = cmp.Or(g.err, err)
			return nil, false
		}
		conds[i] = n
	}
	g.guards[name] = conds
	return conds, true
}

// guardValueTable is the inputs of a value table with its aggregates guarded, as a permission table's are; marked says it reads a
// partitioned resource, so it needs the list of the request.
func (a App) guardValueTable(t Table) (_ Table, marked bool, err error) { return a.guardAggregates(t) }

// listRef is the list of the partitions the request may enter, which core binds for every request (the meet of the chain, with the bound).
const listRef = "$request.z0_partitions"

// columnWhen is the condition of the generated row of a resource partitioned by its own column: it fires (a deny) unless the column is in the
// list of the request, so a NULL column, a NULL list (a caller that gave none) and a column outside the list all deny. The root of the
// partitioning is judged on its own id and the row leaves its create alone: who may create one is the root's table.
func columnWhen(col string, root bool) json.RawMessage {
	atom := fmt.Sprintf(`{"field":%q,"not_in":{"ref":%q}}`, col, listRef)
	if root {
		return json.RawMessage(`{"all":[{"field":"$request.action","ne":"create"},` + atom + `]}`)
	}
	return json.RawMessage(atom)
}
