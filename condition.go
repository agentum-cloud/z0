// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// A Condition is a [Filter] written as data: a JSON tree of the nodes of a scope, {"field": "amount", "gt": 500} for an atom (one
// of eq, ne, lt, lte, gt, gte, in, not_in, has, lacks; the field is the record's, or "$request.f", "$actor.f" or the "$record.f" of a record in hand), {"all": [...]} and {"any": [...]} for a group, {"exists": {"resource": ..., "field": ..., "where":
// [...]}} for an [Exists], whose values are JSON literals, references to the values of a run ({"ref": "$trigger.amount"}) or an
// offset of the instant of the request ({"now": "-72h"}). It is read by [ParseCondition], which reports every fault of the document
// at its JSON pointer; it holds no [Filter] until it is bound. It is Experimental.
type Condition struct{ n *condition.Node }

// ConditionError is the error of [ParseCondition]: every fault of a document, each a JSON Pointer, a stable code and a detail. Its
// JSON is the errors member of a 400 invalid_record.
type ConditionError = condition.Error

// ParseCondition reads a condition. A document that is not JSON, has a repeated member name, has two operators in one node, says
// not, has an empty group, nests deeper than a scope does (4), holds more than 64 nodes or 8 exists, has an in list of more than 200
// values, or has a value that is a list, an object or null (but of an eq or a ne), is refused with a *[ConditionError] listing every fault, and no more
// than 256 KiB of it is read.
func ParseCondition(data []byte) (Condition, error) {
	n, err := condition.ParseNode(data)
	if err != nil {
		return Condition{}, err
	}
	return Condition{&n}, nil
}

// MarshalJSON writes the canonical form of the condition: members in a fixed order, no space, numbers as they were written and a
// duration in its shortest form, so that parsing the result and writing it again gives the same bytes.
func (c Condition) MarshalJSON() ([]byte, error) {
	if c.n == nil {
		return nil, errors.New("z0: the zero Condition has no JSON form")
	}
	return c.n.MarshalJSON()
}

// Mode is where a condition is judged: [ModeFlow] (the zero Mode) for a flow, which judges the record in hand and refuses an exists,
// [ModeScope] for the scope of a rule or a grant, where an exists is a read of the transaction.
type Mode = condition.Mode

// The modes of a condition.
const (
	ModeFlow  = condition.ModeFlow
	ModeScope = condition.ModeScope
)

// The slot names of a [Decl] and an [Env]: "trigger", "actor", "input" and "request", "steps.<name>" for a step, and SubjectSlot for
// the record the atoms test (a flow's trigger, the resource of a scope). A reference reads any slot but SubjectSlot; the fields of the
// resource an exists asks are the slot [ExistsSlot] gives.
const SubjectSlot = condition.Subject

// ExistsSlot is the slot that declares the fields of the resource an exists asks.
func ExistsSlot(resource string) string { return condition.ExistsSlot(resource) }

// A Decl says what a condition may name: for each slot, its fields.
type Decl map[string][]FieldInfo

// A Slot is one slot of an [Env]: its fields as declared now, and the record of the run in the Record form (a string, a json.Number
// for an Int, a bool; nil or absent is NULL). Skipped is set for a step that did not run (skipped, disabled, or failed and continued).
type Slot struct {
	Fields  []FieldInfo
	Rec     map[string]any
	Skipped bool
}

// An Env is what a condition is bound against: At is the one instant of the request or the transaction (a rerun of a transaction
// keeps it), Mode where it is judged and Slots the slots, a step under "steps.<name>"; a step that is absent did not run.
type Env struct {
	At    time.Time
	Mode  Mode
	Slots map[string]Slot
	// Inputs are the named values "$input.x" reads, in order.
	Inputs []Input
}

// ConditionFields lists the fields of s as a condition reads them: the system columns, then the declared fields and the edges
// (customer_id), and last the Secrets, each marked Secret, so a condition that names one is refused as secret_field and not as an
// unknown field. A JSON field is listed with its kind, and no comparison reads it. It is what a [Decl] holds for s. The
// error is that of a schema [New] would refuse by its type or a builder.
//
// Experimental: see docs/stability.md.
func ConditionFields(s Interface) ([]FieldInfo, error) {
	r, _, err := resourceOf(s)
	if err != nil {
		return nil, err
	}
	var out []FieldInfo
	for _, v := range r.Vocabulary() {
		f, _ := r.Field(v.Name) // the zero Field for a system column, which has no scale
		out = append(out, FieldInfo{Name: v.Name, Kind: v.Kind, Enum: len(v.Enum) > 0, Scale: f.Scale})
	}
	for _, f := range r.Fields {
		if f.Secret {
			out = append(out, FieldInfo{Name: f.Name, Kind: model.Types[f.Type].Name, Secret: true})
		}
	}
	return out, nil
}

