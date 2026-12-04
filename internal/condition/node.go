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
	Field  string // of a Ref; of an Aggregate other than count
	Dur    time.Duration

	Fn       string  // the operator of an Arith, the function of an Aggregate
	Args     []Value // the two of an Arith
	Resource string  // of an Aggregate
	Where    *Node   // of an Aggregate, nil for none
}

// Atom is an operator and its value or values: the cell of a table and the part of a node that follows its field.
type Atom struct {
	Op   model.Cmp
	Vals []Value // one value, or the list of an In
}

// Node is one condition: an atom with its Field, an Any or an All of Subs, or an Exists of the records of Resource that hold a Ref
// Field to the record asked and satisfy every one of Subs.
type Node struct {
	Atom            // for an atom node only
	Field, Resource string
	Subs            []Node
}

// The operators of a set, which only a slot holds ($request.writers): no filter of a Store has them.
const (
	has   = model.Cmp("has")
	lacks = model.Cmp("lacks")
)

var ops = []model.Cmp{model.Eq, model.Ne, model.In, model.NotIn, model.Gt, model.Gte, model.Lt, model.Lte, has, lacks}

const opNames = "eq, ne, lt, lte, gt, gte, in, not_in, has, lacks"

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
	if doc.k != kObj {
		f.add(FaultWrongType, "an atom is an object, not %s", doc.k)
		return Atom{}, f.err()
	}
	a, _ := (&builder{f: &f}).atom(doc.mem)
	return a, f.err()
}

type builder struct {
	f      *faults
	nodes  int
	exists int
	capped bool // a size cap was passed and reported: no more nodes are read
	input  bool // the value of an input is read: an aggregate is a value there only
}

