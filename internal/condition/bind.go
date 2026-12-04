// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The codes of the checks and of the binder, after the parse codes. None of their details holds a value of a record.
const (
	FaultUnknownPath   = "unknown_path"   // a field, slot, step or resource the declaration does not have
	FaultStepNotRun    = "step_not_run"   // a reference to a step that did not run
	FaultKindMismatch  = "kind_mismatch"  // a value of another kind than the field it is compared with, or a comparison the field does not take
	FaultSecretField   = "secret_field"   // a Secret field, tested or referenced
	FaultExistsInFlow  = "exists_in_flow" // an exists where only the record in hand is judged
	FaultScaleExceeded = "scale_exceeded" // a decimal with more fraction digits than the field's scale
)

// Mode is where a condition is judged: in a flow, which has the record and its environment and no transaction to ask, or in a scope,
// where an exists is a read of the transaction.
type Mode uint8

const (
	ModeFlow  Mode = iota // the zero Mode: the one that refuses an exists
	ModeScope             // a scope of a rule or a grant
)

// The slots a condition's references and tested fields are read from. A slot is a name: "trigger", "actor", "input", "request", and
// "steps.<name>" for a step. Subject is the slot of the record the atoms test (a flow's trigger, the resource of a scope); no reference
// reads it. The fields of the resource of an exists are the slot ExistsSlot(resource).
const Subject = "subject"

// actorSlot is the slot of the principal ("$actor.id"), and noRecordID the nil UUID, the id of no record.
const (
	actorSlot  = "actor"
	noRecordID = "00000000-0000-0000-0000-000000000000"
)

// RecordSlot is the name a reference gives to the record an exists is asked of ("$record.team_id"): the value of a comparison inside an exists. A bind
// that declares the slot reads the value from it; one that does not gets the correlated condition.
const RecordSlot = "record"

// ExistsSlot is the slot that declares the fields of the resource an exists asks.
func ExistsSlot(resource string) string { return "resource." + resource }

// Field is what the checks need of a field: its name, the name of its kind as the API gives it, whether it is Secret or an Enum, and
// the digits after the point of a Decimal.
type Field struct {
	Name, Kind string
	Secret     bool
	Enum       bool
	Scale      int
}

// Slot is one slot given to Bind: the fields declared now, and the record of the run (nil when only declared), unless the step did not
// run.
type Slot struct {
	Fields  []Field
	Rec     map[string]any
	Skipped bool
}

// Env is the environment of one judgement: At is its one instant.
type Env struct {
	At    time.Time
	Mode  Mode
	Slots map[string]Slot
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
	case "created_by", "updated_by":
		return Field{Name: name, Kind: model.Types[model.String].Name}, true
	}
	return Field{}, false
}

func find(fs []Field, name string) (Field, bool) {
	for _, f := range fs {
		if f.Name == name {
			return f, true
		}
	}
	return system(name)
}

// Check says whether the condition can be judged against the declaration: every field and reference exists, a reference has the kind of
// the field it is compared with, no Secret is read or tested, the comparison suits the field, and in ModeFlow there is no exists. It
// reads no record.
func (n Node) Check(decl map[string][]Field, mode Mode) error {
	slots := make(map[string]Slot, len(decl))
	for k, v := range decl {
		slots[k] = Slot{Fields: v}
	}
	w := walker{slots: slots, mode: mode, check: true}
	w.node(n, Subject)
	return w.f.err()
}

// Bind turns the condition into a filter of the one evaluator: every reference is read from the environment, every now is At plus its
// offset, and the result holds only constants. It is called for every judgement and its result is never kept. A fault is an error of
// the run, never a false.
func (n Node) Bind(env Env) (model.Cond, error) {
	if env.At.IsZero() {
		return model.Cond{}, errors.New("condition: the environment has no instant")
	}
	w := walker{slots: env.Slots, mode: env.Mode, at: env.At}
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
	mode  Mode
	check bool
	at    time.Time
	outer string // the slot of the record an exists is asked of, "" outside an exists: the slot $record reads
	nest  int    // the exists enclosing this node
	anyIn int    // the any enclosing this node inside the innermost exists
}

var never = model.CondAny() // no record satisfies an Any of none: a NULL binds to it

