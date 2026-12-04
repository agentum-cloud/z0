// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// MaxConditions and MaxExistsPerResource are the bounds of the scope one resource compiles to (a scope tree is 64 conditions and 8
// exists deep at most): a document that can compile past them would answer 403 at run time, so it is refused when saved.
const (
	MaxConditions        = 64
	MaxExistsPerResource = 8
	MaxDepth             = 4
)

// readActions are the actions on which a request carries no writers (a record to write is not yet there).
var readActions = []string{"read", "get", "list", "create"}

// kindSet is the kind of a column that is a set of strings, $request.scopes and $actor.via: its cells are has and lacks of one constant, and
// no other column takes them.
const kindSet = "set"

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
		byRes[t.Resource] = append(byRes[t.Resource], t)
		for j, r := range t.Rows {
			rp := fmt.Sprintf("%s/rows/%d", tp, j)
			checkRow(&f, cat, res, r, rp, cols)
			if r.HasFields {
				for k, name := range r.Fields {
					if fl, ok := res.Fields[name]; !ok || fl.System {
						f.add(fmt.Sprintf("%s/fields/%d", rp, k), FaultUnknownName, "%q is no field of %s a patch may set", name, t.Resource)
					}
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byRes)) {
		if msg := boundsFault(name, byRes[name]); msg != "" {
			f.add("/tables", FaultTooMany, "%s", msg)
		}
	}
	checkMeta(&f, d.Meta)
	checkHighImpact(&f, cat, d.HighImpact)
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
		case "anonymous", "internal":
			out.kind, out.domain = "bool", []string{"true", "false"}
		case "handler":
			out.kind = "string"
		case "token":
			out.kind, out.domain = "string", TokenKinds
		case "scopes":
			out.kind = kindSet
		case "at":
			out.kind = "time"
		case "writers":
			if !res.Writers {
				return out, fmt.Sprintf("%s keeps no writers", res.Name)
			}
			out.kind = "writers"
		default:
			return out, fmt.Sprintf("$request has no %q (action, anonymous, internal, handler, kind, token, scopes, at, writers)", c.Field)
		}
	case srcActor:
		switch c.Field {
		case "id":
			out.kind = "string"
		case "via":
			out.kind = kindSet
		case "present", "direct":
			out.kind, out.domain = "bool", []string{"true", "false"}
		default:
			return out, fmt.Sprintf("$actor has no %q (id, via, present, direct)", c.Field)
		}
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

// scopeSize is what the enabled rows of one resource compile to at most, all kept at once: the conditions of the scope tree (the Unless and
// the Any, the All of each row, each atom: a between is two; an exists is itself and, counted all the way down, the nodes of its where), the
// exists, and the deepest nesting (Unless, Any, All, then an exists and what its where nests). Check and compile both ask it, so what the
// check accepts the compile does not close and core does not refuse at run time.
func scopeSize(tables []Table) (nodes, exists, depth int) {
	nodes = 2
	denies, allows := 0, 0
	type live struct {
		r      Row
		source map[string]string // column key to its source: only a record or exists cell is an atom of the tree, the rest is judged in Go
	}
	var rows []live
	for _, t := range tables {
		source := map[string]string{}
		for _, c := range t.Columns {
			source[c.Key] = c.Source
		}
		for _, r := range t.Rows {
			if t.Disabled || r.Disabled {
				continue
			}
			rows = append(rows, live{r, source})
			if r.Effect == deny {
				denies++
			} else {
				allows++
			}
		}
	}
	for _, l := range rows {
		nodes++
		atoms, below := 0, 0
		for _, c := range l.r.When {
			inTree := l.source[c.Column] == srcRecord
			switch c.Op {
			case OpExists:
				n, e, d := whereSize(c.Where)
				nodes += 1 + n
				exists += 1 + e
				atoms++
				below = max(below, 1+d) // the Exists and what its where nests
			case OpBetween:
				nodes += 2
				atoms += 2
			default:
				nodes++
				atoms += b2i(inTree)
			}
		}
		if below > 0 {
			depth = max(depth, below+b2i(denies > 0)+b2i(allows > 1)+b2i(atoms > 1))
		}
	}
	return nodes, exists, depth
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// whereSize counts the conditions of an exists' where, nested any, all and exists included: the nodes, the exists among them and how deep they nest.
func whereSize(items []json.RawMessage) (nodes, exists, depth int) {
	for _, raw := range items {
		n, e, d := nodeSize(raw)
		nodes, exists, depth = nodes+n, exists+e, max(depth, d)
	}
	return
}

func nodeSize(raw json.RawMessage) (nodes, exists, depth int) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return 1, 0, 0
	}
	for k, v := range m {
		switch k {
		case "all", "any":
			var kids []json.RawMessage
			if json.Unmarshal(v, &kids) == nil {
				n, e, d := whereSize(kids)
				return 1 + n, e, 1 + d
			}
		case "exists":
			var ex struct {
				Where []json.RawMessage `json:"where"`
			}
			if json.Unmarshal(v, &ex) == nil {
				n, e, d := whereSize(ex.Where)
				return 1 + n, 1 + e, 1 + d
			}
		}
	}
	return 1, 0, 0
}

