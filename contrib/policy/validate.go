// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// MaxConditions and MaxExistsPerResource are the bounds of the scope one resource compiles to (a scope tree is 64 conditions and 8
// exists deep at most): a document that can compile past them would answer 403 at run time, so it is refused when saved.
const (
	MaxConditions        = 64
	MaxExistsPerResource = 8
)

// readActions are the actions on which a request carries no writers (a record to write is not yet there).
var readActions = []string{"read", "get", "list", "create"}

// col is a column as a cell is judged: where its value comes from, its kind and its closed domain (nil: open).
type col struct {
	Column
	kind   string
	domain []string
	scale  int
}

// Validate judges the document against the running catalogue: every resource, action, kind and field it names exists, a cell suits
// its column (the comparison its kind takes, a literal of its domain, a reference of the kind it is compared with, through the same
// parser and check as a condition of a flow or a scope), a deny row has no exists, ne and not_in sit on a closed domain only, no cell
// holds no value, the writers cell is on a resource that keeps writers and a row that names writes, and the compiled scope of a resource
// stays within the bounds of a scope tree. Every fault is in the *[Error], each at its pointer.
func (d Document) Validate(cat Catalogue) error {
	var f faults
	perResource := map[string]int{}
	conds, exists := map[string]int{}, map[string]int{}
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
		if isPolicyResource(t.Resource) {
			f.add(tp+"/resource", FaultBadValue, "%s is a table of the policy module: no table decides it", t.Resource)
			continue
		}
		cols := map[string]col{}
		for j, c := range t.Columns {
			cc, err := resolve(res, c)
			if err != "" {
				f.add(fmt.Sprintf("%s/columns/%d/field", tp, j), FaultUnknownName, "%s", err)
				continue
			}
			cols[c.Key] = cc
		}
		for j, r := range t.Rows {
			rp := fmt.Sprintf("%s/rows/%d", tp, j)
			checkRow(&f, cat, res, r, rp, cols)
			conds[t.Resource] += 1 + len(r.When) // the All of the row and its atoms
			for _, c := range r.When {
				if c.Op == OpExists {
					exists[t.Resource]++
				}
			}
			if r.HasFields {
				for k, name := range r.Fields {
					if fl, ok := res.Fields[name]; !ok || fl.System {
						f.add(fmt.Sprintf("%s/fields/%d", rp, k), FaultUnknownName, "%q is no field of %s a patch may set", name, t.Resource)
					}
				}
			}
		}
	}
	for name, n := range conds {
		if n += 2; n > MaxConditions { // the Any over the allow rows and the Unless over the deny rows
			f.add("/tables", FaultTooMany, "the rows of %s compile to %d conditions: at most %d", name, n, MaxConditions)
		}
		if exists[name] > MaxExistsPerResource {
			f.add("/tables", FaultTooMany, "the rows of %s hold %d exists: at most %d", name, exists[name], MaxExistsPerResource)
		}
	}
	checkMeta(&f, d.Meta)
	for i, c := range d.Cases {
		cp := fmt.Sprintf("/cases/%d", i)
		res, ok := cat[c.Resource]
		switch {
		case !ok:
			f.add(cp+"/resource", FaultUnknownName, "the app has no resource %q", c.Resource)
		case !slices.Contains(res.Actions, c.Action):
			f.add(cp+"/action", FaultUnknownName, "%s has no action %q", c.Resource, c.Action)
		}
		if c.Kind != "" && !slices.Contains(Kinds, c.Kind) {
			f.add(cp+"/kind", FaultBadValue, "%q is none of %s", c.Kind, strings.Join(Kinds, ", "))
		}
	}
	return f.err()
}

// resolve says what a column reads: its kind and closed domain, or why it reads nothing.
func resolve(res Resource, c Column) (col, string) {
	out := col{Column: c}
	switch c.Source {
	case srcRequest:
		switch c.Field {
		case "action":
			out.kind, out.domain = "string", res.Actions
		case "kind":
			out.kind, out.domain = "string", Kinds
		case "anonymous":
			out.kind, out.domain = "bool", []string{"true", "false"}
		case "at":
			out.kind = "time"
		case "writers":
			if !res.Writers {
				return out, fmt.Sprintf("%s keeps no writers", res.Name)
			}
			out.kind = "writers"
		default:
			return out, fmt.Sprintf("$request has no %q (action, anonymous, kind, at, writers)", c.Field)
		}
	case srcActor:
		if c.Field != "id" {
			return out, fmt.Sprintf("$actor has no %q (id)", c.Field)
		}
		out.kind = "string"
	case srcRecord:
		fl, ok := res.Fields[c.Field]
		if !ok {
			return out, fmt.Sprintf("%s has no field %q a row may test", res.Name, c.Field)
		}
		out.kind, out.domain, out.scale = fl.Kind, fl.Enum, fl.Scale
		if fl.Kind == "bool" {
			out.domain = []string{"true", "false"}
		}
	case srcExists:
		out.kind = "exists" // Field is "resource.ref": checked with the cell
	}
	return out, ""
}

