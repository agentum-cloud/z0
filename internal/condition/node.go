// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// ValueKind is what a Value is written as.
type ValueKind uint8

const (
	Literal   ValueKind = iota // a JSON string, number or boolean
	Ref                        // {"ref": "$trigger.amount"}
	Now                        // {"now": "-72h"}
	Nil                        // null, of an eq or a ne: the field is empty, or holds a value; in an arithmetic or an input, NULL
	Arith                      // {"+": [a, b]}, and -, * and /
	Aggregate                  // {"count": {"resource": "r", "where": {...}}}, and sum, min, max, mean, median of a field: an input's only
	Values                     // {"values": {"resource": "r", "field": "f", "where": {...}}}: a list, the value of an input only
	Path                       // {"path": {"resource": "r", "key": "k", "edge": "e", "down": true, "from": v}}: a list, the value of an input only
	Call                       // {"round": [x, 2]}, and trim, length, abs, concat, min, max, split_part, fold, date: a built-in function (call.go)
	Items                      // a list of the literals in Args, of the kind Typ: the value of an input that an evaluate gives, never read from a document
	SetVal                     // {"set": [a, b]}, {"union": [a, b]}, {"intersection": [a, b]}, {"difference": [a, b]} and {"size": a}: a set of texts, or the number of its members
)

// Value is one value of an atom: a literal (Text is the string, or the number as written; Bool is a boolean literal, IsBool says
// which), a reference to a value of the run, or the instant of the request moved by a fixed duration.
type Value struct {
	Kind   ValueKind
	Text   string
	IsBool bool
	Bool   bool
	Str    bool // a Literal that is a JSON string (else a number or a boolean)
	Slot   string
	Step   string // Slot "steps": the name of the step
	Field  string // of a Ref; of an Aggregate other than count; of Values, and of the Items an evaluate gives in their place; the edge of a Path
	Dur    time.Duration
	List   bool   // a Ref to a list input that is the whole right side of an in or a not_in, written with no brackets
	Typ    string // of a Literal or Items an evaluate gives as an input: the kind it is read as (of Items, the kind of its members); "" by its form

	Fn       string  // the operator of an Arith, the function of an Aggregate or a Call, "values" or "path"
	Args     []Value // the two of an Arith; the arguments of a Call; the from of a Path
	Resource string  // of an Aggregate, Values and a Path
	Key      string  // of a Path: the child edge of a join resource, "" for a self edge
	Down     bool    // of a Path: walk the self edge in reverse, to every descendant
	Where    *Node   // of an Aggregate and Values, nil for none
}

// Atom is an operator and its value or values: the cell of a table and the part of a node that follows its field.
type Atom struct {
	Op   model.Cmp
	Vals []Value // one value, the list of an In, or the one Ref with List set
}

// Node is one condition: an atom with its Field, or an Any or an All of Subs, or a Not of the one condition in Subs.
type Node struct {
	Atom  // for an atom node only
	Field string
	Subs  []Node
}

// Atoms calls fn for every atom of the condition, in order; the where of a read is not walked (its atoms test another record).
func (n *Node) Atoms(fn func(atom *Node)) {
	if n.Op != model.All && n.Op != model.Any && n.Op != model.Not {
		fn(n)
		return
	}
	for i := range n.Subs {
		n.Subs[i].Atoms(fn)
	}
}

// EachValue calls fn for every value of the condition: those of its atoms, and inside them the operands of an arithmetic and of a path and
// the values of the where of a read.
func (n *Node) EachValue(fn func(*Value)) {
	for i := range n.Subs {
		n.Subs[i].EachValue(fn)
	}
	for i := range n.Vals {
		n.Vals[i].Each(fn)
	}
}

// Each calls fn for v, then for every value inside it, as EachValue.
func (v *Value) Each(fn func(*Value)) {
	fn(v)
	for i := range v.Args {
		v.Args[i].Each(fn)
	}
	if v.Where != nil {
		v.Where.EachValue(fn)
	}
}

// The operators of a set, which only a slot holds ($request.writers): no filter of a Store has them.
const (
	has   = model.Cmp("has")
	lacks = model.Cmp("lacks")
)

var ops = []model.Cmp{model.Eq, model.Ne, model.In, model.NotIn, model.Gt, model.Gte, model.Lt, model.Lte, has, lacks,
	model.Intersects, model.Subset, model.Superset}

