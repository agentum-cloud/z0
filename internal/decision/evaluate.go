// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	_ "embed" // evaluateDocs
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// An Evaluation is one request of the route, computed by the rule of decision in the one snapshot of a question: it travels in the
// context of that question, which no client can write.
type Evaluation struct {
	id   string
	body EvaluateBody

	compute  bool // the second question: what find found, and the caller may be told of, is computed
	ran      bool
	err      error
	decision map[string]any // nil: no such decision
	resource string         // of record
	record   map[string]any // the stored record evaluated, which the caller must be able to get
	version  map[string]any // the version a version_id names, which the caller must be able to get
	judged   map[string]any // the version computed: that one, else the one in force; nil: there is none
	status   int
	answer   map[string]any
}

type evaluationKey struct{}

// routes serves evaluate in front of the app. The caller is judged by core: by the table of decision (the action evaluate on the decision)
// as a get of the version a version_id names and, for a stored record, of that record. All that is asked before anything is computed.
func (j *Judge) routes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, found := strings.CutPrefix(r.URL.Path, "/decisions/")
		id, named := strings.CutSuffix(id, "/evaluate")
		if r.Method != http.MethodPost || !found || !named || id == "" || strings.Contains(id, "/") {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := j.core.Credential(r.Context()); !ok {
			problem(w, http.StatusUnauthorized, "unauthorized", "evaluate needs a token", nil)
			return
		}
		ev := &Evaluation{id: id}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		d.UseNumber()
		d.DisallowUnknownFields()
		if err := d.Decode(&ev.body); err != nil || d.Decode(&struct{}{}) != io.EOF {
			problem(w, http.StatusBadRequest, "invalid_body", "the body is one JSON object with the members of an evaluation", nil)
			return
		}
		// ponytail: up to five snapshots (find, may evaluate, may get twice, compute); one needs a public reader outside a rule (15.7, in core)
		if !j.asked(w, r, ev) {
			return
		}
		if ev.decision == nil {
			notFound(w)
			return
		}
		why := &refusal{}
		err := j.core.Allowed(context.WithValue(r.Context(), refusalKey{}, why), model.Request{Resource: "decision", Op: model.OpPatch, Move: "evaluate", Old: ev.decision, New: ev.decision})
		if failed(w, err) {
			return
		}
		if err != nil {
			seen := j.core.Allowed(r.Context(), model.Request{Resource: "decision", Op: model.OpGet, Old: ev.decision})
			switch {
			case failed(w, seen):
			case seen != nil:
				notFound(w)
			case j.core.InsufficientScope(w, r, err): // the rule allows; the token lacks decisions:evaluate
			case why.decision != "": // a closed resource has no table to name
				slog.WarnContext(r.Context(), "evaluate: refused", "decision", why.decision, "row", why.row, "version_id", why.version)
				problem(w, http.StatusForbidden, why.code, "not allowed", map[string]any{"decision": why.decision, "row": why.row})
			default:
				problem(w, http.StatusForbidden, "forbidden", "not allowed", nil)
			}
			return
		}
		if ev.version != nil { // hidden from the caller, it answers as one that is not there
			err = j.core.Allowed(r.Context(), model.Request{Resource: "decision_version", Op: model.OpGet, Old: ev.version})
			if failed(w, err) {
				return
			}
			if err != nil {
				noVersion(ev)
				write(w, ev.status, ev.answer)
				return
			}
		}
		if ev.record != nil {
			err = j.core.Allowed(r.Context(), model.Request{Resource: ev.resource, Op: model.OpGet, Old: ev.record})
			if failed(w, err) {
				return
			}
			if err != nil {
				notFound(w)
				return
			}
		}
		if ev.status == 0 { // the body fits what was found
			ev.compute = true
			if !j.asked(w, r, ev) {
				return
			}
		}
		write(w, ev.status, ev.answer)
	})
}