var ordered = []string{"int", "time", "date", "decimal"}

func checkRow(f *faults, cat Catalogue, res Resource, r Row, rp string, cols map[string]col) {
	namesWrites := false
	for _, c := range r.When {
		if cc, ok := cols[c.Column]; ok && cc.Source == srcRequest && cc.Field == "action" && (c.Op == OpEq || c.Op == OpIn) {
			namesWrites = !slices.ContainsFunc(c.Vals, func(v Value) bool {
				s, isStr := v.Lit.(string)
				return v.Lit == nil || !isStr || slices.Contains(readActions, s)
			})
		}
	}
	for _, c := range r.When {
		cc, ok := cols[c.Column]
		if !ok || c.Op == "" {
			continue // already a fault
		}
		checkCell(f, cat, res, r, c, cc, namesWrites)
	}
}

func checkCell(f *faults, cat Catalogue, res Resource, r Row, c Cell, cc col, namesWrites bool) {
	bad := func(code, format string, args ...any) { f.add(c.Ptr, code, format, args...) }
	if (c.Op == OpExists) != (cc.Source == srcExists) {
		bad(FaultKind, "an exists cell is for an exists column only, and an exists column takes it only")
		return
	}
	if (c.Op == OpIncludesActor) != (cc.kind == "writers") {
		bad(FaultKind, "includes_actor is the cell of the $request.writers column only, and that column takes it only")
		return
	}
	switch c.Op {
	case OpExists:
		checkExists(f, cat, res, r, c, cc)
		return
	case OpIncludesActor:
		if !namesWrites {
			bad(FaultBadValue, "a row that tests the writers names its actions (an action cell of eq or in) and none of read, get, list, create: they carry no writers")
		}
		return
	}
	if slices.Contains([]string{OpNe, OpNotIn}, c.Op) {
		if cc.domain == nil {
			bad(FaultBadValue, "%s is for a column with a closed domain (an Enum, a boolean, the actions, the kinds): %s.%s has none", c.Op, cc.Source, cc.Field)
			return
		}
	}
	if slices.Contains([]string{OpLt, OpLte, OpGt, OpGte, OpBetween}, c.Op) && !slices.Contains(ordered, cc.kind) {
		bad(FaultKind, "%s compares an int, a time, a date or a decimal, not a %s", c.Op, cc.kind)
		return
	}
	if cc.domain != nil {
		in := map[string]bool{}
		for _, v := range c.Vals {
			if v.Lit == nil {
				continue
			}
			s := fmt.Sprint(v.Lit)
			if in[s] = true; !slices.Contains(cc.domain, s) {
				bad(FaultBadValue, "%q is no value of the column (%s)", s, strings.Join(cc.domain, ", "))
			}
		}
		if (c.Op == OpNe || c.Op == OpNotIn) && len(in) >= len(cc.domain) && allLiteral(c.Vals) {
			bad(FaultBadValue, "the complement is empty: the cell holds no value")
		}
	}
	if c.Op == OpBetween && len(c.Vals) == 2 {
		if lo, hi, ok := numbers(c.Vals); ok && lo > hi {
			bad(FaultBadValue, "between %v and %v holds no value", c.Vals[0].Lit, c.Vals[1].Lit)
		}
	}
	// the shared parser and check: the cell as a condition of the record's field
	node, err := condition(c, cc.Field)
	if err != nil {
		bad(FaultBadValue, "%v", err)
		return
	}
	cond, err := z0.ParseCondition(node)
	if err == nil {
		fi := z0.FieldInfo{Name: cc.Field, Kind: cc.kind, Enum: cc.domain != nil && cc.kind == "string", Scale: cc.scale}
		err = cond.Check(z0.Decl{
			z0.SubjectSlot: {fi},
			"actor":        {{Name: "id", Kind: "string"}},
			"request":      {{Name: "action", Kind: "string"}, {Name: "kind", Kind: "string"}, {Name: "anonymous", Kind: "bool"}, {Name: "at", Kind: "time"}},
		}, z0.ModeScope)
	}
	var ce *z0.ConditionError
	if errors.As(err, &ce) {
		for _, cf := range ce.Faults {
			f.add(c.Ptr, FaultBadValue, "%v at %s: %s", cf.Code, cf.Field, cf.Detail)
		}
	} else if err != nil {
		bad(FaultBadValue, "%v", err)
	}
}

func allLiteral(vs []Value) bool {
	return !slices.ContainsFunc(vs, func(v Value) bool { return v.Lit == nil })
}

func numbers(vs []Value) (lo, hi float64, ok bool) {
	a, ok1 := vs[0].Lit.(json.Number)
	b, ok2 := vs[1].Lit.(json.Number)
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	x, e1 := a.Float64()
	y, e2 := b.Float64()
	return x, y, e1 == nil && e2 == nil
}

