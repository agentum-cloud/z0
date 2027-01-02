// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The codes of the checks and of the binder, after the parse codes. None of their details holds a value of a record.
const (
	FaultUnknownPath   = "unknown_path"   // a field, slot, step or resource the declaration does not have
	FaultKindMismatch  = "kind_mismatch"  // a value of another kind than the field it is compared with, or a comparison the field does not take
	FaultSecretField   = "secret_field"   // a Secret field, tested or referenced
	FaultBadValue      = "bad_value"      // a text that is no value of the Enum field it is compared with
	FaultScaleExceeded = "scale_exceeded" // a decimal with more fraction digits than the field's scale
	FaultUnindexedRead = "unindexed_read" // a read no index narrows, of a table's input, a flow's list or a flow's date (the caller's to find)
)

// The slots a condition's references and tested fields are read from. A slot is a name: "trigger", "actor", "input", "request", and
// "steps.<name>" for a step. Subject is the slot of the record the atoms test (a flow's trigger, the resource of a scope); no reference
// reads it. A bind whose Subject has a Rec holds the record in hand, which the slot record declares: an atom's field f is read as
// $record.f, a constant. The fields of the resource of an aggregate are the slot ResourceSlot(resource).
const Subject = "subject"

// actorSlot is the slot of the principal ("$actor.id"), and noRecordID the nil UUID, the id of no record.
const (
	actorSlot  = "actor"
	noRecordID = "00000000-0000-0000-0000-000000000000"
)

// RecordSlot is the name a reference gives to the record judged ("$record.team_id") in the where of an aggregate. A bind that declares the
// slot reads the value from it; one that does not gets the correlated expression.
const RecordSlot = "record"

// ResourceSlot is the slot that declares the fields of the resource an aggregate asks.
func ResourceSlot(resource string) string { return "resource." + resource }

// Field is what the checks need of a field: its name, the name of its kind as the API gives it, whether it is Secret or an Enum,
// the digits after the point of a Decimal, and the resource an edge names (which a path walks).
type Field struct {
	Name, Kind string
	Secret     bool
	Enum       bool
	Values     []string // the values of an Enum field, when the caller knows them
	Scale      int
	Target     string
	text       bool // the argument of a function of a text: an Email is read as its text (takes)
}

// takes says a value of kind is read where f is wanted: it fits f's kind, or f is the text of a function and kind an Email.
func (f Field) takes(kind string) bool { return fits(f.Kind, kind) || f.text && kind == emailKind }

// Slot is one slot given to Bind: the fields declared now, and the record of the run (nil when only declared). A step that did not run
// has Skipped, or no slot at all: a reference to it is undetermined, a NULL.
type Slot struct {
	Fields  []Field
	Rec     map[string]any
	Skipped bool
}

// Env is the environment of one judgement: At is its one instant.
type Env struct {
	At    time.Time
	Slots map[string]Slot
	// Inputs are the named values "$input.x" reads, in order; a declared slot "input" (a flow's) is read instead.
	Inputs []Input
	// Worst keeps an all or an any whose members are NULLs only as a group, where a bind folds it to one NULL: a fact left NULL by a count
	// at save is an open atom of some request, so the save's tree is never smaller than a request's. Only the save's count sets it.
	Worst bool
	// Fold is the app's text fold, which the function fold runs; nil is model.DefaultFold.
	Fold model.TextFold
}

var typeOfKind = func() map[string]model.Type {
	m := map[string]model.Type{}
	for t, i := range model.Types {
		m[i.Name] = t
	}
	return m
}()

func knownKind(k string) bool { _, ok := typeOfKind[k]; return ok }

// system are the columns every resource has.
func system(name string) (Field, bool) {
	switch name {
	case "id":
		return Field{Name: name, Kind: model.Types[model.Ref].Name}, true
	case "created_at", "updated_at":
		return Field{Name: name, Kind: model.Types[model.Time].Name}, true
	}
	if model.IsStamp(name) {
		return Field{Name: name, Kind: model.Types[model.String].Name}, true
	}
	return Field{}, false
}

