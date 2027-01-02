// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Expressions, named inputs and aggregates: a value that is computed, and the atoms that read one.
// Law: Cond3.compileE_faithful

package condition

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// InputSlot is the name a reference or a field gives to an input ("$input.approvals").
const InputSlot = "input"

// Input is a named value computed for the record judged. It reads the inputs before it; one declared after it cannot be computed.
type Input struct {
	Name  string
	Value Value
}

// MarshalJSON writes {"name": ..., "value": ...}, and an input the caller gives (a NULL of a kind) {"name": ..., "type": kind}.
func (in Input) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	if in.Value.Kind == Nil && in.Value.Typ != "" {
		b.WriteString(`{"name":` + quote(in.Name) + `,"type":` + quote(in.Value.Typ) + `}`)
		return b.Bytes(), nil
	}
	b.WriteString(`{"name":` + quote(in.Name) + `,"value":`)
	in.Value.appendJSON(&b)
	b.WriteByte('}')
	return b.Bytes(), nil
}

// ParseInputs reads the ordered list of inputs. Every fault of the document is in the error, each at its pointer.
func ParseInputs(data []byte) ([]Input, error) {
	var f faults
	doc, ok := readDoc(data, &f)
	if !ok {
		return nil, f.err()
	}
	if doc.Kind != ArrayValue {
		f.add(FaultWrongType, "inputs are a list, not %s", doc.Kind)
		return nil, f.err()
	}
	b := builder{f: &f, input: true}
	var out []Input
	seen := make(map[string]bool, len(doc.Elems))
	for i, x := range doc.Elems {
		f.pushIdx(i)
		in := b.inputOf(x)
		if in.Name != "" && seen[in.Name] {
			f.addAt("name", FaultDuplicateKey, "the input %q is declared twice", in.Name)
		}
		seen[in.Name] = true
		out = append(out, in)
		f.pop()
	}
	return out, f.err()
}

// ParseValue reads one value alone, as a value of a flow's step or an output of a value table writes it: a literal, a ref, a now, an
// arithmetic, a function or the size of a set. A read of records (an aggregate, values, a path) is the value of an input only. Every fault
// of the document is in the error, each at its pointer.
func ParseValue(data []byte) (Value, error) {
	var f faults
	doc, ok := readDoc(data, &f)
	if !ok {
		return Value{}, f.err()
	}
	v := (&builder{f: &f}).value(doc)
	return v, f.err()
}

// Bind computes v in env as the value of an input is computed: the inputs of env read, every now at env.At. It answers the expression and
// the kind of what it computes ("" for NULL): a constant (its Value nil for NULL), model.ExprFail for a value that cannot be computed, or,
// when v reads an input that reads records, an expression a Store computes. A fault is the error.
func (v Value) Bind(env Env) (*model.Expr, string, error) {
	if env.At.IsZero() {
		return nil, "", errors.New("condition: the environment has no instant")
	}
	w := walker{slots: env.Slots, at: env.At, worst: env.Worst, fold: env.Fold}
	w.define(env.Inputs)
	o, _ := w.expr(v, Field{})
	if err := w.f.err(); err != nil {
		return nil, "", err
	}
	if o.e == nil { //mutant:equivalent drop-cond every read that gives no expression records a fault: a guard against a nil, never met
		o.e = &failed
	}
	return o.e, o.kind, nil
}

// Check is the kind v computes against the slots decl declares and the inputs, as Check reads a condition; the error is every fault.
func (v Value) Check(decl map[string][]Field, inputs ...Input) (string, error) {
	w := checking(decl)
	w.define(inputs)
	o, _ := w.expr(v, Field{})
	return o.kind, w.f.err()
}

func (b *builder) inputOf(v JSON) (in Input) {
	if v.Kind != ObjectValue {
		b.f.add(FaultWrongType, "an input is an object, not %s", v.Kind)
		return in
	}
	named, valued, typed := false, false, false
	for _, m := range v.Members {
		switch m.Name {
		case "name":
			in.Name, named = b.name(m, "name"), true
		case "value":
			b.f.push("value")
			in.Value, valued = b.operand(m.Value), true
			b.f.pop()
		case "type": // a value the caller gives when the table is computed: a NULL of that kind until then
			in.Value, typed = Value{Kind: Nil, Typ: b.name(m, "type")}, true
			if in.Value.Typ != "" && !knownKind(in.Value.Typ) {
				b.f.addAt("type", FaultWrongType, "%q is no kind of a value", in.Value.Typ)
			}
		default:
			b.f.addAt(m.Name, FaultUnknownKey, "the member %q is not part of an input", cut(m.Name, maxTokenLen))
		}
	}
	if !named || valued == typed {
		b.f.add(FaultMissingField, "an input has a name and one of a value and a type")
	}
	return in
}

