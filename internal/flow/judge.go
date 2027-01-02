// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The incident codes of a run that its steps do not show (FlowSteps `Why`): a `when` that cannot be computed, a value that reads a step that did not
// complete, an `end` that cannot be computed. The call is the step row's own `failed`. Every code incident_code holds is an Incident constant, but
// the code of a call that was sent and refused.
const (
	IncidentWhen  = "when"
	IncidentValue = "value"
	IncidentCall  = "call"
	IncidentEnd   = "end"
	// IncidentChain: the run acts through more accounts than MaxChain (a flow that starts a flow that starts the first again, with no end).
	IncidentChain = "chain"
	// IncidentUndo: the undo of a step was refused: the compensation stops, and `compensate` again goes on with the plan.
	IncidentUndo = "undo"
	// IncidentNothingToUndo: the plan is empty (the step in flight was refused): there is nothing to undo, and the run is never `compensated`.
	IncidentNothingToUndo = "nothing_to_undo"
	// IncidentDriver: the driver itself failed for the run (a panic, a refusal of its own api, a definition it cannot read); no step is named.
	IncidentDriver = "driver"
)

// The codes of a call refused before anything was sent: the failed row of the step keeps one as outcome.no.code, and the run's incident_code is it.
const (
	IncidentNotAllowed    = "not_allowed"    // the rules do not let the run's account make the call
	IncidentReadRefused   = "read_refused"   // the account may not read the record the call acts on, or it is gone
	IncidentOperationGone = "operation_gone" // the app no longer has the operation
)

// IncidentNotLanded is the code of a step whose unknown outcome a person settled as not landed: a definite no, with no effect. `retry` sends it again
// under the next try's key, and no compensation undoes it.
const IncidentNotLanded = "not_landed"

// CallRefusals are the codes of a call that made no effect, which no code of `expect` walks past: the three above and IncidentNotLanded. A refusal by a row
// the step lists ({"row": "<key>"}) is kept as not_allowed with that row and ExpectedKey.
var CallRefusals = []string{IncidentNotAllowed, IncidentReadRefused, IncidentOperationGone, IncidentNotLanded}

// ExpectedKey is the member of a step's outcome.no that the driver's match alone writes, true, when the step's own call was refused by a row its
// `expect` lists ({"row": "<key>"}): the verdict it gave when it judged, which a drive after reads and never makes again.
const ExpectedKey = "expected"

// RowTitleKey is the member of a step's outcome.no that holds the title, for a person, of the row that refused, as it was then. No later step reads it.
const RowTitleKey = "row_title"

// MaxChain is the most ids a run's Via holds: the people and agents behind its starter and the flows between them. A run that would hold more is
// an incident when it is driven, so a cycle of flows ends at the bound instead of running for ever.
const MaxChain = 8

func anyList(x any) []any { l, _ := x.([]any); return l }

// Reading is what a condition and a value of a run read: its input, and the outputs of each step that completed (a step refused with a code
// its `expect` lists keeps that code as its output). A step that is not in Done did not complete: skipped, not yet run, or later in the list.
type Reading struct {
	Input map[string]any
	Done  map[string]map[string]any
	// Item is the item of the each Each that a step of its body reads as $item (the stored snapshot's entry); nil outside a body.
	Item map[string]any
	Each string
}

