// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"cmp"
	"context"
	_ "embed" // evaluateDocs
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// evaluateDocs is the entry of the route in /openapi.json.
//
//go:embed evaluate_openapi.json
var evaluateDocs []byte

// POST /decisions/{id}/evaluate computes a table and writes nothing. Without version_id it is the version in force, on stored data: a
// permission table takes record_id and action, a value table inputs. With version_id it is that version on what the body gives (action,
// record, old, new, every input): no data is read.
type EvaluateBody struct {
	RecordID  string         `json:"record_id"`
	Action    string         `json:"action"`
	VersionID string         `json:"version_id"`
	Record    map[string]any `json:"record"`
	Old       map[string]any `json:"old"`
	New       map[string]any `json:"new"`
	Inputs    map[string]any `json:"inputs"`
}

// An Evaluation is one evaluate of a decision, found and computed in one snapshot.
type Evaluation struct {
	id   string
	body EvaluateBody

	decision map[string]any // nil: no such decision
	resource string         // of record
	record   map[string]any // the stored record evaluated, which the caller must be able to get
	version  map[string]any // the version a version_id names, which the caller must be able to get
	judged   map[string]any // the version computed: that one, else the one in force; nil: there is none
	status   int
	answer   map[string]any
}

// Read is evaluate, core's read-only operation of decision: core asks the table of decision for the move evaluate on the decision first,
// then the body is read, the version a version_id names and a stored record are asked as gets, and the table is computed, all in one
// snapshot.
func (j *Judge) Read() model.ReadOp {
	var docs struct{ Body, Answer, Schemas map[string]any }
	if err := json.Unmarshal(evaluateDocs, &docs); err != nil {
		panic(err) // embedded
	}
	return model.ReadOp{Name: "evaluate", Summary: "Compute a decision table and write nothing", Body: docs.Body, Answer: docs.Answer, Schemas: docs.Schemas,
		Run: j.evaluate}
}

// evaluate is the Run of [Judge.Read].
func (j *Judge) evaluate(ctx context.Context, rd model.Reader, req model.Request, allowed func(model.Request) error, dec, raw model.Record) (model.Record, error) {
	ev := &Evaluation{id: Str(dec, "id")}
	b, err := json.Marshal(raw)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err != nil || d.Decode(&ev.body) != nil {
		return nil, &model.Answer{Status: http.StatusBadRequest, Code: "invalid_body", Detail: "the body is one JSON object with the members of an evaluation"}
	}
	if err := j.find(rd, ev); err != nil {
		return nil, err
	}
	if ev.decision == nil {
		return nil, model.ErrNotFound
	}
	hidden := func(asked model.Request) (bool, error) {
		err := allowed(asked)
		if errors.Is(err, model.ErrForbidden) {
			return true, nil
		}
		return false, err
	}
	if ev.version != nil { // hidden from the caller, it answers as one that is not there
		if no, err := hidden(model.Request{Resource: ResVersion, Op: model.OpGet, Old: ev.version}); err != nil || no {
			noVersion(ev)
			return nil, cmp.Or(err, ev.problem())
		}
	}
	if ev.record != nil {
		if no, err := hidden(model.Request{Resource: ev.resource, Op: model.OpGet, Old: ev.record}); err != nil || no {
			return nil, cmp.Or(err, model.ErrNotFound)
		}
	}
	if ev.status == 0 { // the body fits what was found
		if err := j.run(ctx, rd, req, ev); err != nil {
			return nil, err
		}
	}
	return ev.answer, ev.problem()
}

// problem is ev's answer when it is not a 200, else nil.
func (ev *Evaluation) problem() error {
	if ev.status == http.StatusOK {
		return nil
	}
	a := &model.Answer{Status: ev.status, Members: map[string]any{}}
	for k, v := range ev.answer {
		switch k {
		case "code":
			a.Code, _ = v.(string)
		case "detail":
			a.Detail, _ = v.(string)
		case "status", "title":
		default:
			a.Members[k] = v
		}
	}
	return a
}