// operand is a value as bound: its expression and the kind of what it computes ("" for NULL and for one that cannot be computed);
// of a list, the kind of its members.
type operand struct {
	e     *model.Expr
	kind  string
	list  bool
	items []*model.Expr // of a list of literals (never nil for one, even empty): its members, which an in compares as constants
	wrote bool          // of a list: its members are who wrote records
}

var (
	decimalKind = model.Types[model.Decimal].Name
	intKind     = model.Types[model.Int].Name
	timeKind    = model.Types[model.Time].Name
)

func numeric(kind string) bool { return kind == intKind || kind == decimalKind }

// fits says values of the two kinds compare: one kind, two numbers, or one side with no kind.
func fits(a, b string) bool { return a == "" || b == "" || a == b || numeric(a) && numeric(b) }

// numberField is what a literal is read as where a number is computed: no scale of a field bounds it.
func numberField(name string) Field {
	return Field{Name: name, Kind: decimalKind, Scale: model.MaxDecimalDigits}
}

// constant is the expression of a value in the Record form of kind, nil for NULL.
func constant(kind string, v any) *model.Expr {
	t := typeOfKind[kind]
	if numeric(kind) {
		t = model.Decimal
		if n, ok := v.(json.Number); ok {
			v = n.String()
		}
	}
	return &model.Expr{Op: model.ExprLit, Type: t, Value: v}
}

var failed = model.Expr{Op: model.ExprFail}

// define reads the inputs, in order.
func (w *walker) define(inputs []Input) {
	w.declared, w.bound = map[string]bool{}, map[string]operand{}
	for _, in := range inputs {
		w.declared[in.Name] = true
	}
	w.f.push("inputs")
	defer w.f.pop()
	for i, in := range inputs {
		w.f.pushIdx(i)
		w.f.push("value")
		w.inInput = true
		var o operand
		var ok bool
		switch in.Value.Kind { // a list is the value of an input itself, never a part of another value
		case Items:
			o, ok = w.items(in.Name, in.Value)
		case Values:
			o, ok = w.valuesList(in.Value)
		case Path:
			o, ok = w.path(in.Value)
		default:
			o, ok = w.expr(in.Value, Field{})
		}
		w.inInput = false
		if !ok {
			o = operand{e: &failed} // the fault is recorded
		}
		w.bound[in.Name] = o
		w.f.pop()
		w.f.pop()
	}
}

// items is the list of an Items value, the value of the input name: its members read as literals of the kind Typ names (else by their form),
// which are one kind. A member that is not of its kind is refused naming the input.
func (w *walker) items(name string, v Value) (operand, bool) {
	o, ok := operand{kind: v.Typ, list: true, items: []*model.Expr{}, wrote: wrote(v.Field)}, true
	for i, m := range v.Args {
		w.f.pushIdx(i)
		x, read := w.expr(m, Field{Name: "$" + InputSlot + "." + name})
		if read && !fits(o.kind, x.kind) {
			w.f.add(FaultKindMismatch, "a list holds one kind, not a %s and a %s", o.kind, x.kind)
			read = false
		}
		w.f.pop()
		ok = ok && read
		o.kind, o.items = cmp.Or(o.kind, x.kind), append(o.items, x.e)
	}
	return o, ok
}

// InputKinds is the kind each of inputs computes, read against the slots decl declares as Check reads them: the name of the kind, "[]"
// before the kind of the members of a list, "" for a NULL. err is the faults of the inputs (a literal that is not a value of its kind).
func InputKinds(decl map[string][]Field, inputs []Input) (map[string]string, error) {
	w := checking(decl)
	w.define(inputs)
	kinds := make(map[string]string, len(w.bound))
	for name, o := range w.bound {
		kinds[name] = o.kind
		if o.list {
			kinds[name] = "[]" + o.kind
		}
	}
	return kinds, w.f.err()
}