// condition is the JSON of a cell as the condition of a field: ne and not_in are eq and in (their column is closed, so the parser
// types the values the same), between is a gte and an lte.
func condition(c Cell, field string) ([]byte, error) {
	val := func(v Value) json.RawMessage { return v.json() }
	one := func(op string, v Value) map[string]any { return map[string]any{"field": field, op: val(v)} }
	list := func() []json.RawMessage {
		out := make([]json.RawMessage, len(c.Vals))
		for i, v := range c.Vals {
			out[i] = val(v)
		}
		return out
	}
	var n any
	switch c.Op {
	case OpEq, OpNe:
		n = one(OpEq, c.Vals[0])
	case OpLt, OpLte, OpGt, OpGte:
		n = one(c.Op, c.Vals[0])
	case OpIn, OpNotIn:
		n = map[string]any{"field": field, "in": list()}
	case OpBetween:
		n = map[string]any{"all": []any{one(OpGte, c.Vals[0]), one(OpLte, c.Vals[1])}}
	default:
		return nil, fmt.Errorf("no operator %q", c.Op)
	}
	return json.Marshal(n)
}

// checkExists: an exists cell is on an allow row only (a deny row reads no data), and its column names resource.ref of a resource of the
// app whose Ref field points at the record asked; the conditions are judged by the shared check against the fields of that resource.
func checkExists(f *faults, cat Catalogue, res Resource, r Row, c Cell, cc col) {
	if r.Effect == deny {
		f.add(c.Ptr, FaultBadValue, "a deny row reads no data: an exists cell is for an allow row")
		return
	}
	relName, ref, _ := strings.Cut(cc.Field, ".")
	if isPolicyResource(relName) { // a read of the policy tables as a predicate would tell a drafter's rows from an approver's
		f.add(c.Ptr, FaultBadValue, "%s is a table of the policy module: no exists asks it", relName)
		return
	}
	rel, ok := cat[relName]
	if !ok {
		f.add(c.Ptr, FaultUnknownName, "the app has no resource %q to ask", relName)
		return
	}
	if fl, ok := rel.Fields[ref]; !ok || fl.Kind != "ref" || fl.System {
		f.add(c.Ptr, FaultUnknownName, "%s has no reference %q to the record asked", relName, ref)
		return
	}
	where := make([]json.RawMessage, len(c.Where))
	copy(where, c.Where)
	node, _ := json.Marshal(map[string]any{"exists": map[string]any{"resource": relName, "field": ref, "where": where}})
	cond, err := z0.ParseCondition(node)
	if err == nil {
		err = cond.Check(z0.Decl{
			z0.SubjectSlot:         fieldInfos(res),
			z0.ExistsSlot(relName): fieldInfos(rel),
			"actor":                {{Name: "id", Kind: "string"}},
		}, z0.ModeScope)
	}
	var ce *z0.ConditionError
	if errors.As(err, &ce) {
		for _, cf := range ce.Faults {
			f.add(c.Ptr, FaultBadValue, "%v at %s: %s", cf.Code, cf.Field, cf.Detail)
		}
	} else if err != nil {
		f.add(c.Ptr, FaultBadValue, "%v", err)
	}
}

// fieldInfos are the fields of a resource as a condition is checked against them.
func fieldInfos(r Resource) []z0.FieldInfo {
	out := make([]z0.FieldInfo, 0, len(r.Fields))
	for _, fl := range r.Fields {
		out = append(out, z0.FieldInfo{Name: fl.Name, Kind: fl.Kind, Enum: len(fl.Enum) > 0, Scale: fl.Scale})
	}
	return out
}

// DecisionMoves are the moves a meta row may name: the moves that decide a change, each "module.move". Today they are the moves the
// module owns; another module that decides (settings, flow) adds its own with its consumer.
var DecisionMoves = []string{"policy.approve", "policy.activate"}

// policyResources are the tables of the module itself: a table may not decide them (they are closed by their own rule).
var policyResources = []string{"policy_version", "policy_head", "policy_approval", "policy_activation"}

// isPolicyResource says a resource is one of the module's own: no table decides it and no exists asks it.
func isPolicyResource(name string) bool { return slices.Contains(policyResources, name) }

func checkMeta(f *faults, m Meta) {
	for _, c := range Classes {
		for i, mv := range m.Classes[c].Moves {
			if !slices.Contains(DecisionMoves, mv) {
				f.add(fmt.Sprintf("/meta/classes/%s/moves/%d", c, i), FaultUnknownName, "%q is no decision move (%s)", mv, strings.Join(DecisionMoves, ", "))
			}
		}
	}
	for i, mv := range m.PersonOnly {
		if !slices.Contains(DecisionMoves, mv) {
			f.add(fmt.Sprintf("/meta/person_only/%d", i), FaultUnknownName, "%q is no decision move (%s)", mv, strings.Join(DecisionMoves, ", "))
		}
	}
}