// Kept is what the later steps read of a step row that is over: the outputs of a step completed, the code of a refusal its `expect` lists, and
// not_allowed with the row of a refusal by a row it lists, as the match stored it when it judged (ExpectedKey: never matched again here, so a
// refusal it did not keep, another table's or a nested one's naming the same key, stays one); false for a step that did not complete (skipped,
// failed with a code or a row it did not list, or with no row). On a step that expects, code and row come only from a refusal: an ok answer
// reads both empty, whatever its own fields (an evaluate's answering row is stored as row, and is not read as one).
// Law: FlowExpect.stored_read_agrees
func Kept(s Step, row map[string]any) (map[string]any, bool) {
	o, _ := row["outcome"].(map[string]any)
	switch versionlifeStr(row, "status") {
	case StepCompleted, StepCompensated: // a step that was undone still has its outputs: the undo of an earlier step may read them
		// Law: FlowCompute.reads_kept
		m, _ := o["ok"].(map[string]any)
		if s.Operation == EvaluateID || len(s.Expect)+len(s.ExpectRows) > 0 {
			m = maps.Clone(m)
			if s.Operation == EvaluateID {
				delete(m, "version_id")
				delete(m, "row")
			}
			if len(s.Expect)+len(s.ExpectRows) > 0 {
				delete(m, "code")
				delete(m, "row")
			}
		}
		if m != nil {
			return m, true
		}
		return map[string]any{}, true
	case StepFailed:
		no, _ := o["no"].(map[string]any)
		code, key := versionlifeStr(no, "code"), versionlifeStr(no, "row")
		switch {
		case no[ExpectedKey] == true && code == IncidentNotAllowed && slices.Contains(s.ExpectRows, key):
			return map[string]any{"code": code, "row": key}, true
		case slices.Contains(s.Expect, code) && !slices.Contains(CallRefusals, code): // a call the rules refused is walked past by its row alone
			return map[string]any{"code": code}, true
		}
	}
	return nil, false
}

// ItemReading is rd as the step s reads it: for a step of an item of an each, the item as $item and the outputs of the steps of the same item under
// their own ids ($steps.<sub>.x); any other step reads rd. rows are the latest row of each node.
func ItemReading(s Step, steps []Step, rows map[string]map[string]any, rd Reading) Reading {
	if s.Of == "" {
		return rd
	}
	group := strings.TrimSuffix(s.ID, s.Sub) // "<each>:<i>:"
	done := maps.Clone(rd.Done)
	for _, b := range steps {
		if out, ok := Kept(b, rows[b.ID]); ok && b.Of == s.Of && strings.HasPrefix(b.ID, group) {
			done[b.Sub] = out
		}
	}
	rd.Done, rd.Item, rd.Each = done, s.Item, s.Of
	return rd
}

// outputsOf declares the outputs of a step as the save check does: the field of the answer each name keeps, and the code of an expected refusal;
// of a list step, its ids and the first.
func (o Ops) outputsOf(s Step) []condition.Field {
	if s.Each != nil { // the join of an each
		return eachFields()
	}
	if o.c == nil {
		return nil
	}
	var out []condition.Field
	op, found := o.c.ops[s.Operation]
	if listOp(op.Operation) { // a list step: its ids and the first (an operation not found is the zero one, no list)
		return listFields(op.resource.Name)
	}
	for name, from := range s.Outputs {
		switch fields := o.c.fieldsOf(op.resource.Name); {
		case !found:
		case s.Signature != nil:
			out = append(out, column(name, s.Signature.Outputs[strings.TrimPrefix(from, "outputs/")]))
		case s.Operation == EvaluateID: // permission tables and definitions saved before signatures
			out = append(out, condition.Field{Name: name, Kind: model.Types[model.String].Name})
		default:
			for _, f := range fields {
				if f.Name == from {
					f.Name = name
					out = append(out, f)
				}
			}
		}
	}
	return append(out, expectFields(s.Operation != "", len(s.Expect)+len(s.ExpectRows) > 0)...)
}

// expectFields are the outputs a step with `expect` keeps of a refusal it lists: its code, and on a call the row that refused (empty for a code).
func expectFields(call, expect bool) []condition.Field {
	text := model.Types[model.String].Name
	switch {
	case !expect:
		return nil
	case call:
		return []condition.Field{{Name: "code", Kind: text}, {Name: "row", Kind: text}}
	}
	return []condition.Field{{Name: "code", Kind: text}}
}

