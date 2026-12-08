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
	// entitledInput is the input that lists the partitions the actor is entitled to: the aggregates over a partitioned resource read it.
	entitledInput = "z0_entitled"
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
	t, marked, err := a.guardAggregates(t)
	if err != nil {
		return t, err
	}
	col, root, ok, err := a.partitionOf(res)
	if err != nil || !ok && !marked {
		return t, err
	}
	var in []json.RawMessage
	if len(t.Inputs) > 0 {
		if err := json.Unmarshal(t.Inputs, &in); err != nil {
			return t, err
		}
	}
	// the generated list comes first: the author's inputs (their aggregates are guarded by it) read it
	in = append([]json.RawMessage{a.entitledList()}, in...)
	raw, err := json.Marshal(in)
	if err != nil {
		return t, err
	}
	t.Inputs = raw
	if !ok { // a table of a resource the row does not judge, that reads a partitioned one
		t.Rows = append([]Row{stopRow}, t.Rows...)
		return t, nil
	}
	// the column of the record against the one list of the request: the row is one atom and reads no input
	t.Rows = append(slices.Clone(t.Rows), Row{Key: PartitionRow, When: columnWhen(col, root), Then: Then{Effect: deny}})
	if marked {
		t.Rows = append([]Row{stopRow}, t.Rows...)
	}
	return t, nil
}

// StopRow is the key of the row a table gets first when it reads an aggregate or a list of a partitioned resource: the actor's chain is
// longer than itself (an agent acting for persons), and no aggregate answers for a chain of persons, so the request is refused on the
// request alone, before any row is read.
const StopRow = "z0-partition-aggregate"

var stopRow = Row{Key: StopRow, Then: Then{Effect: deny}, When: json.RawMessage(`{"all":[{"field":"$actor.present","eq":true},{"field":"$actor.chain_len","ne":1}]}`)}

// entitledList is the one list of the entitlement, the input z0_entitled: the partitions of the live rows of the actor; a row with no user is
// inert. Every guarded aggregate reads this list.
func (a App) entitledList() json.RawMessage {
	er := a.Resources[a.Entitlement.Resource]
	uf, _ := er.Member(a.Entitlement.User)
	rf, _ := er.Member(a.Entitlement.Root)
	return json.RawMessage(fmt.Sprintf(
		`{"name":%q,"value":{"values":{"resource":%q,"field":%q,"where":{"all":[{"field":%q,"ne":null},{"field":%q,"eq":{"ref":"$actor.id"}}]}}}}`,
		entitledInput, er.Name, rf.Name, uf.Name, uf.Name))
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

// entitledAt is the conditions that the column col of a row is a partition the request is entitled to: not NULL; in the entitled list when
// there is an actor; the bound partition when there is a bound; and not a request with neither (no entitlement). Each is an any whose
// first member is the request alone, so they fold per request and a NULL column never makes the answer of another partition undetermined.
func entitledAt(col string) []string {
	return []string{
		fmt.Sprintf(`{"field":%q,"ne":null}`, col),
		fmt.Sprintf(`{"any":[{"field":"$actor.present","eq":false},{"field":%q,"in":{"ref":"$input.%s"}}]}`, col, entitledInput),
		fmt.Sprintf(`{"any":[{"field":"$request.z0_bound_set","eq":false},{"field":%q,"eq":{"ref":"$request.z0_bound"}}]}`, col),
		`{"any":[{"field":"$actor.present","eq":true},{"field":"$request.z0_bound_set","eq":true}]}`,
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

// guardValueTable is the inputs of a value table with its aggregates guarded, as a permission table's are, and the list first; marked says
// it reads a partitioned resource. A value table has no row to add: the evaluate refuses a chain that is longer than the actor itself.
func (a App) guardValueTable(t Table) (_ Table, marked bool, err error) {
	t, marked, err = a.guardAggregates(t)
	if err != nil || !marked {
		return t, false, err
	}
	var in []json.RawMessage
	if err = json.Unmarshal(t.Inputs, &in); err != nil {
		return t, false, err
	}
	t.Inputs, err = json.Marshal(append([]json.RawMessage{a.entitledList()}, in...))
	return t, true, err
}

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
