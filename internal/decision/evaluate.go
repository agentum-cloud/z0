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
	"github.com/agentum-cloud/z0/internal/versionlife"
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

// Read is evaluate, core's read-only operation of decision: core asks the table of decision for the action evaluate on the decision first,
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
	ev := &Evaluation{id: versionlife.Str(dec, "id")}
	b, err := json.Marshal(raw)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err != nil || d.Decode(&ev.body) != nil {
		return nil, &model.Answer{Status: http.StatusBadRequest, Code: model.CodeInvalidBody, Detail: "the body is one JSON object with the members of an evaluation"}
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
		if no, err := hidden(model.Request{Resource: model.ResDecisionVersion, Op: model.OpGet, Old: ev.version}); err != nil || no {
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
	ev.refuse(http.StatusNotFound, model.CodeNotFound, "the decision has no such version")
}

func (ev *Evaluation) bad(format string, args ...any) {
	ev.refuse(http.StatusBadRequest, model.CodeInvalidBody, format, args...)
}

func (ev *Evaluation) undetermined(row, version string) {
	name := versionlife.Str(ev.decision, "name")
	slog.Warn("evaluate: undetermined", "decision", name, "row", row, "version_id", version)
	ev.status = http.StatusUnprocessableEntity
	ev.answer = problemBody(ev.status, model.CodeUndetermined, "the table cannot be computed",
		map[string]any{"decision": name, "row": row, "version_id": version})
}

// find reads what ev names and says what its body lacks; it computes nothing. The error is the database's.
func (j *Judge) find(rd model.Reader, ev *Evaluation) error {
	b := ev.body
	dec, found, err := rd.Get(model.ResDecision, ev.id)
	if err != nil || !found {
		return err
	}
	ev.decision = dec
	resource, vid := versionlife.Str(dec, "resource"), b.VersionID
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
		if vid = versionlife.Str(dec, "active_version_id"); vid == "" {
			return nil
		}
	}
	v, found, err := rd.Get(model.ResDecisionVersion, vid)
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
	resource, vid, inForce := versionlife.Str(ev.decision, "resource"), versionlife.Str(v, "id"), b.VersionID == ""
	if v == nil {
		ev.undetermined(rowDefault, "")
		return nil
	}
	raw, err := json.Marshal(v["table"])
	if err != nil {
		return err
	}
	cat := j.cat
	t, err := checkSavedTable(cat, resource, raw) // its bytes were measured at save: Marshal may write more of them
	if err != nil {
		slog.Warn("evaluate: the table is not valid", "decision", versionlife.Str(ev.decision, "name"), "version_id", vid, "error", err)
		ev.undetermined(rowDefault, vid)
		return nil
	}
	cr, err := credentialFor(ctx, rd, q.Actor, readsOwner(t.Table)) // who asks is a fact of the request, for a version_id too
	if err != nil {
		return err
	}
	e := &Evaluator{cat: cat, t: t, res: model.Resource{Name: "value table"}, anchor: model.ResDecisionVersion, req: q, cr: cr}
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
	return action != "read" && slices.Contains(actions(res), action) && (!inForce || !slices.Contains([]string{"list", "create", "restore", "erase"}, action))
}

// asks sets what the request of the rows asks: the action of a permission table, as core would name it (an operation, or a declared action).
func (e *Evaluator) asks(ev *Evaluation, resource string, inForce bool) bool {
	action := ev.body.Action
	e.req.Resource, e.req.Op, e.req.Action, e.req.IncludeDeleted = e.res.Name, model.OpPatch, "evaluate", false
	e.req.Old, e.req.New = nil, nil
	if resource == "" {
		return true
	}
	if !evaluable(e.res, action, inForce) {
		ev.bad("action: not an action that can be evaluated here")
		return false
	}
	switch op := model.Op(action); op {
	case model.OpGet, model.OpList, model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore, model.OpErase:
		e.req.Op, e.req.Action = op, ""
	default:
		e.req.Action = action
	}
	return true
}