func (w *walker) isInput(slot string) bool {
	_, flow := w.slots[InputSlot]
	return slot == InputSlot && !flow
}

// recordOuter says $record is the record judged, read when it is judged: in an input, with no record in hand.
func (w *walker) recordOuter(slot string) bool {
	return slot == RecordSlot && w.inInput && !w.hasRecord()
}

// open says the atom reads a computed value, so it is judged as an expression.
func (w *walker) open(n Node) bool {
	if n.Op.IsSetCmp() {
		return true
	}
	if rest, ok := strings.CutPrefix(n.Field, "$"); ok {
		if slot, _, _ := strings.Cut(rest, "."); w.isInput(slot) || w.recordOuter(slot) {
			return true
		}
	}
	return slices.ContainsFunc(n.Vals, func(v Value) bool {
		return v.List || v.Kind == Arith || v.Kind == Call || v.Kind == SetVal || v.Kind == Aggregate || v.Kind == Values || v.Kind == Path || v.Kind == Ref && (w.isInput(v.Slot) || w.recordOuter(v.Slot))
	})
}

// exprAtom is atom where a side is computed. A comparison of closed sides folds to TRUE, FALSE or NULL.
func (w *walker) exprAtom(n Node, ctx string) model.Cond {
	if n.Op.IsSetCmp() {
		return w.setAtom(n, ctx)
	}
	if isList(n.Op) && len(n.Vals) == 1 && n.Vals[0].Kind == SetVal && n.Vals[0].List {
		return w.setIn(n, ctx)
	}
	var (
		fld     Field
		left    *model.Expr // nil tests the column n.Field
		members []any       // of a set on the left ($request.writers)
		ok      bool
	)
	column, set := "", false
	bound := strings.HasPrefix(n.Field, "$")
	slot, name, _ := strings.Cut(strings.TrimPrefix(n.Field, "$"), ".")
	switch {
	case !bound:
		column = n.Field
		fld, ok = w.tested(n.Field, ctx)
	case w.isInput(slot) || w.recordOuter(slot):
		var o operand
		o, ok = w.leftRef(slot, name)
		fld, left = Field{Name: n.Field, Kind: o.kind, Scale: model.MaxDecimalDigits}, o.e
	default:
		var v any
		fld, v, ok = w.left(n.Field)
		if fld.Kind, set = strings.CutPrefix(fld.Kind, "[]"); set {
			members, _ = v.([]any)
			if members == nil {
				left = &failed // a NULL set: unknown
			}
		} else if ok {
			left = constant(fld.Kind, v)
		}
	}
	isNil := len(n.Vals) == 1 && n.Vals[0].Kind == Nil
	listed := isList(n.Op) && len(n.Vals) == 1 && n.Vals[0].List // the right side is a list input, not a list of values
	if ok && (fld.Kind != "" || n.Op == has || n.Op == lacks) {
		ok = w.allows(n.Op, fld, typeOfKind[fld.Kind], set, bound, isNil, computed(n))
	}
	if !ok {
		fld = Field{} // the values are still checked, so one document reports every fault
	}
	var vals, items []*model.Expr
	// byID: who wrote a record beside ids, in one list input or beside one of them, and either way round. Nothing else of two kinds is compared, and what was
	// compared before answers as it did (old_answers_stay): who wrote it beside other texts is read as it is.
	// Law: Intersects.only_one_is_new
	byID := w.oneID(n, ctx)
	want := fld
	if byID { // each side is read as what it is
		want = Field{}
	}
	w.f.push(string(n.Op))
	for i, v := range n.Vals {
		if isList(n.Op) && !listed {
			w.f.pushIdx(i)
		}
		var o operand
		var read bool
		if listed {
			o, read = w.listRef(v)
			items, byID = o.items, wrote(n.Field) && o.kind == refKind || o.wrote && fld.Kind == refKind
		} else {
			o, read = w.expr(v, want)
		}
		if read && !byID && !fits(fld.Kind, o.kind) {
			w.f.add(FaultKindMismatch, "a %s is not compared with %q, a %s%s", o.kind, cut(fld.Name, maxTokenLen), fld.Kind,
				w.byID(wrote(n.Field) && o.kind == refKind)) // (of a reference to who wrote one, beside an id, ref says it)
			read = false
		}
		if isList(n.Op) && !listed {
			w.f.pop()
		}
		ok = ok && read
		vals = append(vals, o.e)
	}
	w.f.pop()
	switch {
	case !ok || w.check:
		return model.Cond{}
	case listed && items != nil: // $actor.via, or a list of literals an evaluate gives
		switch {
		case len(items) == 0: // in [] is FALSE and not_in [] TRUE, a NULL left too (Cond3 inVia): never the NULL of a list not computed
			return model.CondTri(tri(n.Op == model.NotIn))
		case left != nil || byID:
			return compare(column, left, n.Op, items, byID)
		}
		ids := make([]any, len(items)) // a column: the atom of a list of literals (Cond3 via_slot_agrees)
		for i, m := range items {
			ids[i] = m.Value
		}
		if n.Op == model.NotIn {
			return model.CondNotIn(column, ids...)
		}
		return model.CondIn(column, ids...)
	case listed && vals[0] == &failed:
		return model.CondTri(model.TriUnknown)
	case listed:
		return model.CondByID(column, left, n.Op, byID, vals[0])
	case isNil && n.Op == model.Eq:
		return compare(column, left, model.IsNull, nil, false)
	case isNil:
		return compare(column, left, model.NotNull, nil, false)
	case !set:
		return compare(column, left, n.Op, vals, byID)
	case members == nil:
		return model.CondTri(model.TriUnknown)
	}
	// has is the OR of the equalities with the members, lacks the AND of the inequalities
	each, node := model.Eq, model.Any
	if n.Op == lacks {
		each, node = model.Ne, model.All
	}
	subs := make([]model.Cond, len(members))
	for i, x := range members {
		subs[i] = compare("", constant(fld.Kind, x), each, vals, false)
	}
	return model.Fold(node, subs...)
}