func problemBody(status int, code, detail string, more map[string]any) map[string]any {
	b := map[string]any{"title": http.StatusText(status), "status": status, "code": code, "detail": detail}
	maps.Copy(b, more)
	return b
}

func (ev *Evaluation) refuse(status int, code, format string, args ...any) {
	ev.status, ev.answer = status, problemBody(status, code, fmt.Sprintf(format, args...), nil)
}

func noVersion(ev *Evaluation) {
	ev.refuse(http.StatusNotFound, "not_found", "the decision has no such version")
}

func (ev *Evaluation) bad(format string, args ...any) {
	ev.refuse(http.StatusBadRequest, "invalid_body", format, args...)
}

func (ev *Evaluation) undetermined(row, version string) {
	name := Str(ev.decision, "name")
	slog.Warn("evaluate: undetermined", "decision", name, "row", row, "version_id", version)
	ev.status = http.StatusUnprocessableEntity
	ev.answer = problemBody(ev.status, model.CodeUndetermined, "the table cannot be computed",
		map[string]any{"decision": name, "row": row, "version_id": version})
}

// find reads what ev names and says what its body lacks; it computes nothing. The error is the database's.
func (j *Judge) find(rd model.Reader, ev *Evaluation) error {
	b := ev.body
	dec, found, err := rd.Get("decision", ev.id)
	if err != nil || !found {
		return err
	}
	ev.decision = dec
	resource, vid := Str(dec, "resource"), b.VersionID
	inForce := vid == ""
	switch {
	case resource != "" && inForce && (b.RecordID == "" || b.Action == "" || b.Record != nil || b.Old != nil || b.New != nil || b.Inputs != nil):
		ev.bad("the version in force of a permission table is evaluated with record_id and action")
	case resource != "" && !inForce && (b.RecordID != "" || b.Action == ""):
		ev.bad("a version_id is evaluated with action, record, old, new and inputs: no record is read")
	case resource == "" && (b.RecordID != "" || b.Action != "" || b.Record != nil || b.Old != nil || b.New != nil):
		ev.bad("a value table is evaluated with inputs")
	}
	if ev.status != 0 {
		return nil
	}
	if inForce {
		if vid = Str(dec, "active_version_id"); vid == "" {
			return nil
		}
	}
	v, found, err := rd.Get("decision_version", vid)
	if err != nil {
		return err
	}
	if !found || v["decision_id"] != dec["id"] {
		noVersion(ev)
		return nil
	}
	ev.judged = v
	if !inForce {
		ev.version = v
		return nil
	}
	// a value table, a resource the app has not, or an action that is refused whatever the record: no record is read
	if res, known := j.cat.Resources[resource]; !known || !evaluable(res, b.Action, true) {
		return nil
	}
	rec, found, err := rd.Get(resource, b.RecordID)
	if err != nil {
		return err
	}
	if found {
		ev.resource, ev.record = resource, rec
	}
	return nil
}

