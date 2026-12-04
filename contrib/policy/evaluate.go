// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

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

	"github.com/agentum-cloud/z0"
)

// evaluateDocs is the entry of the route in /openapi.json.
//
//go:embed evaluate_openapi.json
var evaluateDocs []byte

// POST /decisions/{id}/evaluate computes a table and writes nothing. Without version_id it is the version in force, on stored data: a
// permission table takes record_id and action, a value table inputs. With version_id it is that version on what the body gives (action,
// record, old, new, every input): no data is read.
type evaluateBody struct {
	RecordID  string         `json:"record_id"`
	Action    string         `json:"action"`
	VersionID string         `json:"version_id"`
	Record    map[string]any `json:"record"`
	Old       map[string]any `json:"old"`
	New       map[string]any `json:"new"`
	Inputs    map[string]any `json:"inputs"`
}

// An evaluation is one request of the route, computed by the rule of decision in the one snapshot of a question: it travels in the
// context of that question, which no client can write.
type evaluation struct {
	id   string
	body evaluateBody

	ran      bool
	err      error
	decision map[string]any // nil: no such decision
	resource string         // of record
	record   map[string]any // the stored record evaluated, which the caller must be able to get
	version  map[string]any // the version a version_id names, which the caller must be able to get
	status   int
	answer   map[string]any
}

type evaluationKey struct{}

// routes serves evaluate in front of the app. The caller is judged by core: by the table of decision (the action evaluate on the decision)
// as a get of the version a version_id names and, for a stored record, of that record. The answer is computed first and sent only after.
func (j *judge) routes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, found := strings.CutPrefix(r.URL.Path, "/decisions/")
		id, named := strings.CutSuffix(id, "/evaluate")
		if r.Method != http.MethodPost || !found || !named || id == "" || strings.Contains(id, "/") {
			next.ServeHTTP(w, r)
			return
		}
		p, ok := z0.PrincipalFrom(r.Context())
		if !ok {
			problem(w, http.StatusUnauthorized, "unauthorized", "evaluate needs a token", nil)
			return
		}
		ev := &evaluation{id: id}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		d.UseNumber()
		d.DisallowUnknownFields()
		if err := d.Decode(&ev.body); err != nil || d.Decode(&struct{}{}) != io.EOF {
			problem(w, http.StatusBadRequest, "invalid_body", "the body is one JSON object with the members of an evaluation", nil)
			return
		}
		// ponytail: up to three snapshots (compute, may evaluate, may get); one needs a public reader outside a rule (15.7, in core)
		err := z0.Allowed(context.WithValue(r.Context(), evaluationKey{}, ev), z0.Request{Resource: "decision", Op: z0.OpList}, p)
		if failed(w, err) {
			return
		}
		switch {
		case !ev.ran:
			problem(w, http.StatusForbidden, "forbidden", "not allowed", nil)
			return
		case ev.err != nil:
			slog.ErrorContext(r.Context(), "evaluate failed", "error", ev.err)
			problem(w, http.StatusInternalServerError, "internal_error", "the evaluation failed", nil)
			return
		case ev.decision == nil:
			notFound(w)
			return
		}
		why := &refusal{}
		err = z0.Allowed(context.WithValue(r.Context(), refusalKey{}, why), z0.Request{Resource: "decision", Op: z0.OpPatch, Move: "evaluate", Old: ev.decision, New: ev.decision}, p)
		if failed(w, err) {
			return
		}
		if err != nil {
			seen := z0.Allowed(r.Context(), z0.Request{Resource: "decision", Op: z0.OpGet, Old: ev.decision}, p)
			switch {
			case failed(w, seen):
			case seen != nil:
				notFound(w)
			case z0.WriteInsufficientScope(w, r, err): // the rule allows; the token lacks decisions:evaluate
			case why.decision != "": // a closed resource has no table to name
				slog.WarnContext(r.Context(), "evaluate: refused", "decision", why.decision, "row", why.row, "version_id", why.version)
				problem(w, http.StatusForbidden, why.code, "not allowed", map[string]any{"decision": why.decision, "row": why.row})
			default:
				problem(w, http.StatusForbidden, "forbidden", "not allowed", nil)
			}
			return
		}
		if ev.version != nil { // hidden from the caller, it answers as one that is not there
			err = z0.Allowed(r.Context(), z0.Request{Resource: "decision_version", Op: z0.OpGet, Old: ev.version}, p)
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
			err = z0.Allowed(r.Context(), z0.Request{Resource: ev.resource, Op: z0.OpGet, Old: ev.record}, p)
			if failed(w, err) {
				return
			}
			if err != nil {
				notFound(w)
				return
			}
		}
		write(w, ev.status, ev.answer)
	})
}