// stored is what the rows are judged on for the record the request names: for a write, the record it leaves (nothing changed but what the
// action sets) and the stored one. nil: no such record.
func (j *Judge) stored(e *Evaluator, ev *Evaluation, resource string) []map[string]any {
	rec := ev.record
	if rec == nil {
		ev.refuse(http.StatusNotFound, model.CodeNotFound, "no such record")
		return nil
	}
	switch e.req.Op {
	case model.OpGet:
		return []map[string]any{rec}
	case model.OpDelete, model.OpErase:
		e.req.Old = rec
		return []map[string]any{rec}
	}
	left := rec
	for _, m := range j.cat.Resources[resource].Actions {
		if m.Name == e.req.Action && !m.Any && m.To != "" {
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

	computed []condition.Input // the inputs the caller gives, in place of the table's: a literal for each, a list of literals for a list
}

// declared are the inputs of the table, in order, as written (no reference bound).
func (e *Evaluator) declared() []condition.Input {
	if e.t.Inputs == nil {
		return nil
	}
	in, _ := condition.ParseInputs(e.t.Inputs) // checked
	return in
}

// literal is the condition value of a scalar of a body, read as a typ: a NULL for anything else, which no in and no input takes.
func literal(typ string, v any) condition.Value {
	switch x := v.(type) {
	case json.Number:
		return condition.Value{Kind: condition.Literal, Text: x.String(), Typ: typ}
	case string:
		return condition.Value{Kind: condition.Literal, Text: x, Str: typ != "decimal", Typ: typ} // a decimal's Record form is its string
	case bool:
		return condition.Value{Kind: condition.Literal, IsBool: true, Bool: x, Typ: typ}
	}
	return condition.Value{Kind: condition.Nil}
}

// inputValue is what the body gives for an input of the kind typ: a list of literals for a list kind. The error says the body gave no list,
// or a member that is no scalar (a NULL, an object, a list): a list holds values.
func inputValue(typ string, v any) (condition.Value, error) {
	member, isList := strings.CutPrefix(typ, "[]")
	if !isList {
		return literal(typ, v), nil
	}
	l, ok := v.([]any)
	if !ok {
		return condition.Value{}, errors.New("a list is required")
	}
	out := condition.Value{Kind: condition.Items, Typ: member}
	for _, x := range l {
		m := literal(member, x)
		if m.Kind == condition.Nil {
			return condition.Value{}, errors.New("a list holds scalars, no NULL")
		}
		out.Args = append(out.Args, m)
	}
	return out, nil
}

// kinds are the kinds the inputs list computes, read as the table's rows read them (the slots of the request of the resource, and the
// resources the inputs aggregate); an error says an input is not a value of its kind.
func (e *Evaluator) kinds(list []condition.Input) (map[string]string, error) {
	env := withRelated(FactsOf(e.res, e.req, e.cr).env(e.res), e.cat, list)
	decl := make(map[string][]condition.Field, len(env.Slots))
	for name, s := range env.Slots {
		decl[name] = s.Fields
	}
	return condition.InputKinds(decl, list)
}

// fitsParam says v is a value of the type of a caller input: a time as RFC 3339 (compared at the microsecond it is stored at), a date as
// 2006-01-02, an id as the text of a UUID.
func fitsParam(typ string, v any) bool {
	switch x := v.(type) {
	case json.Number:
		_, err := x.Int64()
		return typ == "decimal" || typ == "int" && err == nil
	case string:
		t := paramTypes[typ]
		_, ok := model.ParamValue(t, x)
		return typ == "string" || ok && (t == model.Time || t == model.Date || t == model.Ref)
	case bool:
		return typ == "bool"
	}
	return false
}

// article is the type typ named with its article, as a message says it: "an id", "an int", "a time".
func article(typ string) string {
	if strings.IndexAny(typ, "aeiou") == 0 {
		return "an " + typ
	}
	return "a " + typ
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
				ev.bad("inputs/%s: %s is required", in.Name, article(typ))
				return false
			}
			list[i].Value = literal(kindOf(typ), v)
		}
	}
	if len(list) == 0 {
		return true
	}
	if _, err := e.kinds(list); err != nil { // the table was checked: only a literal of the caller's can fail
		ev.bad("%v", err)
		return false
	}
	e.computed = list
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
	kinds, err := e.kinds(list) // of what each input computes: the declared inputs read nothing of the body
	if err != nil {
		ev.bad("%v", err)
		return false
	}
	for i, in := range list {
		name := in.Name
		typ, param := e.t.Params[name]
		if !param {
			typ = kinds[name]
			if in.Value.Kind == condition.Aggregate && model.Agg(in.Value.Fn) == model.AggCount {
				typ = "int" // a count is whole
			}
		}
		v, given := ev.body.Inputs[name]
		switch {
		case !given && param:
			ev.bad("inputs/%s: %s is required", name, article(typ))
			return false
		case !given:
			ev.undetermined(e.readerOf(name), vid)
			return false
		}
		val, err := inputValue(kindOf(typ), v)
		switch {
		case err != nil:
			ev.bad("inputs/%s: %v", name, err)
			return false
		case (param || typ == "int" && v != nil) && !fitsParam(typ, v): // a count may be NULL (undetermined), never fractional
			ev.bad("inputs/%s: %s is required", name, article(typ))
			return false
		}
		if val.Kind == condition.Items {
			val.Field = in.Value.Field // a given list is read as the one it stands for: who wrote records, or ids
		}
		list[i].Value = val
	}
	if _, err := e.kinds(list); err != nil { // a value that is not of the kind the table computes
		ev.bad("%v", err)
		return false
	}
	e.computed = list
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

// env is what a row reads of the record rec: the facts of the request, the record in hand, the inputs and the resources they read.
func (e *Evaluator) env(rec map[string]any) condition.Env {
	env := FactsOf(e.res, e.req, e.cr).env(e.res)
	inHand(env, e.res, rec)
	env = withRelated(env, e.cat, e.computed)
	env.Inputs = e.computed
	return env
}