// compare is the condition left op vals (left nil: the column), folded when nothing of a record is needed; byID as of a [model.Where].
func compare(column string, left *model.Expr, op model.Cmp, vals []*model.Expr, byID bool) model.Cond {
	args := make([]any, len(vals))
	closed, t := left != nil && settled(left), model.String
	for _, e := range append([]*model.Expr{left}, vals...) {
		if e != nil && e.Op == model.ExprLit && e.Value != nil {
			t = e.Type
		}
	}
	for i, v := range vals {
		args[i], closed = v, closed && settled(v)
	}
	one := !isList(op) && len(vals) == 1
	if closed {
		w := model.Where{Left: left, Type: t, Cmp: op, ByID: byID}
		if isList(op) {
			w.Value = args
		} else if one {
			w.Value = args[0]
		}
		v, _ := model.Eval(nil, w, nil) // closed sides read no transaction and no record
		return model.CondTri(v)
	}
	if one && vals[0].Closed() && (vals[0].Op == model.ExprFail || vals[0].Value == nil) {
		return model.CondTri(model.TriUnknown) // whatever the other side holds
	}
	return model.CondByID(column, left, op, byID, args...)
}

// isVia says v is {"ref": "$actor.via"}, the one list an in reads that is no input.
func isVia(v Value) bool { return v.Kind == Ref && v.Slot == actorSlot && v.Field == "via" }

// viaList is $actor.via as the list of an in or a not_in (Cond3 inVia): the ids of the agents the request came through, as constants.
// It is never NULL: [] when the request came through none and when there is no actor (has and lacks read the same field as a set, NULL
// with no actor). The count at save (Env.Worst) binds it as one member: [] folds the atom to a constant, which keeps fewer nodes.
func (w *walker) viaList() []*model.Expr {
	var ids []string
	switch x := w.slots[actorSlot].Rec["via"].(type) {
	case []string:
		ids = x
	case []any:
		for _, v := range x {
			s, _ := v.(string)
			ids = append(ids, s)
		}
	}
	if w.worst {
		ids = []string{noRecordID}
	}
	out := make([]*model.Expr, len(ids))
	for i, id := range ids {
		out[i] = constant(model.Types[model.String].Name, id)
	}
	return out
}