// boundsFault says why the rows of a resource compile past the bounds of a scope tree, or "".
func boundsFault(name string, tables []Table) string {
	nodes, exists, depth := scopeSize(tables)
	switch {
	case nodes > MaxConditions:
		return fmt.Sprintf("the rows of %s compile to %d conditions: at most %d", name, nodes, MaxConditions)
	case exists > MaxExistsPerResource:
		return fmt.Sprintf("the rows of %s hold %d exists: at most %d", name, exists, MaxExistsPerResource)
	case depth > MaxDepth:
		return fmt.Sprintf("the rows of %s nest %d levels (Unless, Any, All, an exists and what its where nests): at most %d", name, depth, MaxDepth)
	}
	return ""
}

func isAction(cc col) bool { return cc.Source == srcRequest && cc.Field == "action" }

// literalSet is the literal values of a list as strings; on the action column "read" stands for get and list (as the compile reads it).
func literalSet(cc col, vals []Value) []string {
	var out []string
	for _, v := range vals {
		switch s := fmt.Sprint(v.Lit); {
		case v.Lit == nil:
		case isAction(cc) && s == "read":
			out = append(out, "get", "list")
		default:
			out = append(out, s)
		}
	}
	return out
}

// complement is what ne and not_in leave of the closed domain of the column, the same set the compile expands them to.
func complement(cc col, vals []Value) []string {
	in := literalSet(cc, vals)
	var out []string
	for _, d := range cc.domain {
		if !slices.Contains(in, d) && (!isAction(cc) || d != "read") {
			out = append(out, d)
		}
	}
	return out
}