// asked puts the question that finds or computes ev (see [judge.rules]); false: it failed and w has the answer.
func (j *Judge) asked(w http.ResponseWriter, r *http.Request, ev *Evaluation) bool {
	ev.ran = false
	err := j.core.Allowed(context.WithValue(r.Context(), evaluationKey{}, ev), model.Request{Resource: "decision", Op: model.OpList})
	switch {
	case failed(w, err):
	case !ev.ran:
		problem(w, http.StatusForbidden, "forbidden", "not allowed", nil)
	case ev.err != nil:
		slog.ErrorContext(r.Context(), "evaluate failed", "error", ev.err)
		problem(w, http.StatusInternalServerError, "internal_error", "the evaluation failed", nil)
	default:
		return true
	}
	return false
}

// failed answers a question that could not be asked: the database's error.
func failed(w http.ResponseWriter, err error) bool {
	if err == nil || errors.Is(err, model.ErrForbidden) {
		return false
	}
	slog.Error("evaluate failed", "error", err)
	problem(w, http.StatusInternalServerError, "internal_error", "the evaluation failed", nil)
	return true
}

func write(w http.ResponseWriter, status int, body map[string]any) {
	if status >= 400 {
		w.Header().Set("Content-Type", "application/problem+json")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the client went away
}

func problemBody(status int, code, detail string, more map[string]any) map[string]any {
	b := map[string]any{"title": http.StatusText(status), "status": status, "code": code, "detail": detail}
	maps.Copy(b, more)
	return b
}

func problem(w http.ResponseWriter, status int, code, detail string, more map[string]any) {
	write(w, status, problemBody(status, code, detail, more))
}

func notFound(w http.ResponseWriter) {
	problem(w, http.StatusNotFound, "not_found", "no such record", nil)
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
	ev.answer = problemBody(ev.status, codeUndetermined, "the table cannot be computed",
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
			if _, ok := e.res.Field(k); !ok && !slices.Contains(stamps, k) && !strings.HasPrefix(k, "_") {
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

// declared are the names of the inputs of the table, in order, and each with its value.
func (e *Evaluator) declared() (names []string, values map[string]any) {
	values = map[string]any{}
	list, _ := decoded(e.t.Inputs).([]any)
	for _, in := range list {
		m, _ := in.(map[string]any)
		name, _ := m["name"].(string)
		names, values[name] = append(names, name), m["value"]
	}
	return names, values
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
	names, values := e.declared()
	for name := range ev.body.Inputs {
		if _, ok := e.t.Params[name]; !ok {
			ev.bad("inputs/%s: not an input the caller gives", name)
			return false
		}
	}
	list := []any{}
	for _, name := range names {
		value := values[name]
		if typ, param := e.t.Params[name]; param {
			v, given := ev.body.Inputs[name]
			if !given || !fitsParam(typ, v) {
				ev.bad("inputs/%s: a %s is required", name, typ)
				return false
			}
			value = v
		}
		list = append(list, map[string]any{"name": name, "value": value})
	}
	if len(list) == 0 {
		return true
	}
	b, err := json.Marshal(list)
	if err == nil {
		e.computed, err = condition.ParseInputs(BoundRefs(b))
	}
	if err != nil { // the table was checked: only a literal of the caller's can fail
		ev.bad("%v", err)
		return false
	}
	return true
}

// supplied puts every input of the table as the body gives it in place of the computed one: nothing is computed from data.
func (e *Evaluator) supplied(ev *Evaluation, vid string) bool {
	names, values := e.declared()
	for name := range ev.body.Inputs {
		if !slices.Contains(names, name) {
			ev.bad("inputs/%s: not an input of the table", name)
			return false
		}
	}
	kinds := map[string]string{}
	e.slot, e.lists = &condition.Slot{Rec: map[string]any{"z0_yes": true}}, map[string][]any{}
	e.slot.Fields = []condition.Field{{Name: "z0_yes", Kind: "bool"}}
	for _, name := range names {
		typ, param := e.t.Params[name]
		if !param {
			typ = e.kindOf(values[name], kinds)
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
		atoms(decoded(r.When), func(a map[string]any) {
			b, _ := json.Marshal(a)
			found = found || strings.Contains(string(b), `"$input.`+name+`"`)
		})
		if found {
			return r.Key
		}
	}
	return rowDefault
}

// kindOf is the kind of what the declared value of a computed input computes.
func (e *Evaluator) kindOf(v any, kinds map[string]string) string {
	field := func(resource, name string) string {
		if resource == "" {
			return kindOf(e.res, name)
		}
		return kindOf(e.cat.Resources[resource], name)
	}
	switch x := v.(type) {
	case bool:
		return "bool"
	case string:
		return "string"
	case map[string]any:
		for k, a := range x {
			m, _ := a.(map[string]any)
			resource, _ := m["resource"].(string)
			name, _ := m["field"].(string)
			switch k {
			case "ref":
				slot, f, _ := strings.Cut(strings.TrimPrefix(fmt.Sprint(a), "$"), ".")
				switch slot {
				case "input":
					return kinds[f]
				case "actor", "request": // typed by the list the judge reads them with
					for _, fi := range FactsOf(e.req, e.cr).env(e.res).Slots[slot].Fields {
						if fi.Name == f {
							return fi.Kind
						}
					}
					return "string"
				}
				return field("", f)
			case "now":
				return "time"
			case "count":
				return "int"
			case "min", "max":
				return field(resource, name)
			case "values":
				return "[]" + field(resource, name)
			case "path":
				return "[]ref"
			}
		}
	}
	return "decimal" // a number: a literal, arithmetic, sum, mean, median
}

// given replaces every in and not_in of a list input by the list the body gave: an empty one is FALSE for in, TRUE for not_in.
func (e *Evaluator) given(when json.RawMessage) json.RawMessage {
	if len(e.lists) == 0 || when == nil {
		return when
	}
	tree := decoded(when)
	atoms(tree, func(a map[string]any) {
		for _, op := range []string{"in", "not_in"} {
			ref, _ := a[op].(map[string]any)
			text, _ := ref["ref"].(string)
			name, input := strings.CutPrefix(text, "$input.")
			l, ok := e.lists[name]
			switch {
			case !input || !ok:
			case len(l) > 0:
				a[op] = l
			default:
				delete(a, op)
				a["field"], a["eq"] = "$input.z0_yes", op == "not_in"
			}
		}
	})
	b, _ := json.Marshal(tree) // a decoded value marshals
	return b
}

// row judges one row on rec.
func (e *Evaluator) row(r Row, rec map[string]any) (model.Tri, error) {
	env := FactsOf(e.req, e.cr).env(e.res)
	env.Slots["record"] = condition.Slot{Fields: FieldsOf(e.res), Rec: rec}
	anchor := rec
	if e.vid != "" && e.res.Fields == nil {
		anchor = map[string]any{"id": e.vid}
	}
	if e.slot != nil {
		env.Slots["input"] = *e.slot
	} else {
		env = withRelated(env, e.cat, e.t.Inputs)
		env.Inputs = e.computed
	}
	return rowTri(env, e.given(r.When), e.anchor, anchor, e.rd)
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
		var yes, unsureDeny, unsureAllow string
		given, free := map[string]bool{}, false
		for _, r := range e.t.Rows {
			v, err := e.row(r, rec)
			if err != nil {
				return nil, "", false, err
			}
			switch {
			case r.Then.Effect == deny && v == model.TriTrue:
				return denied(r.Key)
			case r.Then.Effect == deny && v == model.TriUnknown && unsureDeny == "":
				unsureDeny = r.Key
			case r.Then.Effect == allow && v == model.TriTrue:
				if yes == "" {
					yes = r.Key
				}
				free = free || !r.Then.HasFields
				for _, name := range r.Then.Fields {
					given[name] = true
				}
			case r.Then.Effect == allow && v == model.TriUnknown && unsureAllow == "":
				unsureAllow = r.Key
			}
		}
		switch {
		case unsureDeny != "":
			return nil, unsureDeny, false, nil
		case yes == "" && unsureAllow != "":
			return nil, unsureAllow, false, nil
		case yes == "" || !free && slices.ContainsFunc(changed, func(c string) bool { return !given[c] }):
			return denied(rowDefault)
		}
		if winner == "" {
			winner = yes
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
