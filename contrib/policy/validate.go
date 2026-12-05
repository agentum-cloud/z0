// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// MaxConditions, MaxAggregates and MaxDepth are the bounds of the scope one resource compiles to (a scope tree of core is 64
// conditions, 8 reads of other records and 4 levels at most): a document that can compile past them would answer 403 at run time, so it
// is refused when saved.
const (
	MaxConditions = 64
	MaxAggregates = 8
	MaxDepth      = 4
)

// Validate judges the document against the running catalogue: every resource, action, kind, scope and field it names exists, a literal
// is of the closed domain of what it is compared with, inputs and conditions pass the shared check of core, no aggregate reads a table of
// this module, and the compiled scope of a resource stays within the bounds of a scope tree. Every fault is in the *[Error], each at its
// pointer.
func (d Document) Validate(cat Catalogue) error {
	var f faults
	perResource := map[string]int{}
	byRes := map[string][]Table{}
	for i, t := range d.Tables {
		tp := fmt.Sprintf("/tables/%d", i)
		res, ok := cat[t.Resource]
		if !ok {
			f.add(tp+"/resource", FaultUnknownName, "the app has no resource %q", t.Resource)
			continue
		}
		if perResource[t.Resource]++; perResource[t.Resource] > MaxTables {
			f.add(tp+"/resource", FaultTooMany, "at most %d tables for one resource", MaxTables)
		}
		byRes[t.Resource] = append(byRes[t.Resource], t)
		checkTable(&f, cat, res, t, tp)
	}
	for _, name := range slices.Sorted(maps.Keys(byRes)) {
		if msg := boundsFault(name, byRes[name]); msg != "" {
			f.add("/tables", FaultTooMany, "%s", msg)
		}
	}
	return f.err()
}

// checkTable is the check of the inputs and the rows of one table of res.
func checkTable(f *faults, cat Catalogue, res Resource, t Table, tp string) {
	env := withRelated(facts{}.env(res), cat, t.Inputs)
	for _, rel := range aggregated(decoded(t.Inputs)) {
		if _, ok := cat[rel]; !ok {
			f.add(tp+"/inputs", FaultUnknownName, "the app has no resource %q to read", rel)
		}
	}
	decl := z0.Decl{}
	for name, s := range env.Slots {
		decl[name] = s.Fields
	}
	decl["request"] = slices.DeleteFunc(slices.Clone(decl["request"]), func(fi z0.FieldInfo) bool { return fi.Name == handlerRef })
	var inputs []z0.Input
	if t.Inputs != nil {
		var err error
		if inputs, err = z0.ParseInputs(t.Inputs); err == nil {
			var probe z0.Condition // the inputs are checked once, with a condition that reads none of them
			if probe, err = z0.ParseCondition([]byte(`{"field":"$request.action","eq":"get"}`)); err == nil {
				err = probe.Check(decl, inputs...)
			}
		}
		if err != nil {
			conditionFaults(f, tp+"/inputs", err)
			return
		}
	}
	for j, r := range t.Rows {
		rp := fmt.Sprintf("%s/rows/%d", tp, j)
		for k, name := range r.Then.Fields {
			if fl, ok := res.Fields[name]; !ok || fl.System {
				f.add(fmt.Sprintf("%s/then/fields/%d", rp, k), FaultUnknownName, "%q is no field of %s a patch may set", name, t.Resource)
			}
		}
		if r.When == nil {
			continue
		}
		c, err := z0.ParseCondition(r.When)
		if err == nil {
			err = c.Check(decl, inputs...)
		}
		if err != nil {
			conditionFaults(f, rp+"/when", err)
		}
		atoms(decoded(r.When), func(a map[string]any) { checkAtom(f, cat, res, a, rp+"/when") })
	}
}

// checkAtom is what the shared check does not know: the closed domains and names of the app. A name outside them would leave a deny row
// that never fires.
func checkAtom(f *faults, cat Catalogue, res Resource, a map[string]any, ptr string) {
	if _, ok := a["exists"]; ok {
		f.add(ptr, FaultBadValue, "a row reads no other record: read it in an input")
		return
	}
	field, _ := a["field"].(string)
	op, val := operator(a)
	refs, _ := refsOf(val)
	if !res.Writers && slices.Contains(append(refs, field), "$request.writers") {
		f.add(ptr, FaultUnknownName, "%s keeps no writers", res.Name)
	}
	var domain []string
	switch field {
	case "$request.action":
		domain = slices.DeleteFunc(slices.Clone(res.Actions), func(a string) bool { return a == "read" }) // "read" is the name of a case, never of a request
	case "$request.kind":
		domain = Kinds
	case "$request.token":
		domain = TokenKinds
	case "$request.scopes":
		domain = cat.Scopes()
	case "$request.amr":
		domain = amrValues
	default:
		name := strings.TrimPrefix(strings.TrimPrefix(field, "$old."), "$new.")
		domain = res.Fields[name].Enum
	}
	if domain == nil && field != "$request.scopes" {
		return
	}
	vals, ok := val.([]any)
	if !ok {
		vals = []any{val}
	}
	for _, v := range vals {
		if s, ok := v.(string); ok && !slices.Contains(domain, s) {
			code := FaultBadValue
			if (op == "has" || op == "lacks") && field != "$request.amr" { // a method of amr is a value, a scope is a name of the app
				code = FaultUnknownName
			}
			f.add(ptr, code, "%q is no value of %s (%s)", s, field, strings.Join(domain, ", "))
		}
	}
}

// boundsFault says why the rows of a resource compile past the bounds of a scope tree, or "". Check and compile both ask it.
func boundsFault(name string, tables []Table) string {
	nodes, aggs, depth, denies, allows := 2, 0, 0, 0, 0
	for _, t := range tables {
		inputs := inputSizes(t.Inputs)
		for _, r := range t.Rows {
			when := decoded(r.When)
			s := measure(when, inputs)
			nodes, aggs = min(nodes+max(1, s.nodes), 1000), min(aggs+s.aggs, 1000) // the root of when is the row
			d, _ := depthOf(when)
			depth = max(depth, d)
			if r.Then.Effect == deny {
				denies++
			} else {
				allows++
			}
		}
	}
	if depth > 0 {
		depth += b2i(denies > 0) + b2i(allows > 1)
	}
	switch {
	case nodes > MaxConditions:
		return fmt.Sprintf("the rows of %s compile to %d conditions: at most %d", name, nodes, MaxConditions)
	case aggs > MaxAggregates:
		return fmt.Sprintf("the rows of %s read %d aggregates: at most %d", name, aggs, MaxAggregates)
	case depth > MaxDepth:
		return fmt.Sprintf("the rows of %s nest %d levels (Unless, Any and the groups of a row): at most %d", name, depth, MaxDepth)
	}
	return ""
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// fieldInfos are the fields of a resource as a condition is checked against them.
func fieldInfos(r Resource) []z0.FieldInfo {
	out := make([]z0.FieldInfo, 0, len(r.Fields))
	for _, fl := range r.Fields {
		out = append(out, z0.FieldInfo{Name: fl.Name, Kind: fl.Kind, Enum: len(fl.Enum) > 0, Scale: fl.Scale, Target: fl.Target})
	}
	for _, name := range r.Secrets {
		out = append(out, z0.FieldInfo{Name: name, Kind: "string", Secret: true})
	}
	return out
}