// Comparisons lists the operators of an atom.
func Comparisons() []model.Cmp { return slices.Clone(ops) }

const opNames = "eq, ne, lt, lte, gt, gte, in, not_in, has, lacks, intersects, subset, superset"

// gram is the name of op in the grammar: an eq or a ne of two sets is written eq or ne, and the binder calls it SetEq or SetNe.
func gram(op model.Cmp) string {
	switch op {
	case model.SetEq:
		return string(model.Eq)
	case model.SetNe:
		return string(model.Ne)
	}
	return string(op)
}

// setForms are the names of the object forms of a SetVal.
var setForms = []string{"set", "union", "intersection", "difference", "size"}

func isList(op model.Cmp) bool { return op == model.In || op == model.NotIn }

func isOp(name string) (model.Cmp, bool) {
	for _, o := range ops {
		if string(o) == name {
			return o, true
		}
	}
	return "", false
}

// ParseNode reads a condition. Every fault of the document is in the error, each at its pointer.
func ParseNode(data []byte) (Node, error) {
	var f faults
	doc, ok := readDoc(data, &f)
	if !ok {
		return Node{}, f.err()
	}
	b := builder{f: &f}
	n := b.node(doc, 0)
	return n, f.err()
}

// ParseAtom reads an operator-plus-value object alone, as {"eq": {"ref": "$actor.id"}} or {"in": ["create", "ship"]}: the atom of a
// node without its field. It is the function the node parser calls after it has read the field.
func ParseAtom(data []byte) (Atom, error) {
	var f faults
	doc, ok := readDoc(data, &f)
	if !ok {
		return Atom{}, f.err()
	}
	if doc.Kind != ObjectValue {
		f.add(FaultWrongType, "an atom is an object, not %s", doc.Kind)
		return Atom{}, f.err()
	}
	return (&builder{f: &f}).atom(doc.Members), f.err()
}

type builder struct {
	f      *faults
	nodes  int
	capped bool // a size cap was passed and reported: no more nodes are read
	input  bool // the value of an input is read: an aggregate is a value there only
}

// node builds a condition from a value; depth is the groups above it.
func (b *builder) node(v JSON, depth int) Node {
	if v.Kind != ObjectValue {
		b.f.add(FaultWrongType, "a condition is an object, not %s", v.Kind)
		return Node{}
	}
	if !b.count() {
		return Node{}
	}
	var field *Member
	var heads, rest []Member // operators and groups; and the atom's members
	for i, m := range v.Members {
		switch {
		case m.Name == "field":
			field = &v.Members[i]
		case m.Name == "all" || m.Name == "any" || m.Name == "not":
			heads = append(heads, m)
		case isOpName(m.Name):
			heads = append(heads, m)
			rest = append(rest, m)
		default:
			b.f.addAt(m.Name, FaultUnknownKey, "the member %q is not part of a condition", cut(m.Name, maxTokenLen))
		}
	}
	switch {
	case len(heads) == 0:
		b.f.add(FaultMissingOp, "a condition has one of %s, all, any or not", opNames)
		return Node{}
	case len(heads) > 1:
		b.f.add(FaultTwoOperators, "a condition has one operator, not %d", len(heads))
		return Node{}
	}
	h := heads[0]
	if h.Name == "all" || h.Name == "any" || h.Name == "not" {
		if field != nil {
			b.f.addAt("field", FaultUnknownKey, "a %s has no field", h.Name)
		}
		return b.group(h, depth)
	}
	n := Node{}
	if field == nil {
		b.f.add(FaultMissingField, "an atom has a field")
	} else {
		n.Field = b.tested(*field)
	}
	n.Atom = b.atom(rest)
	return n
}

// count adds one node, of a condition or an expression; false when there are too many.
func (b *builder) count() bool {
	if b.nodes++; b.nodes <= model.MaxScopeNodes {
		return true
	}
	if !b.capped {
		b.capped = true
		b.f.add(FaultTooManyNodes, "a condition has more than %d nodes", model.MaxScopeNodes)
	}
	return false
}

func isOpName(s string) bool { _, ok := isOp(s); return ok }

// name reads a member that must be an identifier; at is the pointer step the string is found under.
func (b *builder) name(m Member, at string) string {
	b.f.push(at)
	defer b.f.pop()
	if m.Value.Kind != StringValue {
		b.f.add(FaultWrongType, "%s is a string, not %s", at, m.Value.Kind)
		return ""
	}
	if !ident(m.Value.Str) {
		b.f.add(FaultBadName, "%s is a name of letters, digits and underscores", at)
		return ""
	}
	return m.Value.Str
}