// failed answers a question that could not be asked: the database's error.
func failed(w http.ResponseWriter, err error) bool {
	if err == nil || errors.Is(err, z0.ErrForbidden) {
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

func (ev *evaluation) refuse(status int, code, format string, args ...any) {
	ev.status, ev.answer = status, problemBody(status, code, fmt.Sprintf(format, args...), nil)
}

func noVersion(ev *evaluation) {
	ev.refuse(http.StatusNotFound, "not_found", "the decision has no such version")
}

func (ev *evaluation) bad(format string, args ...any) {
	ev.refuse(http.StatusBadRequest, "invalid_body", format, args...)
}

func (ev *evaluation) undetermined(row, version string) {
	name := str(ev.decision, "name")
	slog.Warn("evaluate: undetermined", "decision", name, "row", row, "version_id", version)
	ev.status = http.StatusUnprocessableEntity
	ev.answer = problemBody(ev.status, codeUndetermined, "the table cannot be computed",
		map[string]any{"decision": name, "row": row, "version_id": version})
}

// run computes the answer of ev. q is the request core built for the caller (actor, kind, instant, id); rd reads one snapshot. The error
// is the database's or a fault of z0 itself; what the caller did wrong is a status of ev.
func (j *judge) run(ctx context.Context, rd z0.Reader, q z0.Request, ev *evaluation) error {
	b := ev.body
	dec, found, err := rd.Get("decision", ev.id)
	if err != nil || !found {
		return err
	}
	ev.decision = dec
	resource, vid := str(dec, "resource"), b.VersionID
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
		vid = str(dec, "active_version_id")
		if vid == "" {
			ev.undetermined(rowDefault, "")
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
	if !inForce {
		ev.version = v
	}
	raw, err := json.Marshal(v["table"])
	if err != nil {
		return err
	}
	cat := runningCatalogue()
	t, err := checkDecisionTable(cat, resource, raw)
	if err != nil {
		slog.Warn("evaluate: the table is not valid", "decision", str(dec, "name"), "version_id", vid, "error", err)
		ev.undetermined(rowDefault, vid)
		return nil
	}
	e := &evaluator{cat: cat, t: t, res: Resource{Name: "value table"}, anchor: "decision_version", req: q, cr: CredentialFrom(ctx)}
	if resource != "" {
		e.res, e.anchor = cat[resource], resource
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
			if records, err = j.stored(rd, e, ev, resource); err != nil || records == nil {
				return err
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

// asks sets what the request of the rows asks: the action of a permission table, as core would name it (an operation, or a move).
func (e *evaluator) asks(ev *evaluation, resource string, inForce bool) bool {
	action := ev.body.Action
	e.req.Resource, e.req.Op, e.req.Move, e.req.IncludeDeleted = e.res.Name, z0.OpPatch, "evaluate", false
	e.req.Old, e.req.New = nil, nil
	if resource == "" {
		return true
	}
	// list, create and restore have no stored record the version in force could be asked about
	if action == "read" || !slices.Contains(e.res.Actions, action) || inForce && slices.Contains([]string{"list", "create", "restore"}, action) {
		ev.bad("action: not an action that can be evaluated here")
		return false
	}
	switch op := z0.Op(action); op {
	case z0.OpGet, z0.OpList, z0.OpCreate, z0.OpUpdate, z0.OpPatch, z0.OpDelete, z0.OpRestore:
		e.req.Op, e.req.Move = op, ""
	default:
		e.req.Move = action
	}
	return true
}

// stored reads the record the request names and returns what the rows are judged on: for a write, the record it leaves (nothing changed
// but what the move sets) and the stored one. nil: no such record.
func (j *judge) stored(rd z0.Reader, e *evaluator, ev *evaluation, resource string) ([]map[string]any, error) {
	rec, found, err := rd.Get(resource, ev.body.RecordID)
	if err != nil {
		return nil, err
	}
	if !found {
		ev.refuse(http.StatusNotFound, "not_found", "no such record")
		return nil, nil
	}
	ev.resource, ev.record = resource, rec
	switch e.req.Op {
	case z0.OpGet:
		return []map[string]any{rec}, nil
	case z0.OpDelete:
		e.req.Old = rec
		return []map[string]any{rec}, nil
	}
	left := rec
	for _, m := range j.moves[resource] {
		if name, field, to := m.Target(); name == e.req.Move && to != "" {
			left = maps.Clone(rec)
			left[field] = to
		}
	}
	e.req.Old, e.req.New = rec, left
	return []map[string]any{left, rec}, nil
}

// known says the records of the body have no member the resource has not (a typo would be read as empty).
func (e *evaluator) known(ev *evaluation) bool {
	for _, rec := range []map[string]any{ev.body.Record, ev.body.Old, ev.body.New} {
		for k := range rec {
			if _, ok := e.res.Fields[k]; !ok && !slices.Contains(stamps, k) && !strings.HasPrefix(k, "_") {
				ev.bad("%q is not a field of %s", k, e.res.Name)
				return false
			}
		}
	}
	return true
}

// An evaluator judges the rows of one table for one request.
type evaluator struct {
	cat    Catalogue
	t      decisionTable
	res    Resource
	req    z0.Request
	cr     Credential
	anchor string    // the resource of the stored record an aggregate is asked on
	vid    string    // that record for a value table, which has none of its own
	rd     z0.Reader // nil: no data is read

	computed []z0.Input       // the inputs of the version in force, the caller's in place
	slot     *z0.Slot         // else the inputs as given
	lists    map[string][]any // the list inputs as given, which a row reads by in and not_in
}

// declared are the names of the inputs of the table, in order, and each with its value.
func (e *evaluator) declared() (names []string, values map[string]any) {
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
func (e *evaluator) inputs(ev *evaluation) bool {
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
		e.computed, err = z0.ParseInputs(boundRefs(b))
	}
	if err != nil { // the table was checked: only a literal of the caller's can fail
		ev.bad("%v", err)
		return false
	}
	return true
}

// supplied puts every input of the table as the body gives it in place of the computed one: nothing is computed from data.
func (e *evaluator) supplied(ev *evaluation, vid string) bool {
	names, values := e.declared()
	for name := range ev.body.Inputs {
		if !slices.Contains(names, name) {
			ev.bad("inputs/%s: not an input of the table", name)
			return false
		}
	}
	kinds := map[string]string{}
	e.slot, e.lists = &z0.Slot{Rec: map[string]any{"z0_yes": true}}, map[string][]any{}
	e.slot.Fields = []z0.FieldInfo{{Name: "z0_yes", Kind: "bool"}}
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
		e.slot.Fields = append(e.slot.Fields, z0.FieldInfo{Name: name, Kind: typ, Scale: 12})
		e.slot.Rec[name] = v
	}
	return true
}

// readerOf is the key of the first row that reads the input, else "default".
func (e *evaluator) readerOf(name string) string {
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
func (e *evaluator) kindOf(v any, kinds map[string]string) string {
	field := func(resource, name string) string {
		if resource == "" {
			return e.res.Fields[name].Kind
		}
		return e.cat[resource].Fields[name].Kind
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
				switch {
				case slot == "input":
					return kinds[f]
				case slot == "request" && f == "at":
					return "time"
				case slot == "request" && (f == "scopes" || f == "writers" || f == "amr"), slot == "actor" && f == "via":
					return "[]string"
				case slot == "request" && (f == "anonymous" || f == "internal"), slot == "actor" && (f == "present" || f == "direct"):
					return "bool"
				case slot == "request" && f == "auth_age":
					return "int"
				case slot == "request" || slot == "actor":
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
func (e *evaluator) given(when json.RawMessage) json.RawMessage {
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
func (e *evaluator) row(r Row, rec map[string]any) (tri, error) {
	env := factsOf(e.req, e.res, e.cr).env(e.res)
	env.Slots["record"] = z0.Slot{Fields: fieldInfos(e.res), Rec: rec}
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
func (e *evaluator) permission(records []map[string]any) (map[string]any, string, bool, error) {
	changed := factsOf(e.req, e.res, e.cr).changed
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
			case r.Then.Effect == deny && v == triTrue:
				return denied(r.Key)
			case r.Then.Effect == deny && v == triUnknown && unsureDeny == "":
				unsureDeny = r.Key
			case r.Then.Effect == allow && v == triTrue:
				if yes == "" {
					yes = r.Key
				}
				free = free || !r.Then.HasFields
				for _, name := range r.Then.Fields {
					given[name] = true
				}
			case r.Then.Effect == allow && v == triUnknown && unsureAllow == "":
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
func (e *evaluator) value() (map[string]any, string, bool, error) {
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
		if v == triTrue && (best < 0 || rank(i) < rank(best)) {
			best = i
		}
		if v == triUnknown && (unsure < 0 || rank(i) < rank(unsure)) {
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