// run computes the answer of ev, on what find found. q is the request core built for the caller (actor, kind, instant, id); rd reads one
// snapshot. The error is the database's or a fault of z0 itself; what the caller did wrong is a status of ev.
func (j *Judge) run(ctx context.Context, rd model.Reader, q model.Request, ev *Evaluation) error {
	b, v := ev.body, ev.judged
	resource, vid, inForce := Str(ev.decision, "resource"), Str(v, "id"), b.VersionID == ""
	if v == nil {
		ev.undetermined(rowDefault, "")
		return nil
	}
	raw, err := json.Marshal(v["table"])
	if err != nil {
		return err
	}
	cat := j.cat
	t, err := CheckDecisionTable(cat, resource, raw)
	if err != nil {
		slog.Warn("evaluate: the table is not valid", "decision", Str(ev.decision, "name"), "version_id", vid, "error", err)
		ev.undetermined(rowDefault, vid)
		return nil
	}
	if resource != "" { // the table the judge runs holds the generated partition row: evaluate shows it too
		if t.Table, err = cat.withPartition(cat.Resources[resource], t.Table); err != nil {
			slog.Warn("evaluate: the partition of the resource is not readable", "decision", Str(ev.decision, "name"), "version_id", vid, "error", err)
			ev.undetermined(rowDefault, vid)
			return nil
		}
	}
	if resource == "" { // a value table that reads a partitioned resource: its aggregates are the asker's entitled view, and a chain of persons gets none
		reads := false
		if t.Table, reads, err = cat.guardValueTable(t.Table); err != nil {
			slog.Warn("evaluate: the partition of the resources the table reads is not readable", "decision", Str(ev.decision, "name"), "version_id", vid, "error", err)
			ev.undetermined(rowDefault, vid)
			return nil
		}
		if _, n := model.ChainOf(q); reads && n > 1 {
			ev.undetermined(rowDefault, vid)
			return nil
		}
	}
	e := &Evaluator{cat: cat, t: t, res: model.Resource{Name: "value table"}, anchor: "decision_version", req: q, cr: j.CredentialFrom(ctx)}
	if resource != "" {
		e.res, e.anchor = cat.Resources[resource], resource
	}
	if !e.asks(ev, resource, inForce) {
		return nil
	}
	var records []map[string]any // the records the rows are judged on, in the order core judges them
	if inForce {
		if !e.inputs(ev) {
			return nil
		}
		e.rd, e.vid = rd, vid
		if resource != "" {
			if records = j.stored(e, ev, resource); records == nil {
				return nil
			}
		}
	} else {
		if !e.known(ev) || !e.supplied(ev, vid) {
			return nil
		}
		e.req.Old, e.req.New = b.Old, b.New
		records = []map[string]any{b.Record}
	}

	var verdict map[string]any
	var row string
	var determined bool
	if resource == "" {
		verdict, row, determined, err = e.value()
	} else {
		verdict, row, determined, err = e.permission(records)
	}
	switch {
	case err != nil && !inForce: // what the body gave does not fit the table; nothing was read
		ev.bad("%v", err)
	case err != nil:
		return err
	case !determined:
		ev.undetermined(row, vid)
	default:
		maps.Copy(verdict, map[string]any{"version_id": vid, "row": row})
		ev.status, ev.answer = http.StatusOK, verdict
	}
	return nil
}

// evaluable says a permission table of res can be asked about action; the version in force has no stored record for list, create and restore.
func evaluable(res model.Resource, action string, inForce bool) bool {
	return action != "read" && slices.Contains(actions(res), action) && (!inForce || !slices.Contains([]string{"list", "create", "restore"}, action))
}

// asks sets what the request of the rows asks: the action of a permission table, as core would name it (an operation, or a move).
func (e *Evaluator) asks(ev *Evaluation, resource string, inForce bool) bool {
	action := ev.body.Action
	e.req.Resource, e.req.Op, e.req.Move, e.req.IncludeDeleted = e.res.Name, model.OpPatch, "evaluate", false
	e.req.Old, e.req.New = nil, nil
	if resource == "" {
		return true
	}
	if !evaluable(e.res, action, inForce) {
		ev.bad("action: not an action that can be evaluated here")
		return false
	}
	switch op := model.Op(action); op {
	case model.OpGet, model.OpList, model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore:
		e.req.Op, e.req.Move = op, ""
	default:
		e.req.Move = action
	}
	return true
}

// stored is what the rows are judged on for the record the request names: for a write, the record it leaves (nothing changed but what the
// move sets) and the stored one. nil: no such record.
func (j *Judge) stored(e *Evaluator, ev *Evaluation, resource string) []map[string]any {
	rec := ev.record
	if rec == nil {
		ev.refuse(http.StatusNotFound, "not_found", "no such record")
		return nil
	}
	switch e.req.Op {
	case model.OpGet:
		return []map[string]any{rec}
	case model.OpDelete:
		e.req.Old = rec
		return []map[string]any{rec}
	}
	left := rec
	for _, m := range j.cat.Resources[resource].Moves {
		if m.Name == e.req.Move && !m.Any && m.To != "" {
			left = maps.Clone(rec)
			left[m.Field] = m.To
		}
	}
	e.req.Old, e.req.New = rec, left
	return []map[string]any{left, rec}
}

