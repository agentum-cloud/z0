// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// The generated partition row: for a resource of an app that partitions its data, the compiler adds to the plan of every table one deny
// row, "the record's partition is not one the asker is entitled to", and the inputs it reads. The row is a function of the declaration of
// the app and of nothing a table says, so no edit or version of a table lists it, changes it or drops it; it is judged by the one judge
// (three-valued: a NULL partition denies, as every deny row does), so the answer of a get, a list, a count and a write agree.
const (
	// PartitionRow is the key of the generated row.
	PartitionRow = "z0-partition"
	// entitledInput is the input that lists the partitions the actor is entitled to.
	entitledInput = "z0_entitled"
	// meetInput counts the members of the actor's chain that hold the partition of the record.
	meetInput = "z0_meet"
	// hopInput is the prefix of the lists of the hops of a path (z0_hop1, z0_hop2, ...): the parents of the hop below.
	hopInput = "z0_hop"
	// partInput lists the partitions a record's path reaches that the actor is entitled to; heldInput counts the rows of the last hop in
	// one of them, and boundHeldInput those in the partition of the request's bound.
	partInput      = "z0_part"
	heldInput      = "z0_held"
	boundHeldInput = "z0_bound_held"
)

// A hop is a step of a path above its first edge: the resource the edge before it leads to, and the field of that resource that holds its
// own edge, one step nearer the root.
type hop struct{ res, edge string }

// partitionOf says how res is partitioned in the app: ok is false for a resource the row does not judge (no partitioning, Global, a
// resource partitioned by a stamp). col is the field of the record that holds its partition (the first edge of its path), the id for the
// root of the partitioning; hops are the steps above it, the nearest the record first, none for a direct path and for the root. A path
// that does not end at the root, or has more hops than a path may have, is an error: the plan is closed (the start refuses it first).
func (a App) partitionOf(res model.Resource) (col string, hops []hop, root, ok bool, err error) {
	ent := a.Entitlement
	if ent == nil {
		return "", nil, false, false, nil
	}
	er, found := a.Resources[ent.Resource]
	rf, rooted := er.Member(ent.Root)
	if !found || !rooted {
		return "", nil, false, false, fmt.Errorf("the entitlement %q has no edge %q to the root", ent.Resource, ent.Root)
	}
	switch {
	case res.Name == rf.Target && res.Partition.Kind == model.PartitionUndeclared:
		return "id", nil, true, true, nil
	case res.Partition.Kind != model.PartitionPath:
		return "", nil, false, false, nil
	}
	edges := strings.Split(res.Partition.Path, ".")
	if len(edges)-1 > model.MaxPartitionHops {
		return "", nil, false, false, fmt.Errorf("%s: the path %q has %d hops, at most %d are read", res.Name, res.Partition.Path, len(edges)-1, model.MaxPartitionHops)
	}
	f, found := res.Member(edges[0])
	if !found {
		return "", nil, false, false, fmt.Errorf("%s: the path %q names no edge", res.Name, res.Partition.Path)
	}
	col = f.Name
	for _, name := range edges[1:] {
		next, found := a.Resources[f.Target]
		if !found {
			return "", nil, false, false, fmt.Errorf("%s: the path %q leads to %q, which is no resource", res.Name, res.Partition.Path, f.Target)
		}
		if f, found = next.Member(name); !found {
			return "", nil, false, false, fmt.Errorf("%s: the path %q names no edge %q of %s", res.Name, res.Partition.Path, name, next.Name)
		}
		hops = append(hops, hop{next.Name, f.Name})
	}
	if f.Target != rf.Target {
		return "", nil, false, false, fmt.Errorf("%s: the path %q ends at %q, not at the root %q", res.Name, res.Partition.Path, f.Target, rf.Target)
	}
	return col, hops, false, true, nil
}