func checkRow(f *faults, cat Catalogue, res Resource, r Row, rp string, cols map[string]col) {
	namesWrites := false
	for _, c := range r.When {
		cc, ok := cols[c.Column]
		if !ok || !isAction(cc) || !allLiteral(c.Vals) {
			continue
		}
		var set []string // the actions the cell admits, as the compile expands it
		switch c.Op {
		case OpEq, OpIn:
			set = literalSet(cc, c.Vals)
		case OpNe, OpNotIn:
			set = complement(cc, c.Vals)
		}
		if len(set) > 0 && !slices.ContainsFunc(set, func(a string) bool { return slices.Contains(readActions, a) }) {
			namesWrites = true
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
	if (c.Op == OpHas || c.Op == OpLacks) != (cc.kind == kindSet) {
		bad(FaultKind, "has and lacks are the cells of a set column ($request.scopes, $actor.via) only, and a set column takes no other: no order, no in over it")
		return
	}
	switch c.Op {
	case OpHas, OpLacks:
		checkSetCell(f, cat, c, cc)
		return
	case OpExists:
		checkExists(f, cat, res, r, c, cc)
		return
	case OpIncludesActor:
		if !namesWrites {
			bad(FaultBadValue, "a row that tests the writers names write actions only: an action cell (eq, in, ne or not_in; read is get and list) that admits none of get, list and create, which carry no writers")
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
		if (c.Op == OpNe || c.Op == OpNotIn) && allLiteral(c.Vals) && len(complement(cc, c.Vals)) == 0 {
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
		// $actor.id is an open string, yet a list of constant ids is judged once in Go like any request cell: the shared check lets it take in
		fi := z0.FieldInfo{Name: cc.Field, Kind: cc.kind, Enum: cc.domain != nil && cc.kind == "string" || (cc.Source == srcActor && cc.Field == "id" || cc.Source == srcRequest && cc.Field == "handler") && c.Op == OpIn, Scale: cc.scale}
		err = cond.Check(z0.Decl{
			z0.SubjectSlot: {fi},
			"actor":        {{Name: "id", Kind: "string"}},
			"request":      {{Name: "action", Kind: "string"}, {Name: "kind", Kind: "string"}, {Name: "anonymous", Kind: "bool"}, {Name: "internal", Kind: "bool"}, {Name: "handler", Kind: "string"}, {Name: "at", Kind: "time"}},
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

// checkSetCell: has and lacks name one literal string; a scope is one the catalogue knows (a name it lacks is refused here, and the resource is
// closed at run time as for any name it lost), a link of the chain any actor id.
func checkSetCell(f *faults, cat Catalogue, c Cell, cc col) {
	var s string
	ok := len(c.Vals) == 1
	if ok {
		s, ok = c.Vals[0].Lit.(string)
	}
	switch {
	case !ok || s == "":
		f.add(c.Ptr, FaultBadValue, "%s names one constant, a non-empty string", c.Op)
	case cc.Field == "scopes" && !slices.Contains(cat.Scopes(), s):
		f.add(c.Ptr, FaultUnknownName, "the app has no scope %q", s)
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
// app whose Ref field points at the record asked, or only resource (no join: the conditions say which related records, and {"ref":
// "$record.field"} is a field of the record asked, of the same kind as the related field it equals); the conditions are judged by the shared check against the fields of that resource.
func checkExists(f *faults, cat Catalogue, res Resource, r Row, c Cell, cc col) {
	if r.Effect == deny {
		f.add(c.Ptr, FaultBadValue, "a deny row reads no data: an exists cell is for an allow row")
		return
	}
	relName, ref, joined := strings.Cut(cc.Field, ".")
	if isPolicyResource(relName) { // a read of the policy tables as a predicate would tell a drafter's rows from an approver's
		f.add(c.Ptr, FaultBadValue, "%s is a table of the policy module: no exists asks it", relName)
		return
	}
	rel, ok := cat[relName]
	if !ok {
		f.add(c.Ptr, FaultUnknownName, "the app has no resource %q to ask", relName)
		return
	}
	if fl, ok := rel.Fields[ref]; joined && (!ok || fl.Kind != "ref" || fl.System) {
		f.add(c.Ptr, FaultUnknownName, "%s has no reference %q to the record asked", relName, ref)
		return
	}
	where := make([]json.RawMessage, len(c.Where))
	copy(where, c.Where)
	node, _ := json.Marshal(existsNode(relName, ref, where))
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

// existsNode is the shared condition of an exists column: the related resource, the Ref that joins on the id of the record asked (none: the
// exists joins on nothing, and its conditions name the record by {"ref": "$record.field"}), and the conditions.
func existsNode(rel, ref string, where []json.RawMessage) map[string]any {
	m := map[string]any{"resource": rel, "where": where}
	if ref != "" {
		m["field"] = ref
	}
	return map[string]any{"exists": m}
}

// fieldInfos are the fields of a resource as a condition is checked against them.
func fieldInfos(r Resource) []z0.FieldInfo {
	out := make([]z0.FieldInfo, 0, len(r.Fields))
	for _, fl := range r.Fields {
		out = append(out, z0.FieldInfo{Name: fl.Name, Kind: fl.Kind, Enum: len(fl.Enum) > 0, Scale: fl.Scale})
	}
	for _, name := range r.Secrets {
		out = append(out, z0.FieldInfo{Name: name, Kind: "string", Secret: true})
	}
	return out
}

// DecisionMoves are the moves a meta row may name: the moves that decide a change, each "module.move": a version's approval and activation,
// the acknowledgement of a finding that blocks an activation, and the confirm and the reject of a pending change of a setting. The meta rows
// of the version in force decide them, never a table. Another module that decides (flow) adds its own with its consumer.
var DecisionMoves = []string{"policy.approve", "policy.activate", "policy.acknowledge", "settings.confirm", "settings.reject", "flow.publish", "flow.activate", "flow.retire", "flow.discard", "flow.adopt", "flow.renew", "flow.resolve"}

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

// checkHighImpact refuses a high_impact key that cannot name a setting: it has a qualifier, the app has no settings resource, or the
// catalogue was given the declared keys (WithSettingKeys) and none is this one.
func checkHighImpact(f *faults, cat Catalogue, keys []string) {
	for i, k := range keys {
		p := fmt.Sprintf("/high_impact/%d", i)
		switch r, ok := cat["setting"]; {
		case strings.Contains(k, "@"):
			f.add(p, FaultBadValue, "%q: name the key without its @qualifier (every qualified row follows its key)", k)
		case !ok:
			f.add(p, FaultUnknownName, "the app has no resource setting: no key can be high impact")
		case r.Keys != nil && !slices.Contains(r.Keys, k):
			f.add(p, FaultUnknownName, "no setting declares the key %q", k)
		}
	}
}