// known says the records of the body have no member the resource has not (a typo would be read as empty).
func (e *Evaluator) known(ev *Evaluation) bool {
	for _, rec := range []map[string]any{ev.body.Record, ev.body.Old, ev.body.New} {
		for k := range rec {
			if _, ok := e.res.Field(k); !ok && !isSystem(k) && !strings.HasPrefix(k, "_") {
				ev.bad("%q is not a field of %s", k, e.res.Name)
				return false
			}
		}
	}
	return true
}

// An Evaluator judges the rows of one table for one request.
type Evaluator struct {
	cat    App
	t      DecisionTable
	res    model.Resource
	req    model.Request
	cr     Credential
	anchor string       // the resource of the stored record an aggregate is asked on
	vid    string       // that record for a value table, which has none of its own
	rd     model.Reader // nil: no data is read

	computed []condition.Input // the inputs of the version in force, the caller's in place
	slot     *condition.Slot   // else the inputs as given
	lists    map[string][]any  // the list inputs as given, which a row reads by in and not_in
}

// declared are the inputs of the table, in order, as written (no reference bound).
func (e *Evaluator) declared() []condition.Input {
	if e.t.Inputs == nil {
		return nil
	}
	in, _ := condition.ParseInputs(e.t.Inputs) // checked
	return in
}

// literal is the condition value of a scalar of a body: a NULL for anything else, which no in and no input takes.
func literal(v any) condition.Value {
	switch x := v.(type) {
	case json.Number:
		return condition.Value{Kind: condition.Literal, Text: x.String()}
	case string:
		return condition.Value{Kind: condition.Literal, Text: x, Str: true}
	case bool:
		return condition.Value{Kind: condition.Literal, IsBool: true, Bool: x}
	}
	return condition.Value{Kind: condition.Nil}
}

// fitsParam says v is a value of the type of a caller input.
func fitsParam(typ string, v any) bool {
	switch x := v.(type) {
	case json.Number:
		_, err := x.Int64()
		return typ == "decimal" || typ == "int" && err == nil
	case string:
		return typ == "string"
	case bool:
		return typ == "bool"
	}
	return false
}

// inputs prepares the inputs of the version in force: the caller gives exactly the inputs of the table that have a type.
func (e *Evaluator) inputs(ev *Evaluation) bool {
	list := e.declared()
	for name := range ev.body.Inputs {
		if _, ok := e.t.Params[name]; !ok {
			ev.bad("inputs/%s: not an input the caller gives", name)
			return false
		}
	}
	for i, in := range list {
		if typ, param := e.t.Params[in.Name]; param {
			v, given := ev.body.Inputs[in.Name]
			if !given || !fitsParam(typ, v) {
				ev.bad("inputs/%s: a %s is required", in.Name, typ)
				return false
			}
			list[i].Value = literal(v)
		}
	}
	if len(list) == 0 {
		return true
	}
	b, err := json.Marshal(list)
	if err == nil {
		e.computed, err = ParseInputs(b)
	}
	if err != nil { // the table was checked: only a literal of the caller's can fail
		ev.bad("%v", err)
		return false
	}
	return true
}

