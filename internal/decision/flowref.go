// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// resFlow is the resource of the flows. A table may name one by its name, as a flow names a table; decision imports no flow package.
const resFlow = "flow"

// flowRefOps are the places a table may write {"flow": name}: the value of these operators on these fields. The list operators take it as
// a member of the list. Anywhere else it is [FaultFlowRefMisplaced]. The stamps hold the actor of a write, which for a run is its flow's id,
// so "a run of flow F wrote it" is created_by eq {"flow": "F"} (S3), on the record, the stored one ($old.) and the one a write leaves ($new.).
var flowRefOps = map[string][]string{
	"$actor.id":       {"eq", "ne", "in", "not_in"},
	"$actor.via":      {"has", "lacks"},
	"created_by":      {"eq", "ne", "in", "not_in"},
	"updated_by":      {"eq", "ne", "in", "not_in"},
	"$old.created_by": {"eq", "ne", "in", "not_in"},
	"$old.updated_by": {"eq", "ne", "in", "not_in"},
	"$new.created_by": {"eq", "ne", "in", "not_in"},
	"$new.updated_by": {"eq", "ne", "in", "not_in"},
}

// flowRefs rewrites the table of a version: each {"flow": name} at a place of flowRefOps becomes the id of the live flow of that name. The
// judge never sees a name.
type flowRefs struct {
	f       faults
	lookup  func(name string) (id string, ok bool)
	changed bool
}

// resolveFlowRefs is table with each {"flow": name} replaced by an id (a copy; the table itself is not touched), the faults of the
// names that are misplaced or that name no flow lookup gives, and whether any was replaced. Fault pointers are relative to the table.
func resolveFlowRefs(table any, lookup func(name string) (string, bool)) (any, faults, bool) {
	r := &flowRefs{lookup: lookup}
	out := r.walk(table, "")
	return out, r.f, r.changed
}

func (r *flowRefs) walk(v any, ptr string) any {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["flow"]; ok && len(x) == 1 {
			r.f.add(ptr, FaultFlowRefMisplaced, `{"flow": name} stands only on $actor.id and the stamps created_by and updated_by (eq, ne, in, not_in) and on $actor.via (has, lacks)`)
			return v
		}
		allowed := flowRefOps[versionlife.Str(x, "field")]
		out := make(map[string]any, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			p := ptr + "/" + model.PointerToken(k)
			if slices.Contains(allowed, k) {
				out[k] = r.place(x[k], p, k == "in" || k == "not_in")
			} else {
				out[k] = r.walk(x[k], p)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = r.walk(e, fmt.Sprintf("%s/%d", ptr, i))
		}
		return out
	}
	return v
}

// place is v at an allowed place: a flow name becomes the id, a list (of in, not_in) is placed member by member, any other value is as it was.
func (r *flowRefs) place(v any, ptr string, list bool) any {
	if l, ok := v.([]any); ok && list {
		out := make([]any, len(l))
		for i, e := range l {
			out[i] = r.place(e, fmt.Sprintf("%s/%d", ptr, i), false)
		}
		return out
	}
	m, _ := v.(map[string]any)
	if _, ok := m["flow"]; !ok {
		return v
	}
	name, isStr := m["flow"].(string)
	if len(m) != 1 || !isStr {
		r.f.add(ptr, FaultFlowRefMisplaced, `a flow is named {"flow": "<name>"}, with no other member`)
		return v
	}
	id, ok := r.lookup(name)
	if !ok {
		r.f.add(ptr, FaultUnknownFlow, "no flow of this name is there for you to read: %q", name)
		return v
	}
	r.changed = true
	return id
}

// flowID is the id of the live flow named name when the caller may read it; a flow that is there and cannot be read answers as one that
// is not there (the same question as a flow's step naming a table: flow.catalogue.decision). own is core's declaration of the seed, which has no
// actor for a rule to judge: it reads the flows it made itself.
func (j *Judge) flowID(ctx context.Context, name string, own bool) (string, bool) {
	rows, err := model.ReaderFrom(ctx).List(resFlow, 1, model.CondEq("name", name))
	if err != nil || len(rows) != 1 {
		return "", false
	}
	id := versionlife.Str(rows[0], "id")
	if !own && j.core(ctx, model.Request{Resource: resFlow, Op: model.OpGet, ID: id, Old: rows[0]}) != nil {
		return "", false
	}
	return id, true
}