// listRef reads the right side of an in that is {"ref": "$input.x"}: a list input, or one that cannot be computed (declared later,
// or refused); or {"ref": "$actor.via"}, a list of strings.
func (w *walker) listRef(v Value) (operand, bool) {
	var o operand
	if _, declared := w.slots[actorSlot]; declared && isVia(v) {
		return operand{kind: model.Types[model.String].Name, list: true, items: w.viaList()}, true
	}
	if w.isInput(v.Slot) {
		var ok bool
		if o, ok = w.exprRef(v, Field{}); !ok {
			return o, false
		}
		if o.list || o.e == &failed && o.kind == "" {
			return o, true
		}
	}
	w.f.push("ref")
	defer w.f.pop()
	w.f.add(FaultNotScalar, "%q is not a list input nor $actor.via", cut(v.RefText(), maxTokenLen))
	return o, false
}

// expr reads one value that is not a list; want is the field it is compared with, a zero Field when nothing says its kind. ok is
// false when a fault was recorded.
func (w *walker) expr(v Value, want Field) (operand, bool) {
	o, ok := w.computed(v, want)
	if ok && o.list {
		w.f.push("ref")
		defer w.f.pop()
		w.f.add(FaultNotScalar, "a list is read by in, not_in and the from of a path only")
		return operand{}, false
	}
	return o, ok
}

// computed is expr where a ref to a list input is read too: the from of a path.
func (w *walker) computed(v Value, want Field) (operand, bool) {
	switch v.Kind {
	case Values, Path, Items:
		w.f.add(FaultNotScalar, "a list is the value of an input, never a part of another value")
		return operand{}, false
	case Nil: // of a kind when it stands for a value the caller gives (Typ): a NULL fits any comparison
		return operand{e: constant(v.Typ, nil), kind: v.Typ}, true
	case Arith:
		return w.arith(v)
	case Call:
		return w.call(v)
	case Aggregate:
		return w.aggregate(v)
	case SetVal:
		return w.sizeOf(v)
	case Ref:
		return w.exprRef(v, want)
	case Now:
		if want.Kind == "" {
			want = Field{Name: want.Name, Kind: timeKind}
		}
		if !w.timeField(want, true) {
			return operand{}, false
		}
		return operand{e: constant(timeKind, model.TimeText(w.at.Add(v.Dur).UTC())), kind: timeKind}, true
	}
	switch {
	case want.Kind == "" && v.Typ != "" && !numeric(v.Typ): // a value an evaluate gives, of the kind the table declares
		want = Field{Name: want.Name, Kind: v.Typ, Scale: model.MaxDecimalDigits}
	case want.Kind == intKind:
		want = numberField(want.Name)
	case want.Kind != "":
	case v.IsBool:
		want.Kind = model.Types[model.Bool].Name
	case v.Str:
		want.Kind = model.Types[model.String].Name
	default:
		want = numberField(want.Name)
	}
	x, _, ok := w.value(v, want)
	return operand{e: constant(want.Kind, x), kind: want.Kind}, ok
}

// leftRef reads an input, or a field of the record judged, that stands on the left of an atom: the text of "field" there, with no member "ref" to point to.
func (w *walker) leftRef(slot, name string) (operand, bool) {
	w.f.push("field")
	defer w.f.pop()
	before := len(w.f.list)
	o, ok := w.expr(Value{Kind: Ref, Slot: slot, Field: name}, Field{})
	for i := range w.f.list[before:] {
		fault := &w.f.list[before+i]
		fault.Field = strings.TrimSuffix(fault.Field, "/ref")
	}
	return o, ok
}