// wrote says field, as an atom or a reference names it, is who wrote a record: created_by or updated_by, of the record tested, $record, $old or $new.
// It is a text: the id of the account, in whatever case its issuer writes it, or a name that is no id. It is read in lower case beside ids alone:
// beside another text, as `created_by in $actor.via`, it is compared as it is.
// Law: Intersects.old_answers_stay
func wrote(field string) bool {
	if rest, bound := strings.CutPrefix(field, "$"); bound {
		slot, name, _ := strings.Cut(rest, ".")
		if slot != RecordSlot && slot != "old" && slot != "new" {
			return false
		}
		field = name
	}
	return field == "created_by" || field == "updated_by"
}

// besideIDs says who wrote a record may be compared with ids here: in a row, and in the where of an aggregate or a list. Not in a flow, nor in a CHECK (an atom
// in inInput and in no where).
func (w *walker) besideIDs() bool { return w.isInput(InputSlot) && (!w.inInput || w.inAgg) }

// byID ends the refusal of a comparison of who wrote a record with the id of one, which says says it is, with the ways there are of it here.
func (w *walker) byID(says bool) string {
	if !says || !w.besideIDs() {
		return ""
	}
	return `: who wrote a record is compared with an id by eq and ne, as {"eq": {"ref": "$record.created_by"}}, and with ids by in and not_in of a list input, as {"in": {"ref": "$input.people"}}`
}

// ofRecord says slot holds a record that a row or a where reads: the one judged, as it was or as it will be.
func ofRecord(slot string) bool { return slot == RecordSlot || slot == "old" || slot == "new" }

// oneID says the atom n compares who wrote a record with one id, an edge or the id of a record, either way round. Its value is that of an in, or a not_in, of a
// list of that one.
// Law: Intersects.eq_is_in_one
func (w *walker) oneID(n Node, ctx string) bool {
	if n.Op != model.Eq && n.Op != model.Ne || len(n.Vals) != 1 || n.Vals[0].Kind != Ref || !ofRecord(n.Vals[0].Slot) || !w.besideIDs() {
		return false
	}
	slot, name := ctx, n.Field
	if rest, bound := strings.CutPrefix(n.Field, "$"); bound {
		if slot, name, _ = strings.Cut(rest, "."); !ofRecord(slot) {
			return false
		}
	}
	isID := func(slot, name string) bool {
		if slot == RecordSlot && !w.hasRecord() {
			slot = Subject
		}
		f, _ := w.slots[slot].field(slot, name)
		return f.Kind == refKind
	}
	v := n.Vals[0]
	if wrote(n.Field) {
		return isID(v.Slot, v.Field)
	}
	return wrote(v.RefText()) && isID(slot, name)
}

// A step is a projection, so even a system name must be declared.
func (s Slot) field(slot, name string) (Field, bool) {
	for _, f := range s.Fields {
		if f.Name == name {
			return f, true
		}
	}
	if strings.HasPrefix(slot, "steps.") {
		return Field{}, false
	}
	return system(name)
}

func find(fs []Field, name string) (Field, bool) {
	return (Slot{Fields: fs}).field("", name)
}

// Check says whether the condition can be judged against the declaration: every field and reference exists, a reference has the kind of
// the field it is compared with, no Secret is read or tested, and the comparison suits the field. It
// reads no record. inputs are the named values the condition may read, checked too.
func (n Node) Check(decl map[string][]Field, inputs ...Input) error {
	w := checking(decl)
	w.define(inputs)
	w.node(n, Subject)
	return w.f.err()
}

// checking is a walker that reads no record: the slots decl declares.
func checking(decl map[string][]Field) walker {
	slots := make(map[string]Slot, len(decl))
	for k, v := range decl {
		slots[k] = Slot{Fields: v}
	}
	return walker{slots: slots, check: true}
}