// Slots declares every step and the input of def, and gives the record of each that completed: a condition bound on them reads a step that did
// not complete as undetermined.
func (o Ops) Slots(def any, steps []Step, rd Reading) map[string]condition.Slot {
	slots := map[string]condition.Slot{}
	typ, on := o.triggerOn(def)
	if o.c != nil && (typ != "" || on != "") {
		slots["input"] = condition.Slot{Fields: o.c.fieldsOf(on), Rec: rd.Input}
	} else {
		slots["input"] = condition.Slot{Rec: rd.Input}
	}
	decl := map[string][]condition.Field{"input": slots["input"].Fields}
	publish := func(s Step) {
		fields := o.outputsOf(s)
		if s.Compute != nil {
			fields = (&checker{slots: decl}).cells("", s.Compute)
		}
		rec, ran := rd.Done[s.ID]
		key := "steps." + s.ID
		decl[key] = fields
		slots[key] = s.slot(fields, rec, ran)
	}
	for _, s := range steps {
		if s.Of != "" {
			continue
		} // Flatten also contains the original each and its declarations.
		publish(s)
		if s.Each == nil {
			continue
		}
		if o.c != nil {
			decl["item"] = o.c.fieldsOf(o.c.ops[s.Each.Operation].resource.Name)
		}
		if rd.Item != nil && rd.Each == s.ID {
			slots["item"] = condition.Slot{Rec: rd.Item, Fields: decl["item"]}
		}
		for _, b := range s.Each.Body {
			publish(b)
		}
		delete(decl, "item")
	}
	return slots
}

// triggerOn is the event type of the trigger of def and the resource its records are of ("" for a flow with none).
func (o Ops) triggerOn(def any) (typ, on string) {
	d, _ := def.(map[string]any)
	t, _ := d["trigger"].(map[string]any)
	typ, _ = t["type"].(string)
	if a, isAt := AtOf(def); isAt {
		on = a.Resource
	} else if o.c != nil {
		on = o.c.events[typ].resource.Name
	}
	return typ, on
}

// FoldOf is the text fold of the resource the trigger of def is on, and for a flow with no such resource (started by hand, or by a schedule) the
// fold of the app (else core's default): what the function `fold` of a condition of the flow runs, so a flow and a table row judge one text the
// same way.
func (o Ops) FoldOf(def any) model.TextFold {
	_, on := o.triggerOn(def)
	if r, ok := o.Resource(on); ok {
		return r.FoldOf()
	}
	return o.appFold()
}

// appFold is the text fold of the app: WithSearchFold gives every resource the same one, so any resource says it (core's default for an app with none).
func (o Ops) appFold() model.TextFold {
	if o.c != nil {
		for _, r := range o.c.res {
			return r.FoldOf()
		}
	}
	return model.DefaultFold
}

// Judge is the condition n on slots at the instant at, in core's three-valued judge: TRUE, FALSE or undetermined. fold is the text fold the
// function `fold` runs (Ops.FoldOf).
func Judge(n *condition.Node, at time.Time, fold model.TextFold, slots map[string]condition.Slot) (model.Tri, error) {
	c, err := n.Bind(condition.Env{At: at, Fold: fold, Slots: slots})
	if err != nil {
		return model.TriUnknown, err
	}
	t, ok := model.ConstOf(c)
	if !ok {
		return model.TriUnknown, errors.New("flow: a condition did not come to a value")
	}
	return t, nil
}

// Until is the condition of a wait judged, three-valued, on the record waited for as it is stored now: a field that is NULL makes an atom
// undetermined, which is not TRUE (the wait goes on).
func (o Ops) Until(n *condition.Node, resource string, rec map[string]any, at time.Time) (model.Tri, error) {
	if o.c == nil {
		return model.TriUnknown, errors.New("flow: no catalogue to judge a wait on")
	}
	slot := condition.Slot{Fields: o.c.fieldsOf(resource), Rec: rec}
	res, _ := o.Resource(resource)
	return Judge(n, at, res.FoldOf(), map[string]condition.Slot{condition.Subject: slot, condition.RecordSlot: slot})
}