func (w *walker) exprRef(v Value, want Field) (operand, bool) {
	if w.isInput(v.Slot) {
		if o, ok := w.bound[v.Field]; ok {
			return o, true
		}
		if w.declared[v.Field] {
			return operand{e: &failed}, true // declared later
		}
		w.f.push("ref")
		defer w.f.pop()
		w.f.add(FaultUnknownPath, "%q is not an input", cut(v.Field, maxTokenLen))
		return operand{}, false
	}
	outer, key := w.recordOuter(v.Slot), v.Slot
	if outer {
		key = Subject
	} else if v.Slot == "steps" {
		key = "steps." + v.Step
	}
	// an actor id or another value compared with a field is read as that field's kind, with the checks of any reference
	if !outer && want.Kind != "" && !numeric(want.Kind) {
		x, _, ok := w.ref(v, want, typeOfKind[want.Kind], true)
		return operand{e: constant(want.Kind, x), kind: want.Kind}, ok
	}
	s := w.slots[key]
	rf, found := s.field(key, v.Field)
	if _, declared := w.slots[key]; !declared || !found {
		if !outer {
			w.ref(v, Field{}, 0, false) // records the fault
			return operand{}, false
		}
		found = false
	}
	if found && v.Slot == "steps" && rf.Kind == "" && !rf.Secret {
		return operand{e: constant("", nil)}, true
	}
	t := typeOfKind[rf.Kind]
	if found && (!knownKind(rf.Kind) || t == model.JSON || t == model.File || outer && rf.Secret) {
		w.f.push("ref")
		defer w.f.pop()
		if rf.Secret {
			w.f.add(FaultSecretField, "%q of the record is Secret: no condition reads it", cut(v.Field, maxTokenLen))
		} else {
			w.f.add(FaultKindMismatch, "no expression reads %q, a %s", cut(v.Field, maxTokenLen), cut(rf.Kind, maxTokenLen))
		}
		return operand{}, false
	}
	if !outer {
		x, _, ok := w.ref(v, rf, t, true)
		return operand{e: constant(rf.Kind, x), kind: rf.Kind}, ok
	}
	if !found {
		w.f.push("ref")
		defer w.f.pop()
		w.f.add(FaultUnknownPath, "%q is not a field of the record judged", cut(v.Field, maxTokenLen))
		return operand{}, false
	}
	return operand{e: &model.Expr{Op: model.ExprOuter, Type: t, Field: v.Field}, kind: rf.Kind}, true
}

func (w *walker) arith(v Value) (operand, bool) {
	w.f.push(v.Fn)
	defer w.f.pop()
	if len(v.Args) != 2 {
		w.f.add(FaultWrongType, "%s takes two values", v.Fn)
		return operand{}, false
	}
	var args []*model.Expr
	ok := true
	for i, a := range v.Args {
		w.f.pushIdx(i)
		o, read := w.expr(a, numberField(v.Fn))
		if read && !fits(decimalKind, o.kind) {
			w.f.add(FaultKindMismatch, "%s computes with numbers, not a %s", v.Fn, o.kind)
			read = false
		}
		w.f.pop()
		ok = ok && read
		args = append(args, o.e)
	}
	if !ok {
		return operand{}, false
	}
	op, a, b := model.ExprOp(v.Fn), args[0], args[1]
	if !a.Closed() || !b.Closed() {
		return operand{e: &model.Expr{Op: op, Type: model.Decimal, Args: args}, kind: decimalKind}, true
	}
	if a.Op == model.ExprLit && b.Op == model.ExprLit {
		if x, computed := model.Arith(op, a.Value, b.Value); computed {
			return operand{e: constant(decimalKind, x), kind: decimalKind}, true
		}
	}
	return operand{e: &failed, kind: decimalKind}, true
}

// aggregate is the expression of an aggregate: in its where a plain name is a field of the resource, and $record the record judged.
func (w *walker) aggregate(v Value) (operand, bool) {
	w.f.push(v.Fn)
	defer w.f.pop()
	slot, g := ResourceSlot(v.Resource), model.Agg(v.Fn)
	s, declared := w.slots[slot]
	f, found := find(s.Fields, v.Field)
	switch {
	case !w.inInput || w.inAgg:
		w.f.add(FaultNotScalar, "an aggregate is a value of an input only")
	case !declared:
		w.f.add(FaultUnknownPath, "the resource %q is not declared", cut(v.Resource, maxTokenLen))
	case g != model.AggCount && !found:
		w.f.add(FaultUnknownPath, "%q is not a field of %s", cut(v.Field, maxTokenLen), cut(v.Resource, maxTokenLen))
	case g != model.AggCount && f.Secret:
		w.f.add(FaultSecretField, "%q is Secret: no condition reads it", cut(v.Field, maxTokenLen))
	case g != model.AggCount && !numeric(f.Kind):
		w.f.add(FaultKindMismatch, "the %s of %q, a %s: only numbers are aggregated", g, cut(v.Field, maxTokenLen), cut(f.Kind, maxTokenLen))
	default:
		e := &model.Expr{Op: model.ExprAgg, Type: model.Decimal, Agg: g, Field: v.Field, Resource: v.Resource, Conds: []model.Cond{w.where(v.Where, slot)}}
		return operand{e: e, kind: decimalKind}, true
	}
	return operand{}, false
}