// supplied puts every input of the table as the body gives it in place of the computed one: nothing is computed from data.
func (e *Evaluator) supplied(ev *Evaluation, vid string) bool {
	list := e.declared()
	for name := range ev.body.Inputs {
		if !slices.ContainsFunc(list, func(in condition.Input) bool { return in.Name == name }) {
			ev.bad("inputs/%s: not an input of the table", name)
			return false
		}
	}
	kinds := map[string]string{}
	e.slot, e.lists = &condition.Slot{Rec: map[string]any{"z0_yes": true}}, map[string][]any{}
	e.slot.Fields = []condition.Field{{Name: "z0_yes", Kind: "bool"}}
	for _, in := range list {
		name := in.Name
		typ, param := e.t.Params[name]
		if !param {
			typ = e.kindOf(in.Value, kinds)
		}
		kinds[name] = typ
		v, given := ev.body.Inputs[name]
		switch {
		case !given && param:
			ev.bad("inputs/%s: a %s is required", name, typ)
			return false
		case !given:
			ev.undetermined(e.readerOf(name), vid)
			return false
		}
		if strings.HasPrefix(typ, "[]") {
			l, ok := v.([]any)
			if !ok {
				ev.bad("inputs/%s: a list is required", name)
				return false
			}
			e.lists[name] = l
			continue
		}
		if param && !fitsParam(typ, v) {
			ev.bad("inputs/%s: a %s is required", name, typ)
			return false
		}
		if n, ok := v.(json.Number); ok && typ == "decimal" {
			v = n.String()
		}
		e.slot.Fields = append(e.slot.Fields, condition.Field{Name: name, Kind: typ, Scale: 12})
		e.slot.Rec[name] = v
	}
	return true
}

// readerOf is the key of the first row that reads the input, else "default".
func (e *Evaluator) readerOf(name string) string {
	for _, r := range e.t.Rows {
		found := false
		if r.When != nil {
			n, _ := condition.ParseNode(r.When) // checked
			n.Atoms(func(a *condition.Node) { found = found || a.Field == "$input."+name })
			n.EachValue(func(v *condition.Value) { found = found || v.Kind == condition.Ref && v.RefText() == "$input."+name })
		}
		if found {
			return r.Key
		}
	}
	return rowDefault
}

// kindOf is the kind of what the declared value of a computed input computes.
func (e *Evaluator) kindOf(v condition.Value, kinds map[string]string) string {
	field := func(resource, name string) string {
		if resource == "" {
			return kindOf(e.res, name)
		}
		return kindOf(e.cat.Resources[resource], name)
	}
	switch v.Kind {
	case condition.Literal:
		switch {
		case v.IsBool:
			return "bool"
		case v.Str:
			return "string"
		}
	case condition.Ref:
		switch v.Slot {
		case condition.InputSlot:
			return kinds[v.Field]
		case "actor", "request": // typed by the list the judge reads them with
			for _, fi := range FactsOf(e.req, e.cr).env(e.res).Slots[v.Slot].Fields {
				if fi.Name == v.Field {
					return fi.Kind
				}
			}
			return "string"
		}
		return field("", v.Field)
	case condition.Now:
		return "time"
	case condition.Aggregate:
		switch model.Agg(v.Fn) {
		case model.AggCount:
			return "int"
		case model.AggMin, model.AggMax:
			return field(v.Resource, v.Field)
		}
	case condition.Values:
		return "[]" + field(v.Resource, v.Field)
	case condition.Path:
		return "[]ref"
	}
	return "decimal" // a number: a literal, arithmetic, sum, mean, median
}

// given replaces every in and not_in of a list input by the list the body gave: an empty one is FALSE for in, TRUE for not_in.
func (e *Evaluator) given(when json.RawMessage) json.RawMessage {
	if len(e.lists) == 0 || when == nil {
		return when
	}
	n, _ := condition.ParseNode(when) // checked
	n.Atoms(func(a *condition.Node) {
		if a.Op != model.In && a.Op != model.NotIn || len(a.Vals) != 1 || !a.Vals[0].List {
			return
		}
		switch l, ok := e.lists[a.Vals[0].Field]; {
		case !ok:
		case len(l) > 0:
			a.Vals = nil
			for _, x := range l {
				a.Vals = append(a.Vals, literal(x))
			}
		default:
			*a = condition.Node{Field: "$input.z0_yes", Atom: condition.Atom{Op: model.Eq, Vals: []condition.Value{{Kind: condition.Literal, IsBool: true, Bool: a.Op == model.NotIn}}}}
		}
	})
	b, _ := n.MarshalJSON()
	return b
}