// LiteralKey is the one member of {"literal": x}: a value of a step that is x as written, whatever its JSON form. It is how an object, a list
// or a string that starts with $ is given as itself: any other object is a term (docs/flow.md, "Values").
const LiteralKey = "literal"

// FieldDecidedAt is the field of a step row, and of a wait row, that holds the instant the step was decided at, written once with the row: its
// `when`, its values (their `now`), the rules' check of its call and its `end` read it on every drive, never a later clock.
// Law: FlowSteps.redrive_extends
const FieldDecidedAt = "decided_at"

// DecidedAt is the instant a row of a step or a wait was decided at (FieldDecidedAt).
func DecidedAt(row map[string]any) time.Time { return instant(row[FieldDecidedAt]) }

// Env is what a condition and a value of a step read at the instant at: the slots of the run as rd reads them (Slots), and the fold of def.
func (o Ops) Env(def any, steps []Step, rd Reading, at time.Time) condition.Env {
	return condition.Env{At: at, Fold: o.FoldOf(def), Slots: o.Slots(def, steps, rd)}
}

// Value is what a value of a step (a parameter, a member of the requestBody, an input of an evaluate) is in env (docs/flow.md, "Values"):
//   - {"literal": x} is x as written;
//   - any other object is a term of the one grammar on the slots, its now env.At: a number goes as a JSON number, or as the text of a decimal
//     when decimal says the field it goes to is one; a term that computes NULL goes as null;
//   - a string $input.f, $steps.id.f or $item.f reads that value as it is stored;
//   - anything else is itself.
//
// ok is false for a value that cannot be computed, which is never sent and never replaced by a default: it reads a step that did not
// complete or an item outside a body, or its term cannot be computed (a division by zero, a value of another kind).
// Law: FlowSteps.uncomputable_value_is_incident
func Value(x any, decimal bool, env condition.Env) (value any, ok bool) {
	switch v := x.(type) {
	case map[string]any:
		if lit, has := v[LiteralKey]; has && len(v) == 1 {
			return lit, true
		}
		// Law: FlowCompute.skipped_unreadable
		return term(v, decimal, env)
	case string:
		if !strings.HasPrefix(v, "$") {
			return v, true
		}
		m := reference.FindStringSubmatch(v)
		if m == nil {
			return nil, false
		}
		s, found := env.Slots[m[1]] // the item: outside a body there is none to read
		value := s.Rec[m[3]]
		if text, ok := value.(string); ok && !decimal && slices.ContainsFunc(s.Fields, func(f condition.Field) bool { return f.Name == m[3] && f.Kind == model.Types[model.Decimal].Name }) {
			return json.Number(text), found && !s.Skipped
		}
		return value, found && !s.Skipped
	}
	return x, true
}

// Bind resolves a call or list at the step's instant. On failure it returns
// the relative pointer to the argument that stopped the call.
// Law: FlowSteps.uncomputable_value_is_incident
func (o Ops) Bind(s Step, env condition.Env) (Step, string) {
	var ok bool
	if s.Parameters, ok = o.Values(s.Operation, s.Parameters, env); !ok {
		return Step{}, "/parameters"
	}
	if o.ListOp(s.Operation) {
		for _, k := range keys(s.Parameters) {
			if s.Parameters[k] == nil {
				return Step{}, "/parameters/" + model.PointerToken(k)
			}
		}
	}
	if s.Body, ok = o.Values(s.Operation, s.Body, env); !ok || !s.ArgumentsFit() {
		return Step{}, "/requestBody"
	}
	return s, ""
}