// node builds a condition from a value; depth is the groups above it.
func (b *builder) node(v jv, depth int) Node {
	if v.k != kObj {
		b.f.add(FaultWrongType, "a condition is an object, not %s", v.k)
		return Node{}
	}
	if !b.count() {
		return Node{}
	}
	var field *member
	var heads, rest []member // operators, groups and exists; and the atom's members
	for i, m := range v.mem {
		switch {
		case m.name == "field":
			field = &v.mem[i]
		case m.name == "all" || m.name == "any" || m.name == "exists":
			heads = append(heads, m)
		case isOpName(m.name):
			heads = append(heads, m)
			rest = append(rest, m)
		case isNot(m.name):
			b.f.addAt(m.name, FaultNotRefused, "there is no not: a condition says what is allowed, never what is not")
		default:
			b.f.addAt(m.name, FaultUnknownKey, "the member %q is not part of a condition", cut(m.name, maxTokenLen))
		}
	}
	switch {
	case len(heads) == 0:
		b.f.add(FaultMissingOp, "a condition has one of %s, all, any or exists", opNames)
		return Node{}
	case len(heads) > 1:
		b.f.add(FaultTwoOperators, "a condition has one operator, not %d", len(heads))
		return Node{}
	}
	h := heads[0]
	if h.name == "all" || h.name == "any" || h.name == "exists" {
		if field != nil {
			b.f.addAt("field", FaultUnknownKey, "a %s has no field", h.name)
		}
		return b.group(h, depth)
	}
	n := Node{}
	if field == nil {
		b.f.add(FaultMissingField, "an atom has a field")
	} else {
		n.Field = b.tested(*field)
	}
	n.Atom, _ = b.atom(rest)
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

func isNot(s string) bool {
	t := strings.ToLower(strings.Trim(s, "_- !$"))
	return t == "not" || t == "neq" || t == "nin" || t == "nor"
}

// name reads a member that must be an identifier; at is the pointer step the string is found under.
func (b *builder) name(m member, at string) string {
	b.f.push(at)
	defer b.f.pop()
	if m.v.k != kStr {
		b.f.add(FaultWrongType, "%s is a string, not %s", at, m.v.k)
		return ""
	}
	if !ident(m.v.s) {
		b.f.add(FaultBadName, "%s is a name of letters, digits and underscores", at)
		return ""
	}
	return m.v.s
}

// tested reads the field of an atom: a name of the record's field, or $request.f, $actor.f, $record.f (of a record in hand) or $input.x.
func (b *builder) tested(m member) string {
	if m.v.k == kStr && strings.HasPrefix(m.v.s, "$") {
		slot, f, _ := strings.Cut(m.v.s[1:], ".")
		if (slot == "request" || slot == actorSlot || slot == RecordSlot || slot == InputSlot || slot == "old" || slot == "new") && ident(f) {
			return m.v.s
		}
		b.f.addAt("field", FaultBadName, "a field is a name of the record, $request.f, $actor.f, $record.f, $old.f, $new.f or $input.x")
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

// group builds an all, an any or an exists; h is its member and depth the groups above it.
func (b *builder) group(h member, depth int) Node {
	b.f.push(h.name)
	defer b.f.pop()
	depth++
	if depth > model.MaxScopeDepth {
		b.f.add(FaultTooDeep, "groups nest deeper than %d levels", model.MaxScopeDepth)
		return Node{}
	}
	n := Node{Atom: Atom{Op: model.Cmp(h.name)}}
	list := h.v
	if h.name == "exists" {
		if b.exists++; b.exists > model.MaxScopeExists {
			b.f.add(FaultTooManyExists, "a condition has more than %d exists", model.MaxScopeExists)
			return Node{}
		}
		if h.v.k != kObj {
			b.f.add(FaultWrongType, "exists is an object, not %s", h.v.k)
			return n
		}
		var where *member
		for i, m := range h.v.mem {
			switch m.name {
			case "resource":
				n.Resource = b.name(m, "resource")
			case "field":
				n.Field = b.name(m, "field")
			case "where":
				where = &h.v.mem[i]
			default:
				b.f.addAt(m.name, FaultUnknownKey, "the member %q is not part of an exists", cut(m.name, maxTokenLen))
			}
		}
		if n.Resource == "" {
			b.f.add(FaultMissingField, "an exists has a resource, and a field when it joins on the record's id")
		}
		if where == nil {
			return n
		}
		b.f.push("where")
		defer b.f.pop()
		list = where.v
	}
	if list.k != kArr {
		b.f.add(FaultWrongType, "%s is a list, not %s", h.name, list.k)
		return n
	}
	if len(list.arr) == 0 {
		b.f.add(FaultEmptyGroup, "%s has at least one condition", h.name)
		return n
	}
	for i, c := range list.arr {
		b.f.pushIdx(i)
		n.Subs = append(n.Subs, b.node(c, depth))
		b.f.pop()
	}
	return n
}

// atom builds an operator and its value or values from members, which are the operator's alone (a node has read its field). Every
// fault goes to the faults at the path in force, so a node and a table cell report the same codes. ok is false when it holds no atom.
func (b *builder) atom(mem []member) (a Atom, ok bool) {
	var op *member
	for i, m := range mem {
		switch {
		case isOpName(m.name):
			if op != nil {
				b.f.add(FaultTwoOperators, "an atom has one operator, not %d", countOps(mem))
				return Atom{}, false
			}
			op = &mem[i]
		case isNot(m.name):
			b.f.addAt(m.name, FaultNotRefused, "there is no not: a condition says what is allowed, never what is not")
		default:
			b.f.addAt(m.name, FaultUnknownKey, "the member %q is not an operator", cut(m.name, maxTokenLen))
		}
	}
	if op == nil {
		b.f.add(FaultMissingOp, "an atom has one of %s", opNames)
		return Atom{}, false
	}
	a.Op = model.Cmp(op.name)
	b.f.push(op.name)
	defer b.f.pop()
	if !isList(a.Op) {
		if op.v.k == kNull && (a.Op == model.Eq || a.Op == model.Ne) {
			a.Vals = []Value{{Kind: Nil}}
		} else {
			a.Vals = []Value{b.value(op.v)}
		}
		return a, true
	}
	if op.v.k != kArr {
		b.f.add(FaultWrongType, "%s takes a list, not %s", a.Op, op.v.k)
		return a, true
	}
	switch n := len(op.v.arr); {
	case n == 0:
		b.f.add(FaultEmptyList, "an %s has 1 to %d values", a.Op, model.MaxIn)
	case n > model.MaxIn:
		b.f.add(FaultListTooLong, "an %s has 1 to %d values, not %d", a.Op, model.MaxIn, n)
	default:
		for i, v := range op.v.arr {
			b.f.pushIdx(i)
			a.Vals = append(a.Vals, b.value(v))
			b.f.pop()
		}
	}
	return a, true
}

func countOps(mem []member) (n int) {
	for _, m := range mem {
		if isOpName(m.name) {
			n++
		}
	}
	return n
}

// value reads one value at the current path: a literal, {"ref": ...} or {"now": ...}.
func (b *builder) value(v jv) Value {
	switch v.k {
	case kStr:
		if strings.ContainsRune(v.s, 0) {
			b.f.add(FaultForbidden, "a string has no NUL character")
		}
		return Value{Kind: Literal, Text: v.s, Str: true}
	case kNum:
		return Value{Kind: Literal, Text: v.s}
	case kBool:
		return Value{Kind: Literal, IsBool: true, Bool: v.b}
	case kObj:
		if len(v.mem) == 1 && v.mem[0].name == "ref" {
			return b.ref(v.mem[0].v)
		}
		if len(v.mem) == 1 && v.mem[0].name == "now" {
			return b.now(v.mem[0].v)
		}
		if len(v.mem) == 1 {
			switch name := model.ExprOp(v.mem[0].name); {
			case name == model.ExprAdd || name == model.ExprSub || name == model.ExprMul || name == model.ExprDiv:
				return b.arith(v.mem[0])
			case slices.Contains(model.Aggs, model.Agg(name)):
				return b.aggregate(v.mem[0])
			}
		}
		b.f.add(FaultNotScalar, `an object is a value only as {"ref": "$slot.field"}, {"now": "-72h"} or {"+": [a, b]} (-, *, /)`)
	default:
		b.f.add(FaultNotScalar, "a value is a string, a number, a boolean, a ref or a now, not %s", v.k)
	}
	return Value{}
}

// operand is a value where null stands for itself: of an arithmetic, and of an input.
func (b *builder) operand(v jv) Value {
	if v.k == kNull {
		return Value{Kind: Nil}
	}
	return b.value(v)
}

// arith reads {"+": [a, b]} and its like.
func (b *builder) arith(m member) Value {
	b.f.push(m.name)
	defer b.f.pop()
	if !b.count() {
		return Value{}
	}
	if m.v.k != kArr || len(m.v.arr) != 2 {
		b.f.add(FaultWrongType, "%s takes a list of two values", m.name)
		return Value{}
	}
	out := Value{Kind: Arith, Fn: m.name}
	for i, a := range m.v.arr {
		b.f.pushIdx(i)
		out.Args = append(out.Args, b.operand(a))
		b.f.pop()
	}
	return out
}

// aggregate reads {"count": {"resource": r, "where": cond}} and, with a field, the other aggregates.
func (b *builder) aggregate(m member) Value {
	b.f.push(m.name)
	defer b.f.pop()
	if !b.input {
		b.f.add(FaultNotScalar, "an aggregate is a value of an input only")
		return Value{}
	}
	if !b.count() {
		return Value{}
	}
	if m.v.k != kObj {
		b.f.add(FaultWrongType, "%s is an object, not %s", m.name, m.v.k)
		return Value{}
	}
	out := Value{Kind: Aggregate, Fn: m.name}
	count := model.Agg(m.name) == model.AggCount
	for i, x := range m.v.mem {
		switch {
		case x.name == "resource":
			out.Resource = b.name(x, "resource")
		case x.name == "field" && !count:
			out.Field = b.name(x, "field")
		case x.name == "where":
			b.f.push("where")
			b.input = false // a where is a condition: no aggregate in it
			w := b.node(m.v.mem[i].v, 0)
			b.input = true
			b.f.pop()
			out.Where = &w
		default:
			b.f.addAt(x.name, FaultUnknownKey, "the member %q is not part of a %s", cut(x.name, maxTokenLen), m.name)
		}
	}
	if out.Resource == "" || !count && out.Field == "" {
		b.f.add(FaultMissingField, "an aggregate has a resource, and a field unless it is a count")
	}
	return out
}

// ref reads the string of a {"ref": ...}: $slot.field, or $steps.name.field: a whole value, no deeper path.
func (b *builder) ref(v jv) Value {
	b.f.push("ref")
	defer b.f.pop()
	if v.k != kStr {
		b.f.add(FaultWrongType, "a ref is a string, not %s", v.k)
		return Value{}
	}
	parts := strings.Split(strings.TrimPrefix(v.s, "$"), ".")
	out := Value{Kind: Ref}
	ok := strings.HasPrefix(v.s, "$") && len(v.s) <= MaxStringLen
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
func (b *builder) now(v jv) Value {
	b.f.push("now")
	defer b.f.pop()
	if v.k != kStr {
		b.f.add(FaultWrongType, "a now is a string, not %s", v.k)
		return Value{}
	}
	d, code, detail := ParseDuration(v.s)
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
	case Arith:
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
	if !isList(a.Op) {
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
	case model.Exists:
		b.WriteString(`{"exists":{"resource":` + quote(n.Resource))
		if n.Field != "" { // no field: the exists joins on nothing
			b.WriteString(`,"field":` + quote(n.Field))
		}
		if len(n.Subs) > 0 {
			b.WriteString(`,"where":`)
			n.appendList(b)
		}
		b.WriteString(`}}`)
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