// Bind turns the condition into a filter of the one evaluator: every reference is read from the environment, every now is At plus its
// offset, and the result holds only constants. A NULL stays NULL, an atom on $request or $actor folds to TRUE, FALSE or NULL, and all
// and any simplify the way Kleene's logic does. It is called for every judgement and its result is never kept. A fault is an error of
// the run, never a false.
// Law: Conditions.bind_preserves
func (n Node) Bind(env Env) (model.Cond, error) {
	if env.At.IsZero() {
		return model.Cond{}, errors.New("condition: the environment has no instant")
	}
	w := walker{slots: env.Slots, at: env.At, worst: env.Worst, fold: env.Fold}
	w.define(env.Inputs)
	c := w.node(n, Subject)
	if err := w.f.err(); err != nil {
		return model.Cond{}, err
	}
	return c, nil
}

// walker is one pass over a condition, a Check (check true, no records) or a Bind.
type walker struct {
	f     faults
	slots map[string]Slot
	check bool
	worst bool // Env.Worst
	at    time.Time
	fold  model.TextFold // Env.Fold

	declared map[string]bool    // the names of the inputs
	bound    map[string]operand // the inputs read so far
	inInput  bool               // the value of an input is read: $record is the record judged
	inAgg    bool               // inside the where of an aggregate
	rowSlot  string             // inAgg: the slot of the resource the where tests, which {"ref": "$row.f"} and a bare field read
}

// RowSlot is the name a reference gives to the record a where tests ("$row.created_by"), in a set of an aggregate's where.
const RowSlot = "row"

// writersKind is the kind of the set of writers a resource that keeps them lists (model.WritersName).
var writersKind = "[]" + model.Types[model.String].Name

// node judges one node of the condition whose atoms test the fields of slot ctx.
func (w *walker) node(n Node, ctx string) model.Cond {
	switch n.Op {
	case model.Any, model.All:
		w.f.push(string(n.Op))
		subs := w.subs(n.Subs, ctx)
		w.f.pop()
		c := model.Fold(n.Op, subs...)
		if t, ok := model.ConstOf(c); w.worst && ok && t == model.TriUnknown { // NULLs and units only: the NULLs stay a group
			nulls := slices.DeleteFunc(subs, func(s model.Cond) bool { v, _ := model.ConstOf(s); return v != model.TriUnknown })
			if n.Op == model.All {
				return model.CondAll(nulls...)
			}
			return model.CondAny(nulls...)
		}
		return c
	case model.Not:
		w.f.push("not")
		defer w.f.pop()
		return model.CondNot(w.node(n.Subs[0], ctx))
	}
	if ctx == Subject && w.slots[Subject].Rec != nil && w.hasRecord() && !strings.HasPrefix(n.Field, "$") { // the record in hand: its field is $record.f, a constant
		n.Field = "$" + RecordSlot + "." + n.Field
	}
	if w.check {
		w.domain(n, ctx)
	}
	if op, ok := w.setEquality(n); ok {
		n.Op = op
	}
	if w.open(n) || w.oneID(n, ctx) {
		return w.exprAtom(n, ctx)
	}
	return w.atom(n, ctx)
}