// row judges one row on rec.
func (e *Evaluator) row(r Row, rec map[string]any) (model.Tri, error) {
	env := FactsOf(e.req, e.cr).env(e.res)
	inHand(env, e.res, rec)
	anchor := rec
	if e.vid != "" && e.res.Fields == nil {
		anchor = map[string]any{"id": e.vid}
	}
	if e.slot != nil {
		env.Slots["input"] = *e.slot
	} else {
		env = withRelated(env, e.cat, e.computed)
		env.Inputs = e.computed
	}
	return rowTri(env, e.given(r.When), e.anchor, anchor, e.rd)
}

// Permission is the answer evaluate gives of the permission table t on the records, asked as req with the token cr and no data read: the
// effect ("" when undetermined), the row that decided, and whether it was determined. The property tests compare it with Eval and the plan.
func Permission(cat App, t Table, req model.Request, cr Credential, records ...map[string]any) (effect, row string, determined bool, err error) {
	e := &Evaluator{cat: cat, t: DecisionTable{Table: t}, res: cat.Resources[t.Resource], anchor: t.Resource, req: req, cr: cr}
	v, row, determined, err := e.permission(records)
	effect, _ = v["effect"].(string)
	return effect, row, determined, err
}

// permission is PRIORITY over deny, allow on each record in turn, as core judges a write on the record it leaves and the stored one: a true
// deny row; else a deny row that cannot be judged (undetermined); else a true allow row, whose fields cover what changed; else an allow row
// that cannot be judged (undetermined); else the default, deny.
func (e *Evaluator) permission(records []map[string]any) (map[string]any, string, bool, error) {
	changed := FactsOf(e.req, e.cr).changed
	winner := ""
	denied := func(row string) (map[string]any, string, bool, error) {
		return map[string]any{"effect": deny}, row, true, nil
	}
	for _, rec := range records {
		s, err := sortRows(forRequest(e.t.Rows, e.req), func(r Row) (model.Tri, error) { return e.row(r, rec) })
		if err != nil {
			return nil, "", false, err
		}
		switch {
		case len(s.denyTrue) > 0:
			return denied(s.denyTrue[0])
		case len(s.denyUnknown) > 0:
			return nil, s.denyUnknown[0], false, nil
		case len(s.allowTrue) == 0 && len(s.allowUnknown) > 0:
			return nil, s.allowUnknown[0], false, nil
		case len(s.allowTrue) == 0 || !s.covers(changed):
			return denied(rowDefault)
		}
		if winner == "" {
			winner = s.allowTrue[0]
		}
	}
	return map[string]any{"effect": allow}, winner, true, nil
}

// value is a value table. FIRST: the first row that is true, and no row before it may be unjudgeable. PRIORITY: the true row whose value
// ranks first, and no row that cannot be judged may rank before it. No true row and none unjudgeable: the default; without one, or with a
// row that cannot be judged, undetermined.
func (e *Evaluator) value() (map[string]any, string, bool, error) {
	rank := func(i int) int {
		if e.t.Hit == hitFirst {
			return i
		}
		s, _ := e.t.Values[i][e.t.Outputs[0].Name].(string)
		return slices.Index(e.t.Outputs[0].Values, s)
	}
	best, unsure := -1, -1
	for i, r := range e.t.Rows {
		v, err := e.row(r, nil)
		if err != nil {
			return nil, "", false, err
		}
		if v == model.TriTrue && (best < 0 || rank(i) < rank(best)) {
			best = i
		}
		if v == model.TriUnknown && (unsure < 0 || rank(i) < rank(unsure)) {
			unsure = i
		}
	}
	switch {
	case unsure >= 0 && (best < 0 || rank(unsure) < rank(best)):
		return nil, e.t.Rows[unsure].Key, false, nil
	case best >= 0:
		return map[string]any{"outputs": e.t.Values[best]}, e.t.Rows[best].Key, true, nil
	case e.t.Default != nil:
		return map[string]any{"outputs": e.t.Default}, rowDefault, true, nil
	}
	return nil, rowDefault, false, nil
}