// Values are the values vals of a call of operation (its parameters, its requestBody, an each's filters) bound in env by Value, each as the
// field it goes to takes it; the inputs and the new of an evaluate are each an object of values, the operation's shape, never a term. ok is false when one of
// them cannot be computed.
func (o Ops) Values(operation string, vals map[string]any, env condition.Env) (map[string]any, bool) {
	_, res, _ := o.Find(operation)
	out := make(map[string]any, len(vals))
	for k, x := range vals {
		var v any
		var ok bool
		if in, isObject := x.(map[string]any); isObject && operation == EvaluateID && slices.Contains(evaluateObjects, k) {
			v, ok = o.evaluateObject(k, in, env)
		} else {
			f, _ := filtered(res, k) // an each's range filter goes as its field takes a value
			v, ok = Value(x, f.Type == model.Decimal, env)
			// A direct reference to a numeric cell reads a JSON number.
			ref, _ := x.(string)
			if n, number := v.(json.Number); number && f.Type == model.Decimal && strings.HasPrefix(ref, "$steps.") {
				v = n.String()
			}
		}
		if !ok {
			return nil, false
		}
		out[k] = v
	}
	return out, true
}

// evaluateObject is the object in, the member k of the body of an evaluate, with its values. A direct reference in new goes as it is stored, the text of a decimal too,
// for it is the body of a request.
// ponytail: a term goes as a number, which a decimal field of new does not take: the resource of the table is not known here. Resolve it when a flow needs one.
func (o Ops) evaluateObject(k string, in map[string]any, env condition.Env) (map[string]any, bool) {
	if k != "new" {
		return o.Values("", in, env)
	}
	out := make(map[string]any, len(in))
	for name, x := range in {
		_, direct := x.(string)
		v, ok := Value(x, direct, env)
		if !ok {
			return nil, false
		}
		out[name] = v
	}
	return out, true
}

// term is the value of the term t (Value): it reads only what env holds, no record and no clock but env.At.
// Law: FlowSteps.value_reads_not_run_incident
func term(t map[string]any, decimal bool, env condition.Env) (any, bool) {
	b, _ := json.Marshal(t) // a decoded definition marshals
	v, err := condition.ParseValue(b)
	ran := err == nil                 // a term that does not parse is none
	v.Each(func(x *condition.Value) { // a step that did not complete cannot be read, as a NULL of one that did can
		if s, found := env.Slots["steps."+x.Step]; x.Slot == "steps" { // a ref's: no other value has a slot
			ran = ran && found && !s.Skipped
		}
	})
	e, kind, err := v.Bind(env)
	if !ran || err != nil || e.Op != model.ExprLit { // a fault, one that cannot be computed, or a read of a record (the save refuses it)
		return nil, false
	}
	if s, isText := e.Value.(string); isText && !decimal && (kind == model.Types[model.Int].Name || kind == model.Types[model.Decimal].Name) {
		return json.Number(s), true
	}
	return e.Value, true
}

// Trigger is what starts a version: the event type, the criteria on the record written, and for an update or a patch the fields one of which
// must change.
type Trigger struct {
	Type     string
	Criteria *condition.Node
	Fields   []string
	At       At // the date trigger; the zero At when there is none
}

// At is the trigger `at`: a run for each record of Resource whose Field plus Offset comes due.
type At struct {
	Resource, Field string
	Offset          time.Duration
}

// AtOf is the trigger `at` of a stored definition; ok is false for a definition with none.
func AtOf(def any) (a At, ok bool) {
	d, _ := def.(map[string]any)
	t, _ := d["trigger"].(map[string]any)
	m, _ := t["at"].(map[string]any)
	if m == nil {
		return At{}, false
	}
	a = At{Resource: versionlifeStr(m, "resource"), Field: versionlifeStr(m, "field")}
	if s, has := m["offset"].(string); has {
		a.Offset, _ = time.ParseDuration(s)
	}
	return a, true
}