// domain refuses a text of the atom n that is no value of the Enum field it tests, in a list and in a set too: the atom would match nothing
// without a word, and a deny row on it would never fire. A check asks it (a save, and the load of a stored
// table: one whose Enum lost the value closes its resource); a bind does not, so in a stored flow the atom matches nothing.
func (w *walker) domain(n Node, ctx string) {
	slot, field := ctx, n.Field
	if rest, bound := strings.CutPrefix(n.Field, "$"); bound {
		i := strings.LastIndex(rest, ".") // $slot.f, or $steps.<id>.<output>
		slot, field = rest[:max(i, 0)], rest[i+1:]
		if slot == RecordSlot && !w.hasRecord() {
			slot = Subject
		}
	}
	f, _ := w.slots[slot].field(slot, field)
	if len(f.Values) == 0 {
		return
	}
	var texts func(v Value)
	texts = func(v Value) {
		if v.Kind == Literal && v.Str && !slices.Contains(f.Values, v.Text) {
			w.f.add(FaultBadValue, "%q is no value of %s (%s)", cut(v.Text, maxTokenLen), cut(n.Field, maxTokenLen), strings.Join(f.Values, ", "))
		}
		if v.Kind == SetVal && v.Fn != "size" {
			for _, a := range v.Args {
				texts(a)
			}
		}
	}
	w.f.push(gram(n.Op))
	defer w.f.pop()
	for _, v := range n.Vals {
		texts(v)
	}
}

// setEquality says an eq or a ne compares two sets, and gives SetEq or SetNe: its right side is a set value (a set is no scalar), or its
// left is a set slot ($actor.via, $request.writers) and it is not the null test.
func (w *walker) setEquality(n Node) (model.Cmp, bool) {
	if (n.Op != model.Eq && n.Op != model.Ne) || len(n.Vals) != 1 || n.Vals[0].Kind == Nil {
		return "", false
	}
	set := n.Vals[0].Kind == SetVal && n.Vals[0].Fn != "size"
	if rest, bound := strings.CutPrefix(n.Field, "$"); bound && !set {
		slot, field, _ := strings.Cut(rest, ".")
		if step, out, two := strings.Cut(field, "."); slot == "steps" && two {
			slot, field = slot+"."+step, out
		}
		f, _ := w.slots[slot].field(slot, field)
		set = strings.HasPrefix(f.Kind, "[]")
	}
	if !set {
		return "", false
	}
	if n.Op == model.Eq {
		return model.SetEq, true
	}
	return model.SetNe, true
}

func (w *walker) subs(ns []Node, ctx string) []model.Cond {
	var out []model.Cond
	for i, s := range ns {
		w.f.pushIdx(i)
		out = append(out, w.node(s, ctx))
		w.f.pop()
	}
	return out
}

// atom judges the field of an atom and its values. A record's field gives a comparison, which keeps NULL as NULL; $request.f and
// $actor.f are bound as the values are, so the atom folds to TRUE, FALSE or NULL.
func (w *walker) atom(n Node, ctx string) model.Cond {
	bound := strings.HasPrefix(n.Field, "$")
	var fld Field
	var left any
	var ok bool
	if bound {
		fld, left, ok = w.left(n.Field)
	} else {
		fld, ok = w.tested(n.Field, ctx)
	}
	if !ok {
		w.values(n, Field{}) // the references are still checked, so one document reports every fault
		return model.Cond{}
	}
	elem, set := strings.CutPrefix(fld.Kind, "[]")
	t := typeOfKind[elem]
	isNil := len(n.Vals) == 1 && n.Vals[0].Kind == Nil
	if !w.allows(n.Op, fld, t, set, bound, isNil, computed(n)) {
		return model.Cond{}
	}
	if isNil {
		if bound && !w.check {
			slot := n.Field[1:strings.LastIndexByte(n.Field, '.')]
			if w.slots[slot].Skipped {
				return model.CondTri(model.TriUnknown)
			}
		}
		switch {
		case bound:
			return model.CondTri(tri((left == nil) == (n.Op == model.Eq)))
		case n.Op == model.Eq:
			return model.CondCmp(n.Field, model.IsNull, nil)
		}
		return model.CondCmp(n.Field, model.NotNull, nil)
	}
	fld.Kind = elem
	vals, null := w.values(n, fld)
	switch {
	case w.check:
		return model.Cond{}
	case n.Op == has || n.Op == lacks:
		return model.CondTri(inSet(n.Op, t, left, vals))
	case len(vals) == 0: // NULL, or a list of NULLs only: the answer is NULL whatever the field holds
		return model.CondTri(model.TriUnknown)
	case isList(n.Op) && null:
		vals = append(vals, nil)
	}
	if bound {
		w := model.Where{Field: "left", Type: t, Cmp: n.Op, Value: vals[0]}
		if isList(n.Op) {
			w.Value = vals
		}
		v, _ := model.Eval(nil, w, model.Record{"left": left}) // a comparison reads no transaction and every Op here is one: no error
		return model.CondTri(v)
	}
	switch n.Op {
	case model.In:
		return model.CondIn(n.Field, vals...)
	case model.NotIn:
		return model.CondNotIn(n.Field, vals...)
	case model.Eq:
		return model.CondEq(n.Field, vals[0])
	}
	return model.CondCmp(n.Field, n.Op, vals[0])
}