// node judges one node of the condition whose atoms test the fields of slot ctx.
func (w *walker) node(n Node, ctx string) model.Cond {
	switch n.Op {
	case model.Any, model.All:
		w.f.push(string(n.Op))
		if n.Op == model.Any {
			w.anyIn++
		}
		subs := w.subs(n.Subs, ctx)
		if n.Op == model.Any {
			w.anyIn--
		}
		w.f.pop()
		if n.Op == model.Any {
			return model.CondAny(subs...)
		}
		return model.CondAll(subs...)
	case model.Exists:
		return w.exists(n, ctx)
	}
	return w.atom(n, ctx)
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

func (w *walker) exists(n Node, ctx string) model.Cond {
	w.f.push("exists")
	defer w.f.pop()
	was, wasAny := w.outer, w.anyIn
	if w.nest++; w.nest == 1 {
		w.outer = ctx
	}
	w.anyIn = 0
	defer func() { w.outer, w.anyIn = was, wasAny; w.nest-- }()
	if w.mode != ModeScope {
		w.f.add(FaultExistsInFlow, "an exists reads a transaction: it is a condition of a scope, not of a flow")
		return never
	}
	slot := ExistsSlot(n.Resource)
	s, ok := w.slots[slot]
	if !ok {
		w.f.push("resource")
		w.f.add(FaultUnknownPath, "the resource %q is not declared", cut(n.Resource, maxTokenLen))
		w.f.pop()
		return never
	}
	if f, ok := find(s.Fields, n.Field); n.Field != "" && (!ok || f.Kind != model.Types[model.Ref].Name) {
		w.f.push("field")
		w.f.add(FaultKindMismatch, "%q is not a field of %s that holds a reference", cut(n.Field, maxTokenLen), cut(n.Resource, maxTokenLen))
		w.f.pop()
		return never
	}
	w.f.push("where")
	subs := w.subs(n.Subs, slot)
	w.f.pop()
	return model.CondExists(n.Resource, n.Field, subs...)
}

// atom judges the field of an atom and its values.
func (w *walker) atom(n Node, ctx string) model.Cond {
	if len(n.Vals) == 1 && n.Vals[0].Kind == Ref && n.Vals[0].Slot == RecordSlot && n.Op != model.In && !w.hasRecord() {
		return w.outerAtom(n, ctx)
	}
	fld, ok := w.tested(n.Field, ctx)
	if !ok {
		w.values(n, Field{}) // the references are still checked, so one document reports every fault
		return never
	}
	t := typeOfKind[fld.Kind]
	if !w.allows(n.Op, fld, t) {
		return never
	}
	vals, null := w.values(n, fld)
	switch {
	case n.Op == model.In:
		if len(vals) == 0 { // every value was NULL, which matches nothing
			return never
		}
		return model.CondIn(n.Field, vals...)
	case null || len(vals) == 0:
		return never
	case n.Op == model.Eq:
		return model.CondEq(n.Field, vals[0])
	}
	return model.CondCmp(n.Field, n.Op, vals[0])
}

// hasRecord says whether the env declares the slot "record": a caller that holds the record in hand gives its values there, and $record.g is then
// an ordinary reference, a constant of the bind. Otherwise it is the correlated atom a store reads.
func (w *walker) hasRecord() bool { _, ok := w.slots[RecordSlot]; return ok }

// outerAtom is {"field": f, "<eq|gt|gte|lt|lte>": {"ref": "$record.g"}} in an exists: the field f of the related record, on the left, compared
// with the field g of the record the exists is asked of. Both are declared, not Secret, and of one kind, and an order needs a kind that has one;
// in a bind it is the correlated atom the store reads, never a value.
func (w *walker) outerAtom(n Node, ctx string) model.Cond {
	fld, ok := w.tested(n.Field, ctx)
	if ok && !w.allows(n.Op, fld, typeOfKind[fld.Kind]) {
		return never
	}
	w.f.push(string(n.Op))
	w.f.push("ref")
	defer w.f.pop()
	defer w.f.pop()
	v := n.Vals[0]
	s, found := w.slots[w.outer]
	switch {
	case w.outer == "" || !found:
		w.f.add(FaultUnknownPath, "the slot %q is read inside an exists only", RecordSlot)
		return never
	case w.nest != 1:
		w.f.add(FaultUnknownPath, "the slot %q is read in the where of the outermost exists only, not of an exists within an exists", RecordSlot)
		return never
	case w.anyIn > 0:
		w.f.add(FaultUnknownPath, "the slot %q is not read under an any", RecordSlot)
		return never
	}
	rf, rok := find(s.Fields, v.Field)
	switch {
	case !ok:
	case !rok:
		w.f.add(FaultUnknownPath, "%q is not a field of the record the exists is asked of", cut(v.Field, maxTokenLen))
	case rf.Secret:
		w.f.add(FaultSecretField, "%q of the record is Secret: no condition reads it", cut(v.Field, maxTokenLen))
	case rf.Kind != fld.Kind:
		w.f.add(FaultKindMismatch, "%q is a %s and %q a %s: a reference has the kind of the field it is compared with", cut(v.Field, maxTokenLen), rf.Kind, cut(n.Field, maxTokenLen), fld.Kind)
	default:
		return model.CondOuter(n.Field, v.Field, n.Op)
	}
	return never
}

// tested finds the field an atom tests in slot ctx; a Secret, or none, is a fault.
func (w *walker) tested(name, ctx string) (Field, bool) {
	w.f.push("field")
	defer w.f.pop()
	s, ok := w.slots[ctx]
	if !ok && ctx != Subject {
		w.f.add(FaultUnknownPath, "the resource of this exists is not declared")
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

// allows says whether the operator suits the field: the one table of the catalogue.
func (w *walker) allows(op model.Cmp, f Field, t model.Type) bool {
	w.f.push(string(op))
	defer w.f.pop()
	stamp := f.Name == "created_by" || f.Name == "updated_by"
	switch {
	case !model.Cmps[op].Allows(t, f.Enum, stamp):
		w.f.add(FaultKindMismatch, "in takes only an id, a reference, an enum, created_by or updated_by, not %q", cut(f.Name, maxTokenLen))
	case op != model.Eq && op != model.In && !model.Types[t].Ordered:
		w.f.add(FaultKindMismatch, "only an int, a time, a date and a decimal have an order, not %q", cut(f.Name, maxTokenLen))
	default:
		return true
	}
	return false
}

// values reads the values of an atom as the Record form of the field fld (a zero fld only checks the references); null says a
// single value was NULL. The NULL of an in list is dropped.
func (w *walker) values(n Node, fld Field) (out []any, null bool) {
	w.f.push(string(n.Op))
	defer w.f.pop()
	for i, v := range n.Vals {
		if n.Op == model.In {
			w.f.pushIdx(i)
		}
		x, isNull, ok := w.value(v, fld)
		if n.Op == model.In {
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

// record is parse for a literal an author wrote: a decimal over the scale of the field is refused too.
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
		w.f.add(FaultBadReference, "%s.f is the value of a comparison (eq, gt, gte, lt, lte) inside an exists, and nothing else", "$"+RecordSlot)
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
	if !w.check && (!found || s.Skipped) {
		w.f.add(FaultStepNotRun, "the step %q did not run", cut(v.Step, maxTokenLen))
		return nil, false, false
	}
	rf, ok := find(s.Fields, v.Field)
	actorID := v.Slot == actorSlot && v.Field == "id" && fld.Kind == "ref" // the id of the actor may name a record: record.id eq $actor.id
	switch {
	case !ok:
		w.f.add(FaultUnknownPath, "%q is not a field of %q", cut(v.Field, maxTokenLen), cut(key, maxTokenLen))
		return nil, false, false
	case rf.Secret:
		w.f.add(FaultSecretField, "%q of %q is Secret: no condition reads it", cut(v.Field, maxTokenLen), cut(key, maxTokenLen))
		return nil, false, false
	case !typed:
		return nil, false, false
	case rf.Kind != fld.Kind && (!actorID || rf.Kind != "string"):
		w.f.add(FaultKindMismatch, "%q is a %s and %q a %s", cut(v.Field, maxTokenLen), rf.Kind, cut(fld.Name, maxTokenLen), fld.Kind)
		return nil, false, false
	case w.check:
		return nil, false, true
	}
	raw := s.Rec[v.Field]
	if raw == nil {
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
	// key). Not a never: a deny on a NULL reference has to stay unknown, as in SQL.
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