// Due is the instant the record of the trigger comes due: its field (a time, or a date as midnight UTC) plus the offset; ok is false when the field is empty.
func (a At) Due(rec map[string]any) (time.Time, bool) {
	if t, isTime := rec[a.Field].(time.Time); isTime {
		return t.UTC().Add(a.Offset), true
	}
	s, _ := rec[a.Field].(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		if t, err = time.Parse(time.DateOnly, s); err != nil {
			return time.Time{}, false
		}
	}
	return t.UTC().Add(a.Offset), true
}

// TriggerOf reads the trigger of a stored definition; the zero Trigger is a flow that only a person starts.
func TriggerOf(def any) (Trigger, error) {
	d, _ := def.(map[string]any)
	t, _ := d["trigger"].(map[string]any)
	out := Trigger{Type: versionlifeStr(t, "type")}
	out.At, _ = AtOf(def)
	for _, f := range anyList(t["fields"]) {
		out.Fields = append(out.Fields, fmt.Sprint(f))
	}
	if c, has := t["criteria"]; has {
		b, err := json.Marshal(c)
		if err != nil {
			return Trigger{}, err
		}
		n, err := condition.ParseNode(b)
		if err != nil {
			return Trigger{}, fmt.Errorf("criteria: %w", err)
		}
		out.Criteria = &n
	}
	return out, nil
}

func versionlifeStr(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// Resource is the resource of the app a name says.
func (o Ops) Resource(name string) (model.Resource, bool) {
	if o.c == nil {
		return model.Resource{}, false
	}
	r, ok := o.c.res[name]
	return r, ok
}

// Fires says whether a write that left the record new (and had old) starts the version of def: its criteria are TRUE on the record, and when it
// lists fields, one of them differs between old and new.
// A version that cannot be judged (a definition that does not parse, criteria that read what the app no longer has) is an error, never "no".
func (o Ops) Fires(resource string, def any, at time.Time, old, new map[string]any) (bool, error) {
	t, err := TriggerOf(def)
	if err != nil || t.Type == "" {
		return false, err
	}
	res, _ := o.Resource(resource)
	changed := func(name string) bool { // by the order of the field's type (Int -0 is 0), as the engine reads an edit; a field the app no longer declares: as stored
		if f, ok := res.Field(name); ok && model.Types[f.Type].Compare != nil { // the other types are text or JSON: as marshalled (a []string and a []any of the same members are one)
			return !model.SameValue(f, old[name], new[name])
		}
		return !versionlife.SameJSON(old[name], new[name])
	}
	if len(t.Fields) > 0 && !slices.ContainsFunc(t.Fields, changed) {
		return false, nil
	}
	return o.Holds(t, def, at, old, new)
}

// Holds says the criteria of the trigger t of def are TRUE on the record in at the instant at; a trigger with none holds. They read the record as
// $input and $new, and the row the write replaced as $old: old is nil for a create and for a start with no write (a hand start, a date), and then
// every atom on $old is undetermined, as one on $new is for a delete. A fault of the judge (unknown_path for a field the app no longer has) is the
// error: FALSE and undetermined are no error, and are not TRUE.
func (o Ops) Holds(t Trigger, def any, at time.Time, old, in map[string]any) (bool, error) {
	if t.Criteria == nil {
		return true, nil
	}
	slots := o.Slots(def, nil, Reading{Input: in})
	fields := slots["input"].Fields
	slots["old"] = condition.Slot{Fields: fields, Rec: old, Skipped: old == nil}
	slots["new"] = condition.Slot{Fields: fields, Rec: in, Skipped: in == nil}
	v, err := Judge(t.Criteria, at, o.FoldOf(def), slots)
	return v == model.TriTrue, err
}

// Input is the record a run starts from, as its steps read it: the record without its Secret fields.
func (o Ops) Input(resource string, rec map[string]any) map[string]any {
	r, _ := o.Resource(resource)
	out := make(map[string]any, len(rec))
	for k, v := range rec {
		if f, ok := r.Field(k); !ok || !f.Secret {
			out[k] = v
		}
	}
	return out
}