// pathInputs are the inputs that read the partition of a record along hops (after the list of the entitlement). Each hop but the last is a
// list of the parents of the hop below it: the first is keyed by the edge of the record, each next by the list before it (core inlines an
// input where a row reads it). Every read is by primary key, which a path's edges being required and Immutable keeps one row each. The
// last hop is read three ways, each over the rows of its resource that the path reaches:
//   - z0_part: the partitions they hold that the actor is entitled to (the list the meet counts the seats of)
//   - z0_held: how many are in a partition the actor is entitled to
//   - z0_bound_held: how many are in the partition the request is bound to
//
// A record whose parent is gone, deleted or unreadable reaches no row: the count is 0 and the row denies.
func pathInputs(col string, hops []hop) (inputs []string) {
	key := func(i int) string { // the key of hop i (from 1): the record's own edge, or the list of the hop before it
		if i == 1 {
			return fmt.Sprintf(`{"field":"id","eq":{"ref":"$record.%s"}}`, col)
		}
		return fmt.Sprintf(`{"field":"id","in":{"ref":"$input.%s%d"}}`, hopInput, i-1)
	}
	for i, h := range hops[:len(hops)-1] {
		inputs = append(inputs, fmt.Sprintf(`{"name":"%s%d","value":{"values":{"resource":%q,"field":%q,"where":%s}}}`, hopInput, i+1, h.res, h.edge, key(i+1)))
	}
	last := hops[len(hops)-1]
	where := func(test string) string {
		return fmt.Sprintf(`{"all":[%s,{"field":%q,%s}]}`, key(len(hops)), last.edge, test)
	}
	entitled := fmt.Sprintf(`"in":{"ref":"$input.%s"}`, entitledInput)
	bound := `"eq":{"ref":"$request.z0_bound"}`
	inputs = append(inputs,
		fmt.Sprintf(`{"name":%q,"value":{"values":{"resource":%q,"field":%q,"where":%s}}}`, partInput, last.res, last.edge, where(entitled)),
		fmt.Sprintf(`{"name":%q,"value":{"count":{"resource":%q,"where":%s}}}`, heldInput, last.res, where(entitled)),
		fmt.Sprintf(`{"name":%q,"value":{"count":{"resource":%q,"where":%s}}}`, boundHeldInput, last.res, where(bound)))
	return inputs
}

// withPartition is t with the generated row and the inputs of the row after the author's own: t itself for a resource the row does not
// judge. A resource whose partition the judge cannot read is an error, which closes the plan (fail closed).
func (a App) withPartition(res model.Resource, t Table) (Table, error) {
	col, hops, root, ok, err := a.partitionOf(res)
	if err != nil || !ok {
		return t, err
	}
	er := a.Resources[a.Entitlement.Resource]
	uf, _ := er.Member(a.Entitlement.User)
	rf, _ := er.Member(a.Entitlement.Root)
	var in []json.RawMessage
	if len(t.Inputs) > 0 {
		if err := json.Unmarshal(t.Inputs, &in); err != nil {
			return t, err
		}
	}
	// the one list of the entitlement: the partitions of the live rows of the actor; a row with no user is inert
	in = append(in, json.RawMessage(fmt.Sprintf(
		`{"name":%q,"value":{"values":{"resource":%q,"field":%q,"where":{"all":[{"field":%q,"ne":null},{"field":%q,"eq":{"ref":"$actor.id"}}]}}}}`,
		entitledInput, er.Name, rf.Name, uf.Name, uf.Name)))
	// the partition of the record, for the meet: its own edge, or what the last hop reaches (the lists of the hops come first)
	holds := fmt.Sprintf(`{"field":%q,"eq":{"ref":"$record.%s"}}`, rf.Name, col)
	if len(hops) > 0 {
		for _, h := range pathInputs(col, hops) {
			in = append(in, json.RawMessage(h))
		}
		holds = fmt.Sprintf(`{"field":%q,"in":{"ref":"$input.%s"}}`, rf.Name, partInput)
	}
	// the meet: how many members of the chain hold the partition of the record, which must be every one
	in = append(in, json.RawMessage(fmt.Sprintf(
		`{"name":%q,"value":{"count":{"resource":%q,"where":{"all":[{"field":%q,"ne":null},{"field":%q,"ne":null},{"field":%q,"in":{"ref":"$actor.chain"}},%s]}}}}`,
		meetInput, er.Name, uf.Name, rf.Name, uf.Name, holds)))
	raw, err := json.Marshal(in)
	if err != nil {
		return t, err
	}
	t.Inputs = raw
	t.Rows = append(slices.Clone(t.Rows), Row{Key: PartitionRow, When: partitionWhen(col, len(hops) > 0, root), Then: Then{Effect: deny}})
	return t, nil
}