// tested reads the field of an atom: a name of the record's field, or $request.f, $actor.f, $record.f (of a record in hand) or $input.x.
func (b *builder) tested(m Member) string {
	if m.Value.Kind == StringValue && strings.HasPrefix(m.Value.Str, "$") {
		slot, f, _ := strings.Cut(m.Value.Str[1:], ".")
		if step, out, two := strings.Cut(f, "."); slot == "steps" && two && ident(step) && ident(out) { // a flow's $steps.<id>.<output>, as $input.x is
			return m.Value.Str
		}
		if (slot == "request" || slot == actorSlot || slot == RecordSlot || slot == InputSlot || slot == "old" || slot == "new" || slot == "item") && ident(f) {
			return m.Value.Str
		}
		b.f.addAt("field", FaultBadName, "a field is a name of the record, $request.f, $actor.f, $record.f, $old.f, $new.f, $item.f, $input.x or $steps.id.x")
		return ""
	}
	return b.name(m, "field")
}

// ident says whether s is a name: a letter or an underscore, then letters, digits and underscores, at most 64 bytes.
func ident(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

// Flatter is how a condition that nests too deep is written with fewer levels, for the refusal of one.
const Flatter = "an all in an all is one all, and a not over an all is an any of the opposites (ne for eq)"

// group builds an all, an any or a not; h is its member and depth the groups above it.
func (b *builder) group(h Member, depth int) Node {
	b.f.push(h.Name)
	defer b.f.pop()
	depth++
	if depth > model.MaxScopeDepth {
		b.f.add(FaultTooDeep, "all, any and not nest deeper than %d levels: %s", model.MaxScopeDepth, Flatter)
		return Node{}
	}
	n := Node{Atom: Atom{Op: model.Cmp(h.Name)}}
	if n.Op == model.Not { // one condition, an object: a level, as a group is
		n.Subs = []Node{b.node(h.Value, depth)}
		return n
	}
	list := h.Value
	if list.Kind != ArrayValue {
		b.f.add(FaultWrongType, "%s is a list, not %s", h.Name, list.Kind)
		return n
	}
	if len(list.Elems) == 0 {
		b.f.add(FaultEmptyGroup, "%s has at least one condition", h.Name)
		return n
	}
	for i, c := range list.Elems {
		b.f.pushIdx(i)
		n.Subs = append(n.Subs, b.node(c, depth))
		b.f.pop()
	}
	return n
}

// atom builds an operator and its value or values from members, which are the operator's alone (a node has read its field). Every
// fault goes to the faults at the path in force, so a node and a table cell report the same codes.
func (b *builder) atom(mem []Member) (a Atom) {
	var op *Member
	for i, m := range mem {
		switch {
		case isOpName(m.Name):
			if op != nil {
				b.f.add(FaultTwoOperators, "an atom has one operator, not %d", countOps(mem))
				return Atom{}
			}
			op = &mem[i]
		default:
			b.f.addAt(m.Name, FaultUnknownKey, "the member %q is not an operator", cut(m.Name, maxTokenLen))
		}
	}
	if op == nil {
		b.f.add(FaultMissingOp, "an atom has one of %s", opNames)
		return Atom{}
	}
	a.Op = model.Cmp(op.Name)
	b.f.push(op.Name)
	defer b.f.pop()
	if !isList(a.Op) {
		if op.Value.Kind == NullValue && (a.Op == model.Eq || a.Op == model.Ne) {
			a.Vals = []Value{{Kind: Nil}}
		} else {
			a.Vals = []Value{b.value(op.Value)}
		}
		return a
	}
	if op.Value.Kind == ObjectValue && len(op.Value.Members) == 1 && op.Value.Members[0].Name == "ref" {
		switch v := b.ref(op.Value.Members[0].Value); {
		case v.Kind != Ref: // the fault is recorded
		case v.Slot != InputSlot && !isVia(v):
			b.f.add(FaultWrongType, "%s takes a list, a ref to a list input, or $actor.via", a.Op)
		default:
			v.List = true
			a.Vals = []Value{v}
		}
		return a
	}
	if m := op.Value.Members; op.Value.Kind == ObjectValue && len(m) == 1 && m[0].Name != "size" && slices.Contains(setForms, m[0].Name) {
		v := b.setForm(m[0]) // x in a set value: the whole right side, written with no brackets
		v.List = true
		a.Vals = []Value{v}
		return a
	}
	if op.Value.Kind != ArrayValue {
		b.f.add(FaultWrongType, "%s takes a list, not %s", a.Op, op.Value.Kind)
		return a
	}
	switch n := len(op.Value.Elems); {
	case n == 0:
		b.f.add(FaultEmptyList, "an %s has 1 to %d values", a.Op, model.MaxIn)
	case n > model.MaxIn:
		b.f.add(FaultListTooLong, "an %s has 1 to %d values, not %d", a.Op, model.MaxIn, n)
	default:
		for i, v := range op.Value.Elems {
			b.f.pushIdx(i)
			a.Vals = append(a.Vals, b.value(v))
			b.f.pop()
		}
	}
	return a
}

func countOps(mem []Member) (n int) {
	for _, m := range mem {
		if isOpName(m.Name) {
			n++
		}
	}
	return n
}

// value reads one value at the current path: a literal, {"ref": ...} or {"now": ...}.
func (b *builder) value(v JSON) Value {
	switch v.Kind {
	case StringValue:
		if strings.ContainsRune(v.Str, 0) {
			b.f.add(FaultForbiddenCharacter, "a string has no NUL character")
		}
		return Value{Kind: Literal, Text: v.Str, Str: true}
	case NumberValue:
		return Value{Kind: Literal, Text: v.Str}
	case BoolValue:
		return Value{Kind: Literal, IsBool: true, Bool: v.Bool}
	case ObjectValue:
		if len(v.Members) == 1 && v.Members[0].Name == "ref" {
			return b.ref(v.Members[0].Value)
		}
		if len(v.Members) == 1 && v.Members[0].Name == "now" {
			return b.now(v.Members[0].Value)
		}
		if len(v.Members) == 1 {
			switch name := model.ExprOp(v.Members[0].Name); {
			case slices.Contains(setForms, v.Members[0].Name):
				return b.setForm(v.Members[0])
			case isCall(v.Members[0].Name) && v.Members[0].Value.Kind == ArrayValue: // min and max of a list are functions, of an object the aggregates
				return b.call(v.Members[0])
			case name == model.ExprAdd || name == model.ExprSub || name == model.ExprMul || name == model.ExprDiv:
				return b.arith(v.Members[0])
			case slices.Contains(model.Aggs, model.Agg(name)):
				return b.aggregate(v.Members[0])
			case name == model.ExprValues || name == model.ExprPath:
				return b.list(v.Members[0])
			}
		}
		b.f.add(FaultNotScalar, `an object is a value only as {"ref": "$slot.field"}, {"now": "-72h"} or {"+": [a, b]} (-, *, /)`)
	default:
		b.f.add(FaultNotScalar, "a value is a string, a number, a boolean, a ref or a now, not %s", v.Kind)
	}
	return Value{}
}

// setForm reads {"set": [..]}, {"union": [a, b]}, {"intersection": [a, b]}, {"difference": [a, b]} and {"size": a}. The members and the
// operands are values; what they must be (text, a set) is the binder's to check. An empty set is the empty set, not a NULL.
func (b *builder) setForm(m Member) Value {
	b.f.push(m.Name)
	defer b.f.pop()
	if !b.count() {
		return Value{}
	}
	out := Value{Kind: SetVal, Fn: m.Name}
	if m.Name == "size" {
		out.Args = []Value{b.value(m.Value)}
		return out
	}
	if m.Value.Kind != ArrayValue {
		b.f.add(FaultWrongType, "%s is a list, not %s", m.Name, m.Value.Kind)
		return Value{}
	}
	switch n := len(m.Value.Elems); {
	case m.Name != "set" && n != 2:
		b.f.add(FaultWrongType, "%s takes a list of two values", m.Name)
		return Value{}
	case n > model.MaxIn:
		b.f.add(FaultListTooLong, "a set has 0 to %d members, not %d", model.MaxIn, n)
		return Value{}
	}
	for i, e := range m.Value.Elems {
		b.f.pushIdx(i)
		out.Args = append(out.Args, b.value(e))
		b.f.pop()
	}
	return out
}

// operand is a value where null stands for itself: of an arithmetic, and of an input.
func (b *builder) operand(v JSON) Value {
	if v.Kind == NullValue {
		return Value{Kind: Nil}
	}
	return b.value(v)
}

// arith reads {"+": [a, b]} and its like.
func (b *builder) arith(m Member) Value {
	b.f.push(m.Name)
	defer b.f.pop()
	if !b.count() {
		return Value{}
	}
	if m.Value.Kind != ArrayValue || len(m.Value.Elems) != 2 {
		b.f.add(FaultWrongType, "%s takes a list of two values", m.Name)
		return Value{}
	}
	out := Value{Kind: Arith, Fn: m.Name}
	for i, a := range m.Value.Elems {
		b.f.pushIdx(i)
		out.Args = append(out.Args, b.operand(a))
		b.f.pop()
	}
	return out
}

// aggregate reads {"count": {"resource": r, "where": cond}} and, with a field, the other aggregates.
func (b *builder) aggregate(m Member) Value {
	b.f.push(m.Name)
	defer b.f.pop()
	if !b.input {
		b.f.add(FaultNotScalar, "an aggregate is a value of an input only")
		return Value{}
	}
	if !b.count() {
		return Value{}
	}
	if m.Value.Kind != ObjectValue {
		b.f.add(FaultWrongType, "%s is an object, not %s", m.Name, m.Value.Kind)
		return Value{}
	}
	out := Value{Kind: Aggregate, Fn: m.Name}
	count := model.Agg(m.Name) == model.AggCount
	for _, x := range m.Value.Members {
		switch {
		case x.Name == "resource":
			out.Resource = b.name(x, "resource")
		case x.Name == "field" && !count:
			out.Field = b.name(x, "field")
		case x.Name == "where":
			out.Where = b.where(x.Value)
		default:
			b.f.addAt(x.Name, FaultUnknownKey, "the member %q is not part of a %s", cut(x.Name, maxTokenLen), m.Name)
		}
	}
	if out.Resource == "" || !count && out.Field == "" {
		b.f.add(FaultMissingField, "an aggregate has a resource, and a field unless it is a count")
	}
	return out
}

// where reads the where of an aggregate or of values: a condition, with no aggregate or list in it.
func (b *builder) where(v JSON) *Node {
	b.f.push("where")
	defer b.f.pop()
	b.input = false
	defer func() { b.input = true }()
	n := b.node(v, 0)
	return &n
}

// list reads {"values": {"resource": r, "field": f, "where": cond}} or {"path": {"resource": r, "key": k, "edge": e, "from": v}}.
func (b *builder) list(m Member) Value {
	b.f.push(m.Name)
	defer b.f.pop()
	if !b.input {
		b.f.add(FaultNotScalar, "%s is a value of an input only", m.Name)
		return Value{}
	}
	if !b.count() {
		return Value{}
	}
	if m.Value.Kind != ObjectValue {
		b.f.add(FaultWrongType, "%s is an object, not %s", m.Name, m.Value.Kind)
		return Value{}
	}
	out, path := Value{Kind: Values, Fn: m.Name}, m.Name == string(model.ExprPath)
	if path {
		out.Kind = Path
	}
	for _, x := range m.Value.Members {
		switch {
		case x.Name == "resource":
			out.Resource = b.name(x, "resource")
		case x.Name == "field" && !path:
			out.Field = b.name(x, "field")
		case x.Name == "where" && !path:
			out.Where = b.where(x.Value)
		case x.Name == "key" && path:
			out.Key = b.name(x, "key")
		case x.Name == "edge" && path:
			out.Field = b.name(x, "edge")
		case x.Name == "down" && path:
			if x.Value.Kind != BoolValue {
				b.f.addAt("down", FaultWrongType, "down is true or false, not %s", x.Value.Kind)
			}
			out.Down = x.Value.Bool
		case x.Name == "from" && path:
			b.f.push("from")
			out.Args = []Value{b.operand(x.Value)}
			b.f.pop()
		default:
			b.f.addAt(x.Name, FaultUnknownKey, "the member %q is not part of a %s", cut(x.Name, maxTokenLen), m.Name)
		}
	}
	if out.Resource == "" || out.Field == "" || path && out.Args == nil {
		b.f.add(FaultMissingField, "values has a resource and a field; a path has a resource, an edge and a from")
	}
	return out
}

// ref reads the string of a {"ref": ...}: $slot.field, or $steps.name.field: a whole value, no deeper path.
func (b *builder) ref(v JSON) Value {
	b.f.push("ref")
	defer b.f.pop()
	if v.Kind != StringValue {
		b.f.add(FaultWrongType, "a ref is a string, not %s", v.Kind)
		return Value{}
	}
	parts := strings.Split(strings.TrimPrefix(v.Str, "$"), ".")
	out := Value{Kind: Ref}
	ok := strings.HasPrefix(v.Str, "$") && len(v.Str) <= MaxStringLen
	switch {
	case !ok:
	case len(parts) == 2:
		out.Slot, out.Field = parts[0], parts[1]
		ok = ident(out.Slot) && out.Slot != "steps" && ident(out.Field)
	case len(parts) == 3:
		out.Slot, out.Step, out.Field = parts[0], parts[1], parts[2]
		ok = out.Slot == "steps" && ident(out.Step) && ident(out.Field)
	default:
		ok = false
	}
	if !ok {
		b.f.add(FaultBadReference, "a reference is $slot.field or $steps.name.field, one whole value, no deeper path")
		return Value{}
	}
	return out
}

// The calendar units a now offset refuses, so that its error says why.
var calendar = map[byte]bool{'d': true, 'w': true, 'y': true}

// now reads the string of a {"now": ...}: an optional sign and a fixed duration of hours, minutes and seconds, at most ten years.
func (b *builder) now(v JSON) Value {
	b.f.push("now")
	defer b.f.pop()
	if v.Kind != StringValue {
		b.f.add(FaultWrongType, "a now is a string, not %s", v.Kind)
		return Value{}
	}
	d, code, detail := ParseDuration(v.Str)
	if code != "" {
		b.f.add(code, "%s", detail)
		return Value{}
	}
	return Value{Kind: Now, Dur: d}
}

// MaxOffset is the most a now offset moves the instant, either way.
const MaxOffset = 10 * 365 * 24 * time.Hour

// ParseDuration reads [-+]? followed by one or more of <digits>h, <digits>m, <digits>s: "-72h", "1h30m", "90s". A calendar unit (d, w,
// mo, y) is refused: a day is not always 24 hours. code is "" when it parsed.
func ParseDuration(s string) (d time.Duration, code, detail string) {
	orig := s
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return 0, FaultBadDuration, "a now offset is a duration such as -72h, 15m or 1h30m"
	}
	var total int64
	for s != "" {
		i := 0
		var n int64
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			if i > 9 {
				return 0, FaultBadDuration, "a now offset number is too long"
			}
			n = n*10 + int64(s[i]-'0')
			i++
		}
		if i == 0 || i == len(s) {
			return 0, FaultBadDuration, fmt.Sprintf("%q is not a duration such as -72h, 15m or 1h30m", cut(orig, 64))
		}
		var unit time.Duration
		switch u := s[i]; {
		case u == 'h':
			unit = time.Hour
		case u == 'm' && (i+1 == len(s) || s[i+1] != 'o'):
			unit = time.Minute
		case u == 's':
			unit = time.Second
		case calendar[u] || u == 'm':
			return 0, FaultCalendarUnit, fmt.Sprintf("%q has a calendar unit: use hours, minutes and seconds (a day is 24h only on some days)", cut(orig, 64))
		default:
			return 0, FaultBadDuration, fmt.Sprintf("%q is not a duration such as -72h, 15m or 1h30m", cut(orig, 64))
		}
		if n > int64(MaxOffset/unit) {
			return 0, FaultBadDuration, fmt.Sprintf("a now offset is at most %d hours", int64(MaxOffset/time.Hour))
		}
		total += n * int64(unit)
		if total > int64(MaxOffset) {
			return 0, FaultBadDuration, fmt.Sprintf("a now offset is at most %d hours", int64(MaxOffset/time.Hour))
		}
		s = s[i+1:]
	}
	if neg {
		total = -total
	}
	return time.Duration(total), "", ""
}