// row judges one row on rec.
func (e *Evaluator) row(r Row, rec map[string]any) (model.Tri, error) {
	anchor := rec
	if e.vid != "" && e.res.Fields == nil {
		anchor = map[string]any{"id": e.vid}
	}
	return rowTri(e.env(rec), r.When, e.anchor, anchor, e.rd)
}

// A computer computes a bound expression in the reader's snapshot, each read of it once, as the where of the resource anchor reads it: the
// engine's Reader. A Reader with none (a test's, the reference evaluator's) computes only what needs no record.
type computer interface {
	Compute(anchor string, e *model.Expr) (v any, ok bool, err error)
}

// outputs are what row i of a value table gives: each literal as it is, each term computed on the inputs (a read of one through the Reader,
// once for each distinct read). computed is false when a term cannot be computed or computes NULL: the table then gives no result, never the
// default and never a later row.
// Law: ValueOut.uncomputable_output_refuses
func (e *Evaluator) outputs(i int) (map[string]any, bool, error) {
	out := maps.Clone(e.t.Values[i])
	for _, o := range e.t.Outputs {
		term, isTerm := out[o.Name].(condition.Value)
		if !isTerm {
			continue
		}
		x, _, err := term.Bind(e.env(nil))
		if err != nil {
			return nil, false, err
		}
		v, computed := x.Value, x.Op == model.ExprLit
		if !x.Closed() { // it reads a record: the store computes it
			c, ok := e.rd.(computer)
			if !ok {
				return nil, false, errors.New("decision: an output term reads data, with a reader that computes it")
			}
			if v, computed, err = c.Compute(e.anchor, x); err != nil {
				return nil, false, err
			}
		}
		if !computed || v == nil {
			return nil, false, nil
		}
		if o.Type == "int" || o.Type == "decimal" {
			v = json.Number(fmt.Sprint(v)) // a number of the answer, as a literal output is one (a computed number is its text)
		}
		out[o.Name] = v
	}
	return out, true, nil
}

// Permission is the answer evaluate gives of the permission table t on the records, asked as req with the token cr: the
// effect ("" when undetermined), the row that decided, and whether it was determined. A row that reads data is judged on the stored record
// rd lists (nil: no data is read). The property tests compare it with the reference evaluator and the plan.
func Permission(cat App, t Table, rd model.Reader, req model.Request, cr Credential, records ...map[string]any) (effect, row string, determined bool, err error) {
	e := &Evaluator{cat: cat, t: DecisionTable{Table: t}, res: cat.Resources[t.Resource], anchor: t.Resource, req: req, cr: cr, rd: rd}
	v, row, determined, err := e.permission(records)
	effect, _ = v["effect"].(string)
	return effect, row, determined, err
}

// permission is the plan of the table asked of each record in turn, as core judges a write on the record it leaves and the stored one: the
// verdict loop of the judge ([Plan.refusal], then [Plan.allows]) with the record bound in the plan: a true deny row; else a deny row that
// cannot be judged (undetermined); else a true allow row, whose fields cover what changed; else an allow row that cannot be judged
// (undetermined); else the default, deny.
func (e *Evaluator) permission(records []map[string]any) (map[string]any, string, bool, error) {
	p := Compile(e.cat, e.res, e.t.Table)
	if p.Closed != "" {
		return nil, "", false, errors.New(p.Closed)
	}
	winner := ""
	denied := func(row string) (map[string]any, string, bool, error) {
		return map[string]any{"effect": deny}, row, true, nil
	}
	for _, rec := range records {
		pr, id := p.on(rec, e.computed), versionlife.Str(rec, "id")
		holds := func(c model.Cond) (bool, error) { // what is left of a row once the record is bound reads data: the stored record is asked
			if v, ok := model.ConstOf(c); ok { // a row that reads no data (a constant NULL kept, see [Plan.Gather]) is answered as it stands
				return v == model.TriTrue, nil
			}
			if e.rd == nil || id == "" {
				return false, errors.New("policy: an aggregate is judged on a stored record, with a reader")
			}
			return onStored(e.rd, e.anchor, id)(c)
		}
		row, code, _, nearable, err := pr.refusal(e.req, e.cr, holds)
		switch {
		case err != nil:
			return nil, "", false, err
		case !nearable && code == model.CodeForbidden:
			return denied(row)
		case !nearable || code == model.CodeUndetermined:
			return nil, row, false, nil
		}
		ok, err := pr.allows(e.req, e.cr, holds)
		switch {
		case err != nil:
			return nil, "", false, err
		case !ok:
			return denied(rowDefault)
		case winner == "":
			if winner, err = pr.firstAllow(e.req, e.cr, holds); err != nil {
				return nil, "", false, err
			}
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
		outs, computed, err := e.outputs(best)
		return map[string]any{"outputs": outs}, e.t.Rows[best].Key, computed, err
	case e.t.Default != nil:
		return map[string]any{"outputs": e.t.Default}, rowDefault, true, nil
	}
	return nil, rowDefault, false, nil
}