// partitionWhen is the condition of the generated row: it fires (a deny) when the request has an actor and the partition of the record is
// none the actor is entitled to, or the actor's chain is longer than one and some member of it is entitled to none (the meet of the
// chain); or the request has a bound and the record is not in it; or the request has neither (no entitlement: closed). The root of the partitioning is judged on its
// own id and the row leaves its create alone: who may create one is the root's table. The atoms that read the request alone fold when
// the request is bound, as the plan does for every row. A direct path tests the field col of the record; a path with hops tests the counts
// of [pathInputs]: none of the rows its last hop reaches is in a partition the actor is entitled to (or the request is bound to).
func partitionWhen(col string, hops, root bool) json.RawMessage {
	actorHolds := fmt.Sprintf(`{"field":%q,"not_in":{"ref":"$input.%s"}}`, col, entitledInput)
	boundHolds := fmt.Sprintf(`{"field":%q,"ne":{"ref":"$request.z0_bound"}}`, col)
	if hops {
		actorHolds, boundHolds = fmt.Sprintf(`{"field":"$input.%s","lt":1}`, heldInput), fmt.Sprintf(`{"field":"$input.%s","lt":1}`, boundHeldInput)
	}
	// the row is any of five cases, each an all (two levels: the groups of a condition nest at most four deep, and the root's guard
	// is a conjunct of each case, not a level above them)
	guard := ""
	if root {
		guard = `{"field":"$request.action","ne":"create"},`
	}
	cases := []string{
		`{"field":"$actor.present","eq":true},` + actorHolds,
		// an actor whose chain is longer than itself (an agent acting for persons) is entitled to what the meet of the chain holds: some
		// member of the chain that holds none of the record's partition denies (a member that is no id is counted and holds nothing). A
		// chain of one is the first case alone, so the count is read only for a longer one.
		fmt.Sprintf(`{"field":"$actor.present","eq":true},{"field":"$actor.chain_len","gt":1},{"field":"$input.%s","lt":{"ref":"$actor.chain_len"}}`, meetInput),
		`{"field":"$request.z0_bound_set","eq":true},` + boundHolds,
		`{"field":"$actor.present","eq":false},{"field":"$request.z0_bound_set","eq":false}`,
		// the same request again, by another fact: an unbound request whose chain has no length (NULL: nobody asks) is unknown here, and a
		// deny row that cannot be judged denies, so the case above is not the only thing between nobody and a record. Every actor's chain
		// holds itself (a length of at least one), so this never fires for a person, an agent or a service
		`{"field":"$request.z0_bound_set","eq":false},{"field":"$actor.chain_len","lt":1}`,
	}
	for i, c := range cases {
		cases[i] = `{"all":[` + guard + c + `]}`
	}
	return json.RawMessage(`{"any":[` + strings.Join(cases, ",") + `]}`)
}

// chainOf is the chain of the actor of req ($actor.chain): the actor, and for an agent the ids of its Via, which are the accounts it acts
// for (a Via holds no kinds, so every one of them counts as a person: the meet only narrows); the actor alone for a person and for a
// service, whose Via is provenance and never a delegation. n is the number of distinct members (the actor alone is one); ids are the
// members that are ids, in the form a reference is written, which the entitlement rows can hold: a member that is none (an actor named
// cli, a subject of an outside issuer) is counted in n and left out of ids, so the count of members that hold a partition falls short of
// n and the actor is entitled to nothing. A request with no actor has the empty chain ([] and 0, never an absent one). This is the one
// place the chain is made: Facts.env reads it for the reference and the plan binds it from the same facts.
func chainOf(req model.Request) (ids []string, n int) {
	if req.Actor == "" {
		return []string{}, 0
	}
	members := []string{req.Actor}
	if req.Kind == model.KindAgent {
		members = append(members, model.ViaIDs(req.Via)...)
	}
	ids, seen := []string{}, map[string]bool{}
	for _, m := range members {
		id := model.CanonicalID(m)
		key := cmp.Or(id, m)
		if m == "" || seen[key] {
			continue
		}
		seen[key] = true
		n++
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids, n
}
