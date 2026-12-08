// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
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
)

// partitionOf says how res is partitioned in the app: ok is false for a resource the row does not judge (no partitioning, Global, a
// resource partitioned by a stamp). col is the field of the record that holds its partition, the id for the root of the partitioning.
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
	edges := strings.Split(res.Partition.Path, ".")
	if len(edges) != 1 {
		return "", false, false, fmt.Errorf("the path %q of %s has hops, which the judge does not read yet", res.Partition.Path, res.Name)
	}
	f, found := res.Member(edges[0])
	if !found {
		return "", false, false, fmt.Errorf("%s: the path %q names no edge", res.Name, res.Partition.Path)
	}
	return f.Name, false, true, nil
}

// withPartition is t with the generated row and the inputs of the row after the author's own: t itself for a resource the row does not
// judge. A resource whose partition the judge cannot read is an error, which closes the plan (fail closed).
func (a App) withPartition(res model.Resource, t Table) (Table, error) {
	col, root, ok, err := a.partitionOf(res)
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
	raw, err := json.Marshal(in)
	if err != nil {
		return t, err
	}
	t.Inputs = raw
	t.Rows = append(slices.Clone(t.Rows), Row{Key: PartitionRow, When: partitionWhen(col, root), Then: Then{Effect: deny}})
	return t, nil
}

// partitionWhen is the condition of the generated row: it fires (a deny) when the request has an actor and the partition of the record is
// none the actor is entitled to, or the actor's chain is longer than one and some member of it is not entitled; or the request has a
// bound and the record is not in it; or the request has neither (no entitlement: closed). The root of the partitioning is judged on its
// own id and the row leaves its create alone: who may create one is the root's table. The atoms that read the request alone fold when
// the request is bound, as the plan does for every row.
func partitionWhen(col string, root bool) json.RawMessage {
	// the row is any of four cases, each an all (two levels: the groups of a condition nest at most four deep, and the root's guard
	// is a conjunct of each case, not a level above them)
	guard := ""
	if root {
		guard = `{"field":"$request.action","ne":"create"},`
	}
	cases := []string{
		fmt.Sprintf(`{"field":"$actor.present","eq":true},{"field":%q,"not_in":{"ref":"$input.%s"}}`, col, entitledInput),
		// an actor whose chain is longer than itself (an agent acting for persons) is entitled to what the meet of the chain holds; the
		// meet is not read yet, so such an actor is entitled to nothing here: closed, never wider
		`{"field":"$actor.present","eq":true},{"field":"$actor.chain_len","ne":1}`,
		fmt.Sprintf(`{"field":"$request.z0_bound_set","eq":true},{"field":%q,"ne":{"ref":"$request.z0_bound"}}`, col),
		`{"field":"$actor.present","eq":false},{"field":"$request.z0_bound_set","eq":false}`,
	}
	for i, c := range cases {
		cases[i] = `{"all":[` + guard + c + `]}`
	}
	return json.RawMessage(`{"any":[` + strings.Join(cases, ",") + `]}`)
}

// chainLen is the number of distinct ids in the chain of the actor of req: the actor, and for an agent the ids of its Via; one for a person
// and for a service, whose Via is provenance and never a delegation. Zero for a request with no actor.
func chainLen(req model.Request) int {
	switch {
	case req.Actor == "":
		return 0
	case req.Kind != model.KindAgent:
		return 1
	}
	ids := []string{req.Actor}
	for _, id := range model.ViaIDs(req.Via) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return len(ids)
}