// where judges the where of an aggregate or of values, whose plain names are the fields of slot; nil is every record.
func (w *walker) where(n *Node, slot string) model.Cond {
	if n == nil {
		return model.CondAll()
	}
	w.inAgg, w.rowSlot = true, slot
	w.f.push("where")
	c := w.node(*n, slot)
	w.f.pop()
	w.inAgg, w.rowSlot = false, ""
	return c
}

// valuesList is the list of {"values": ...}: the field of the records of the resource the where keeps.
func (w *walker) valuesList(v Value) (operand, bool) {
	w.f.push(v.Fn)
	defer w.f.pop()
	slot := ResourceSlot(v.Resource)
	s, declared := w.slots[slot]
	f, found := find(s.Fields, v.Field)
	t := typeOfKind[f.Kind]
	switch {
	case !declared:
		w.f.add(FaultUnknownPath, "the resource %q is not declared", cut(v.Resource, maxTokenLen))
	case !found:
		w.f.add(FaultUnknownPath, "%q is not a field of %s", cut(v.Field, maxTokenLen), cut(v.Resource, maxTokenLen))
	case f.Secret:
		w.f.add(FaultSecretField, "%q is Secret: no condition reads it", cut(v.Field, maxTokenLen))
	case !knownKind(f.Kind) || t == model.JSON || t == model.File:
		w.f.add(FaultKindMismatch, "no list holds %q, a %s", cut(v.Field, maxTokenLen), cut(f.Kind, maxTokenLen))
	default:
		e := &model.Expr{Op: model.ExprValues, Type: t, Field: v.Field, Resource: v.Resource, Conds: []model.Cond{w.where(v.Where, slot)}}
		return operand{e: e, kind: f.Kind, list: true, wrote: wrote(v.Field)}, true
	}
	return operand{}, false
}

// path is the list of {"path": ...}: from and its ancestors along a self edge of the resource, or through the rows of a join resource.
func (w *walker) path(v Value) (operand, bool) {
	w.f.push(v.Fn)
	defer w.f.pop()
	s, declared := w.slots[ResourceSlot(v.Resource)]
	if !declared {
		w.f.add(FaultUnknownPath, "the resource %q is not declared", cut(v.Resource, maxTokenLen))
		return operand{}, false
	}
	// target is the resource the edge of the resource, named by the member at, points to; "" for a fault
	target := func(at, name string) string {
		w.f.push(at)
		defer w.f.pop()
		switch f, found := find(s.Fields, name); {
		case !found:
			w.f.add(FaultUnknownPath, "%q is not a field of %s", cut(name, maxTokenLen), cut(v.Resource, maxTokenLen))
		case f.Secret:
			w.f.add(FaultSecretField, "%q is Secret: no condition reads it", cut(name, maxTokenLen))
		case f.Target == "":
			w.f.add(FaultKindMismatch, "%q is not an edge", cut(name, maxTokenLen))
		default:
			return f.Target
		}
		return ""
	}
	edge := target("edge", v.Field)
	ok := edge != ""
	if v.Down && v.Key != "" {
		w.f.addAt("down", FaultKindMismatch, "down walks a self edge: a path with a key cannot go down")
		ok = false
	}
	if v.Key != "" {
		key := target("key", v.Key)
		if ok = ok && key != ""; ok && key != edge {
			w.f.addAt("key", FaultKindMismatch, "the key and the edge of a path point to one resource, not %s and %s", key, edge)
			ok = false
		}
	} else if ok && edge != v.Resource {
		w.f.addAt("edge", FaultKindMismatch, "with no key the edge points to its own resource, not %s", edge)
		ok = false
	}
	if len(v.Args) != 1 {
		w.f.add(FaultMissingField, "a path has a from")
		return operand{}, false
	}
	w.f.push("from")
	defer w.f.pop()
	id := Field{Name: "from", Kind: model.Types[model.Ref].Name} // every id has this kind
	from, read := w.computed(v.Args[0], id)
	if read && !fits(id.Kind, from.kind) {
		w.f.add(FaultKindMismatch, "a path starts from ids, not a %s", from.kind)
		read = false
	}
	if !ok || !read {
		return operand{}, false
	}
	e := &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: v.Resource, Key: v.Key, Down: v.Down, Field: v.Field, Args: []*model.Expr{from.e}}
	return operand{e: e, kind: id.Kind, list: true}, true
}