// FormatDuration writes d as ParseDuration reads it, in its shortest form: 0s, -72h, 1h30m, 45s.
func FormatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	var b strings.Builder
	if d < 0 {
		b.WriteByte('-')
		d = -d
	}
	if h := d / time.Hour; h > 0 {
		fmt.Fprintf(&b, "%dh", h)
		d -= h * time.Hour
	}
	if m := d / time.Minute; m > 0 {
		fmt.Fprintf(&b, "%dm", m)
		d -= m * time.Minute
	}
	if s := d / time.Second; s > 0 {
		fmt.Fprintf(&b, "%ds", s)
	}
	return b.String()
}

// Text is the reference as written: $trigger.amount, $steps.calc.value.
func (v Value) RefText() string {
	if v.Slot == "steps" || v.Step != "" {
		return "$steps." + v.Step + "." + v.Field
	}
	return "$" + v.Slot + "." + v.Field
}

func marshalString(s string) ([]byte, error) { return json.Marshal(s) }

func (v Value) appendJSON(b *bytes.Buffer) {
	switch v.Kind {
	case Nil:
		b.WriteString("null")
	case Items:
		b.WriteByte('[')
		for i, a := range v.Args {
			if i > 0 {
				b.WriteByte(',')
			}
			a.appendJSON(b)
		}
		b.WriteByte(']')
	case SetVal:
		if v.Fn == "size" {
			b.WriteString(`{"size":`)
			v.Args[0].appendJSON(b)
			b.WriteByte('}')
			return
		}
		fallthrough
	case Arith, Call:
		b.WriteString(`{` + quote(v.Fn) + `:[`)
		for i, a := range v.Args {
			if i > 0 {
				b.WriteByte(',')
			}
			a.appendJSON(b)
		}
		b.WriteString(`]}`)
	case Aggregate:
		b.WriteString(`{` + quote(v.Fn) + `:{"resource":` + quote(v.Resource))
		if v.Field != "" {
			b.WriteString(`,"field":` + quote(v.Field))
		}
		if v.Where != nil {
			b.WriteString(`,"where":`)
			v.Where.appendJSON(b)
		}
		b.WriteString(`}}`)
	case Values:
		b.WriteString(`{"values":{"resource":` + quote(v.Resource) + `,"field":` + quote(v.Field))
		if v.Where != nil {
			b.WriteString(`,"where":`)
			v.Where.appendJSON(b)
		}
		b.WriteString(`}}`)
	case Path:
		b.WriteString(`{"path":{"resource":` + quote(v.Resource))
		if v.Key != "" {
			b.WriteString(`,"key":` + quote(v.Key))
		}
		b.WriteString(`,"edge":` + quote(v.Field))
		if v.Down {
			b.WriteString(`,"down":true`)
		}
		b.WriteString(`,"from":`)
		v.Args[0].appendJSON(b)
		b.WriteString(`}}`)
	case Ref:
		b.WriteString(`{"ref":` + quote(v.RefText()) + `}`)
	case Now:
		b.WriteString(`{"now":` + quote(FormatDuration(v.Dur)) + `}`)
	default:
		switch {
		case v.IsBool:
			fmt.Fprint(b, v.Bool)
		case v.Str:
			b.WriteString(quote(v.Text))
		default:
			b.WriteString(v.Text)
		}
	}
}