func tri(b bool) model.Tri {
	if b {
		return model.TriTrue
	}
	return model.TriFalse
}

// inSet is has or lacks of the set left, a []any or nil for NULL, and the value of vals, none for NULL: has is the Kleene OR of the
// equalities with the members (FALSE for an empty set, whatever the value), lacks is its negation.
func inSet(op model.Cmp, t model.Type, left any, vals []any) model.Tri {
	set, ok := left.([]any)
	if !ok || len(set) > 0 && len(vals) == 0 {
		return model.TriUnknown
	}
	found := slices.ContainsFunc(set, func(x any) bool { return model.Compare(t, x, vals[0]) == 0 })
	return tri(found == (op == has))
}

// left reads the field of an atom that is $slot.f: its declaration and, in a bind, its value (nil for NULL, a []any for a set).
func (w *walker) left(name string) (Field, any, bool) {
	w.f.push("field")
	defer w.f.pop()
	slot, field, _ := strings.Cut(name[1:], ".")
	if step, out, two := strings.Cut(field, "."); slot == "steps" && two { // $steps.<id>.<output>: the slot of the step
		slot, field = slot+"."+step, out
	}
	s, found := w.slots[slot]
	if !found {
		w.f.add(FaultUnknownPath, "the slot %q is not declared", slot)
		return Field{}, nil, false
	}
	fld, ok := s.field(slot, field)
	elem, set := strings.CutPrefix(fld.Kind, "[]")
	t := typeOfKind[elem]
	switch {
	case !ok:
		w.f.add(FaultUnknownPath, "%q is not a field of %q", cut(field, maxTokenLen), slot)
		return Field{}, nil, false
	case fld.Kind == writersKind && field == model.WritersName && slot != "request": // the writers of a record are read by a where of an aggregate only
		w.f.add(FaultKindMismatch, "%q of %q is read in the where of an aggregate only", cut(field, maxTokenLen), slot)
		return Field{}, nil, false
	case fld.Secret:
		w.f.add(FaultSecretField, "%q of %q is Secret: no condition reads it", cut(field, maxTokenLen), slot)
		return Field{}, nil, false
	case fld.Kind == "" && strings.HasPrefix(slot, "steps."): // a literal NULL cell
		return fld, nil, true
	case !knownKind(elem) || t == model.JSON || t == model.File:
		w.f.add(FaultKindMismatch, "no comparison reads %q, a %s field", cut(field, maxTokenLen), cut(fld.Kind, maxTokenLen))
		return Field{}, nil, false
	}
	raw := s.Rec[field]
	if w.check || raw == nil || s.Skipped { // a step that did not run: undetermined, like a NULL field
		return fld, nil, true
	}
	value := func(x any) (any, bool) {
		if s, ok := x.(string); ok && t == model.String { // a stored text, read as it is: a chain holds ViaSep, which no client write can plant (model.ChainSet)
			return s, true
		}
		text, ok := scalar(t, x)
		if !ok {
			w.f.add(FaultKindMismatch, "the value of %q is not a %s", cut(field, maxTokenLen), fld.Kind)
			return nil, false
		}
		v, _, ok := w.parse(text, fld, t)
		return v, ok
	}
	if !set {
		v, ok := value(raw)
		return fld, v, ok
	}
	var in []any
	switch x := raw.(type) {
	case []any:
		in = x
	case []string:
		for _, v := range x {
			in = append(in, v)
		}
	default:
		w.f.add(FaultKindMismatch, "the value of %q is not a %s", cut(field, maxTokenLen), fld.Kind)
		return Field{}, nil, false
	}
	out := make([]any, 0, len(in)) // never nil: an empty set is not NULL
	for _, x := range in {
		v, ok := value(x)
		if !ok {
			return Field{}, nil, false
		}
		out = append(out, v)
	}
	return fld, out, true
}