func fields(fs []FieldInfo) []condition.Field {
	out := make([]condition.Field, len(fs))
	for i, f := range fs {
		out[i] = condition.Field{Name: f.Name, Kind: f.Kind, Secret: f.Secret, Enum: f.Enum, Scale: f.Scale}
	}
	return out
}

// An Input is a named value computed for the record judged: an expression or an aggregate, which "$input.name" reads. An input reads
// the inputs declared before it. It is Experimental.
type Input = condition.Input

// ParseInputs reads the ordered list [{"name": ..., "value": ...}]. Every fault is in the *[ConditionError], each at its pointer.
func ParseInputs(data []byte) ([]Input, error) { return condition.ParseInputs(data) }

var errZeroCondition = errors.New("z0: the zero Condition holds nothing to judge")

// Check says, at publish, whether the condition can ever be judged against d: every field and reference exists, a reference has the kind
// of the field it is compared with, a Secret is neither referenced nor tested, the comparison suits the field's kind, a literal fits it
// (a decimal within its scale) and, in [ModeFlow], there is no exists. The error is a *[ConditionError] of every fault at its pointer.
func (c Condition) Check(d Decl, mode Mode, inputs ...Input) error {
	if c.n == nil {
		return errZeroCondition
	}
	decl := make(map[string][]condition.Field, len(d))
	for k, v := range d {
		decl[k] = fields(v)
	}
	return c.n.Check(decl, mode, inputs...)
}

// Bind turns the condition into a [Filter]: every reference is read from env and every now is env.At plus its offset, so the filter
// holds constants only, judged by the same evaluator as any other. A fault is an error of the run (a *[ConditionError] with the codes
// unknown_path, step_not_run, kind_mismatch, secret_field, exists_in_flow, value_not_scalar, scale_exceeded), never a filter that is
// false. A NULL stays NULL, as in SQL: a comparison with it is neither TRUE nor FALSE, so it matches no record and denies on the deny side
// of an Unless. Bind again for every
// judgement: a bound filter belongs to one At and one run.
func (c Condition) Bind(env Env) (Filter, error) {
	if c.n == nil {
		return Filter{}, errZeroCondition
	}
	e := condition.Env{At: env.At, Mode: env.Mode, Slots: make(map[string]condition.Slot, len(env.Slots)), Inputs: env.Inputs}
	for k, s := range env.Slots {
		e.Slots[k] = condition.Slot{Fields: fields(s.Fields), Rec: s.Rec, Skipped: s.Skipped}
	}
	return c.n.Bind(e)
}

// Match says whether rec, a record of the schema s in the Record form, satisfies f: the engine's own check, the one the memory store
// lists with. The Record form is what a stored record holds: a string for text, a decimal, an instant, a date, an id and an enum, a
// json.Number for an Int, a bool; a value of any other shape (a float64, an int, a time.Time, a list) is an error that names the field,
// never a panic. A [Filter] with an [Exists] needs a transaction and is refused.
func Match(s Interface, f Filter, rec map[string]any) (bool, error) {
	r, _, err := resourceOf(s)
	if err != nil {
		return false, err
	}
	for _, fd := range r.Fields {
		if v := rec[fd.Name]; v != nil && (model.Forbidden(fd.Type, v) != "" || !model.Types[fd.Type].Check(v)) {
			return false, fmt.Errorf("z0: the field %q of the record is not in the Record form of its type", fd.Name)
		}
	}
	ws, err := r.Scope([]model.Cond{f})
	if err != nil {
		return false, err
	}
	return judge(ws, rec)
}

// judge runs the engine's check; a system field of another shape than the check reads is an error as well, never a panic.
func judge(ws []model.Where, rec map[string]any) (ok bool, err error) {
	defer func() {
		if recover() != nil {
			ok, err = false, errors.New("z0: the record is not in the Record form of its schema")
		}
	}()
	return model.Matches(nil, ws, model.Record(rec))
}