// appendMembers writes the operator and its value or values, as `"eq":3`, with no braces: the part a node and a table cell share.
func (a Atom) appendMembers(b *bytes.Buffer) {
	b.WriteString(quote(string(a.Op)) + `:`)
	if !isList(a.Op) || len(a.Vals) == 1 && a.Vals[0].List {
		a.Vals[0].appendJSON(b)
		return
	}
	b.WriteByte('[')
	for i, v := range a.Vals {
		if i > 0 {
			b.WriteByte(',')
		}
		v.appendJSON(b)
	}
	b.WriteByte(']')
}

// MarshalJSON writes the atom as {"eq": ...}.
func (a Atom) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	a.appendMembers(&b)
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (n Node) appendJSON(b *bytes.Buffer) {
	switch n.Op {
	case model.All, model.Any:
		b.WriteString(`{` + quote(string(n.Op)) + `:`)
		n.appendList(b)
		b.WriteByte('}')
	case model.Not:
		b.WriteString(`{"not":`)
		n.Subs[0].appendJSON(b)
		b.WriteByte('}')
	default:
		b.WriteString(`{"field":` + quote(n.Field) + `,`)
		n.appendMembers(b)
		b.WriteByte('}')
	}
}

func (n Node) appendList(b *bytes.Buffer) {
	b.WriteByte('[')
	for i, s := range n.Subs {
		if i > 0 {
			b.WriteByte(',')
		}
		s.appendJSON(b)
	}
	b.WriteByte(']')
}

// MarshalJSON writes the canonical form of the condition: members in a fixed order, no space, numbers as written, a duration in its
// shortest form, so that parsing it again and writing it gives the same bytes.
func (n Node) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	n.appendJSON(&b)
	return b.Bytes(), nil
}