// hasRecord says whether the env declares the slot "record": a caller that holds the record in hand gives its values there, and $record.g is then
// an ordinary reference, a constant of the bind. Otherwise it is the correlated atom a store reads.
func (w *walker) hasRecord() bool { _, ok := w.slots[RecordSlot]; return ok }

// tested finds the field an atom tests in slot ctx; a Secret, or none, is a fault.
func (w *walker) tested(name, ctx string) (Field, bool) {
	w.f.push("field")
	defer w.f.pop()
	s, ok := w.slots[ctx]
	if !ok && ctx != Subject {
		w.f.add(FaultUnknownPath, "the resource of this aggregate is not declared")
		return Field{}, false
	}
	fld, ok := find(s.Fields, name)
	switch {
	case !ok:
		w.f.add(FaultUnknownPath, "%q is not a field of the record", cut(name, maxTokenLen))
	case fld.Secret:
		w.f.add(FaultSecretField, "%q is Secret: no condition tests it", cut(name, maxTokenLen))
	case !knownKind(fld.Kind):
		w.f.add(FaultKindMismatch, "%q has the kind %q, which no condition compares", cut(name, maxTokenLen), cut(fld.Kind, maxTokenLen))
	case typeOfKind[fld.Kind] == model.JSON || typeOfKind[fld.Kind] == model.File:
		w.f.add(FaultKindMismatch, "no comparison reads %q, a %s field", cut(name, maxTokenLen), fld.Kind)
	default:
		return fld, true
	}
	return Field{}, false
}

// allows says whether the operator suits the field: the one table of the catalogue. fld is a set, or bound, for a $slot.f, and isNil is
// the null of an eq or a ne, which every field takes. A list of a bound field is not a list of a Store: every kind takes it. A list of
// literals takes a plain string or an Email too (each literal is read as its normal form, see record), as an any of eq does; a list that holds a reference, a null or any computed value, or a list
// input, does not (notLiteral): such a member can be NULL, and x IN (..NULL..) is three-valued.
func (w *walker) allows(op model.Cmp, f Field, t model.Type, set, bound, isNil, notLiteral bool) bool {
	w.f.push(gram(op))
	defer w.f.pop()
	stamp := model.IsStamp(f.Name)
	base, _ := op.Base()
	switch {
	case isNil:
		return true
	case op.IsSetCmp(): // a set, or a text read as a chain of ids split by ViaSep (created_via)
		if set || f.Kind == model.Types[model.String].Name {
			return true
		}
		w.f.add(FaultKindMismatch, "%s of two sets reads a set or a text that holds a chain of ids, not %q", gram(op), cut(f.Name, maxTokenLen))
	case set != (op == has || op == lacks):
		w.f.add(FaultKindMismatch, "has and lacks read a set, and a set takes no other comparison: %q", cut(f.Name, maxTokenLen))
	case set:
		return true
	case !bound && !model.Cmps[base].Allows(t, f.Enum, stamp) && (notLiteral || t != model.String && t != model.Email):
		w.f.add(FaultKindMismatch, "in and not_in take only an id, a reference, an enum, a string, an email, created_by, updated_by, created_kind or created_via, not %q", cut(f.Name, maxTokenLen))
	case base != model.Eq && base != model.In && !model.Types[t].Ordered:
		w.f.add(FaultKindMismatch, "only an int, a time, a date and a decimal have an order, not %q", cut(f.Name, maxTokenLen))
	default:
		return true
	}
	return false
}

// values reads the values of an atom as the Record form of the field fld (a zero fld only checks the references); null says one of
// them was NULL, which is not in out.
func (w *walker) values(n Node, fld Field) (out []any, null bool) {
	w.f.push(string(n.Op))
	defer w.f.pop()
	for i, v := range n.Vals {
		if isList(n.Op) {
			w.f.pushIdx(i)
		}
		x, isNull, ok := w.value(v, fld)
		if isList(n.Op) {
			w.f.pop()
		}
		switch {
		case !ok:
		case isNull:
			null = true
		default:
			out = append(out, x)
		}
	}
	return out, null
}

// value reads one value against the field fld: a constant of the field's Record form, or isNull. ok is false when a fault was
// recorded.
func (w *walker) value(v Value, fld Field) (x any, isNull, ok bool) {
	t, typed := typeOfKind[fld.Kind]
	switch v.Kind {
	case Now:
		if !w.timeField(fld, typed) {
			return nil, false, false
		}
		return model.TimeText(w.at.Add(v.Dur).UTC()), false, true // in a check At is zero: the value is not read
	case Ref:
		return w.ref(v, fld, t, typed)
	}
	if !typed {
		return nil, false, false
	}
	return w.literal(v, fld, t)
}

func (w *walker) timeField(fld Field, typed bool) bool {
	if typed && typeOfKind[fld.Kind] == model.Time {
		return true
	}
	if typed {
		w.f.add(FaultKindMismatch, "now is an instant, and %q is a %s", cut(fld.Name, maxTokenLen), fld.Kind)
	}
	return false
}

// literal reads a JSON literal as the Record form of t.
func (w *walker) literal(v Value, fld Field, t model.Type) (any, bool, bool) {
	okKind := false
	switch {
	case v.IsBool:
		okKind = t == model.Bool
		if okKind {
			return v.Bool, false, true
		}
	case v.Str:
		okKind = t != model.Int && t != model.Bool
	default:
		okKind = t == model.Int || t == model.Decimal
	}
	if !okKind {
		w.f.add(FaultKindMismatch, "the value is not a %s, the kind of %q", fld.Kind, cut(fld.Name, maxTokenLen))
		return nil, false, false
	}
	return w.record(v.Text, fld, t)
}

// parse turns text into the Record form of t, refusing what is not a value of it.
func (w *walker) parse(text string, fld Field, t model.Type) (any, bool, bool) {
	r, ok := model.ParamValue(t, text)
	if !ok {
		w.f.add(FaultKindMismatch, "the value is not a %s, the kind of %q", fld.Kind, cut(fld.Name, maxTokenLen))
		return nil, false, false
	}
	return r, false, true
}

// record is parse for a literal an author wrote: a decimal over the scale of the field is refused.
func (w *walker) record(text string, fld Field, t model.Type) (any, bool, bool) {
	r, null, ok := w.parse(text, fld, t)
	if ok && t == model.Decimal && fraction(text) > fld.Scale {
		w.f.add(FaultScaleExceeded, "the value has more than %d digits after the point of %q", fld.Scale, cut(fld.Name, maxTokenLen))
		return nil, false, false
	}
	return r, null, ok
}

// fraction is the number of digits after the point of a decimal without its trailing zeros: 1.50 and 1.5 are one value.
func fraction(s string) int {
	_, frac, _ := strings.Cut(s, ".")
	return len(strings.TrimRight(frac, "0"))
}

// ref reads {"ref": ...}: its slot and field are declared, not Secret, of the kind of fld; and in a bind its record has the value.
func (w *walker) ref(v Value, fld Field, t model.Type, typed bool) (any, bool, bool) {
	w.f.push("ref")
	defer w.f.pop()
	key := v.Slot
	if v.Slot == RecordSlot && !w.hasRecord() {
		w.f.add(FaultBadReference, "%s.f is the value of a comparison (eq, gt, gte, lt, lte) in the where of an aggregate, and nothing else", "$"+RecordSlot)
		return nil, false, false
	}
	if v.Slot == "steps" {
		key = "steps." + v.Step
	}
	s, found := w.slots[key]
	if key == Subject || !found && (w.check || v.Slot != "steps") {
		w.f.add(FaultUnknownPath, "the slot %q is not declared", cut(key, maxTokenLen))
		return nil, false, false
	}
	if !w.check && !found { // a step that never ran has no declaration to check: its value is NULL
		return nil, true, true
	}
	rf, ok := s.field(key, v.Field)
	actorID := v.Slot == actorSlot && v.Field == "id" && fld.Kind == "ref" // the id of the actor may name a record: record.id eq $actor.id
	switch {
	case !ok:
		w.f.add(FaultUnknownPath, "%q is not a field of %q", cut(v.Field, maxTokenLen), cut(key, maxTokenLen))
		return nil, false, false
	case rf.Secret:
		w.f.add(FaultSecretField, "%q of %q is Secret: no condition reads it", cut(v.Field, maxTokenLen), cut(key, maxTokenLen))
		return nil, false, false
	case rf.Kind == "" && v.Slot == "steps":
		return nil, true, true
	case !typed:
		return nil, false, false
	case rf.Kind != fld.Kind && (!actorID || rf.Kind != "string") && (!fld.text || rf.Kind != emailKind):
		w.f.add(FaultKindMismatch, "%q is a %s and %q a %s%s", cut(v.Field, maxTokenLen), rf.Kind, cut(fld.Name, maxTokenLen), fld.Kind,
			w.byID(wrote(v.RefText()) && fld.Kind == refKind || wrote(fld.Name) && rf.Kind == refKind))
		return nil, false, false
	case w.check:
		return nil, false, true
	}
	raw := s.Rec[v.Field]
	if raw == nil || s.Skipped { // a step that did not run: undetermined, like a NULL field
		return nil, true, true
	}
	text, ok := scalar(t, raw)
	if !ok {
		code := FaultKindMismatch
		switch raw.(type) {
		case map[string]any, []any:
			code = FaultNotScalar
		}
		w.f.add(code, "the value of %q is not a %s", cut(v.Field, maxTokenLen), fld.Kind)
		return nil, false, false
	}
	// An actor id that is a UUID is read as a reference is written, in lower case, so a deny row holds in any case of it.
	// ponytail: one that is no UUID binds to the nil UUID, which no record holds (a record id is a UUID v4 and a reference has a foreign
	// key). Not a NULL: a deny row on "the actor is not the owner" has to fire.
	if actorID {
		if text = model.CanonicalID(text); text == "" {
			text = noRecordID
		}
	}
	// read, not written by an author: the number is compared as it is, so no scale of the tested field refuses it
	return w.parse(text, fld, t)
}

// scalar is the text of a record value of type t, or false when it is not one.
func scalar(t model.Type, v any) (string, bool) {
	switch x := v.(type) {
	case json.Number:
		return x.String(), t == model.Int
	case int:
		return strconv.Itoa(x), t == model.Int
	case int64:
		return strconv.FormatInt(x, 10), t == model.Int
	case bool:
		return strconv.FormatBool(x), t == model.Bool
	case time.Time:
		return model.TimeText(x), t == model.Time
	case string:
		return x, t != model.Int && t != model.Bool
	}
	return "", false
}

// computed says a list operator of n has a member that is not a literal: a reference, a null, a computed value or a list input.
// $actor.via is none: it binds to string literals, never NULL.
func computed(n Node) bool {
	return isList(n.Op) && slices.ContainsFunc(n.Vals, func(v Value) bool { return v.Kind != Literal && !isVia(v) })
}
