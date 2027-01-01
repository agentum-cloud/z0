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
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// evaluateDocs is the entry of the route in /openapi.json.
//
//go:embed evaluate_openapi.json
var evaluateDocs []byte

// EvaluateBody is what POST /decisions/{id}/evaluate takes. It computes a table and writes nothing. The table is the one in force, a saved version
// (version_id), or one that is not saved (table). A permission table is asked about a request: action, on the record that is stored (record_id) or on one that
// is made up (record), with the body that the request sends (new); a table of values takes inputs. facts are who asks, in place of the caller.
type EvaluateBody struct {
	VersionID string         `json:"version_id"`
	Table     any            `json:"table"`
	RecordID  string         `json:"record_id"`
	Record    map[string]any `json:"record"`
	Action    string         `json:"action"`
	New       map[string]any `json:"new"`
	Inputs    map[string]any `json:"inputs"`
	Facts     map[string]any `json:"facts"`
}

// The bodies of an evaluate, as a refusal says them to a caller who has read nothing else.
const (
	bodyStored = `{"record_id": "<id>", "action": "<action>"}`
	bodyMadeUp = `{"action": "<action>", "record": {"<field>": "<value>"}, "new": {"<field>": "<value>"}, "facts": {"$actor.id": "<id>", "$actor.owner": false, "$request.kind": "person"}}`
	bodyHow    = "a permission table is asked about a request, on a stored record: " + bodyStored + "; or on one that you make up, and for somebody else: " + bodyMadeUp +
		`; a table of values takes {"inputs": {"<input>": "<value>"}}; either is the one in force, or with "version_id" a saved version, or with "table" one that is not saved`
)

// Read is evaluate, core's read-only operation of decision: core asks the table of decision for the action evaluate on the decision first, then the body is read,
// the table that it names is found, and asked, all in one snapshot.
func (j *Judge) Read() model.ReadOp {
	var docs struct {
		Comment               string
		Body, Answer, Schemas map[string]any
	}
	if err := json.Unmarshal(evaluateDocs, &docs); err != nil {
		panic(err) // embedded
	}
	return model.ReadOp{Name: "evaluate", Summary: "Compute a decision table and write nothing", Comment: docs.Comment, Body: docs.Body, Answer: docs.Answer, Schemas: docs.Schemas,
		Outcomes: []model.Outcome{{Status: 422, Text: "it would read a field that the caller is not shown", Code: model.CodeNotShown},
			{Status: 422, Text: "it would read a list that the caller may not see whole", Code: model.CodeListNotShown}, {Status: 422, Text: "the table is not one that a save keeps", Code: model.CodeHookRefused}},
		Run: func(ctx context.Context, rd model.Reader, req model.Request, ask model.Asks, dec, raw model.Record) (model.Record, error) {
			body, err := evaluateBody(raw)
			if err != nil {
				return nil, err
			}
			return j.evaluate(ctx, rd, req, ask, dec, body)
		}}
}

func evaluateBody(raw model.Record) (body EvaluateBody, err error) {
	b, err := json.Marshal(raw)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err == nil {
		err = d.Decode(&body)
	}
	if err != nil {
		wrong := "the body is one JSON object with the members of an evaluation"
		if name, unknown := strings.CutPrefix(err.Error(), "json: unknown field "); unknown {
			wrong = name + " is no member of an evaluation"
		} else if typed, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && typed.Field != "" {
			wrong = fmt.Sprintf("%q is %s, and %s was sent", typed.Field, map[bool]string{true: "a text", false: "an object"}[typed.Type.Kind() == reflect.String], sentAs(typed.Value))
		}
		return body, bad("%s: %s", wrong, bodyHow)
	}
	for _, name := range []string{"facts", "record", "new", "table"} {
		if v, sent := raw[name]; sent && v == nil {
			return body, bad("%s is null: an object is required, or leave it out: %s", name, bodyHow)
		}
	}
	return body, nil
}

// bad is the refusal of a body that says something else than an evaluation.
func bad(format string, args ...any) error {
	return &model.Answer{Status: http.StatusBadRequest, Code: model.CodeInvalidBody, Detail: fmt.Sprintf(format, args...)}
}

// faulty is the refusal of a body for its faults, each at its place in the body.
func faulty(fs []model.FieldError) error {
	return &model.Answer{Status: http.StatusBadRequest, Code: model.CodeInvalidBody, Detail: fs[0].Detail, Members: map[string]any{"errors": itemsOf(fs)}}
}

// itemsOf is the member errors of an answer.
func itemsOf(fs []model.FieldError) []map[string]any {
	items := make([]map[string]any, len(fs))
	for i, f := range fs {
		items[i] = map[string]any{"field": f.Field, "code": f.Code, "detail": f.Detail}
	}
	return items
}

// maxSaid is the most faults of a table that an answer lists, as a refusal of its save does.
const maxSaid = 20

// An evaluation is one evaluate of a decision, computed in one snapshot.
type evaluation struct {
	j    *Judge
	ctx  context.Context
	rd   model.Reader
	req  model.Request // of the caller
	ask  model.Asks
	body EvaluateBody

	decision, resource string
	vid                string // the version that is computed: "" for a table that is not saved
	read               bool   // the caller reads the table that is computed
	t                  DecisionTable
	written, p         *Plan // the table, and the same with no value for what reads the request that a write cites, where none is cited

	eyes    *word         // what the application shows the caller of every record: nil of a record that they made up
	subject model.Request // who asks, as the body says it, else the caller
	cr      Credential
	found   model.Record // the record that the request finds, once it was read
	missing error        // who is tried is nobody that the caller may see ([evaluation.person])
	hookSet []string     // the fields that the rows read and the Hook of the application fills in at a write
	unvoted bool         // a count of votes compares them with a field that is not shown to the caller: whether others could approve is not said
}

// evaluate is the Run of [Judge.Read]. What is asked of the caller comes in one order, whatever is stored: whether they may read the table, or save one; whether the
// body says a request, and all that the rows read of who makes it; whether they could read by themselves what the rows read of the records; and the records at last.
// Law: Trial.trial_tells_only_seen
func (j *Judge) evaluate(ctx context.Context, rd model.Reader, req model.Request, ask model.Asks, dec model.Record, body EvaluateBody) (model.Record, error) {
	e := &evaluation{j: j, ctx: ctx, rd: rd, req: req, ask: ask, body: body, decision: versionlife.Str(dec, "name"), resource: versionlife.Str(dec, "resource")}
	table, err := e.table(dec)
	if err != nil {
		return nil, err
	}
	if err := e.shape(); err != nil {
		return nil, err
	}
	if table == nil {
		return nil, e.undetermined(defaultRow, ": no version is in force")
	}
	raw, err := json.Marshal(table)
	if err != nil {
		return nil, err
	}
	if e.t, err = checkSavedTable(j.cat, e.resource, raw); err != nil { // its bytes were measured at save: Marshal may write more of them
		slog.WarnContext(ctx, "evaluate: the table is not valid", "decision", e.decision, "version_id", e.vid)
		return nil, e.undetermined(defaultRow, "")
	}
	res := j.cat.Resources[e.resource]
	if e.resource == "" {
		res = model.Resource{Name: "value table"}
	}
	if e.p = Compile(j.cat, res, e.t.Table); e.p.Closed != "" {
		return nil, e.undetermined(defaultRow, "")
	}
	e.p.hand = true
	if err := e.who(); err != nil {
		return nil, err
	}
	if e.missing, err = e.person(); err != nil {
		return nil, err
	}
	e.uncited()
	if e.resource == "" {
		return e.value(dec, table)
	}
	return e.permission()
}

// table is the table that the body names, nil for a decision with no version in force.
func (e *evaluation) table(dec model.Record) (any, error) {
	b := e.body
	if b.Table != nil {
		if b.VersionID != "" {
			return nil, bad("version_id and table are each a table to compute: send one")
		}
		e.read = true
		return e.unsaved(dec)
	}
	vid := cmp.Or(b.VersionID, versionlife.Str(dec, "active_version_id"))
	if vid == "" {
		return nil, nil
	}
	v, found, err := e.rd.Get(model.ResDecisionVersion, vid)
	if err != nil {
		return nil, err
	}
	none := &model.Answer{Status: http.StatusNotFound, Code: model.CodeNotFound, Detail: "the decision has no such version"}
	if !found || v["decision_id"] != dec["id"] {
		return nil, none
	}
	e.vid = vid
	seen, err := e.sees(v)
	if err != nil {
		return nil, err
	}
	if e.read = seen == versionTable; e.read {
		return v["table"], nil
	}
	// the version in force answers the caller of their own request on a record that is there, as the request itself does; anything else is a trial of a rule
	switch {
	case b.VersionID != "" && seen == versionHidden: // it answers as one that is not there
		return nil, none
	case b.VersionID != "" || b.Facts != nil || b.Record != nil:
		return nil, &model.Answer{Status: http.StatusForbidden, Code: model.CodeForbidden, Detail: "a version is tried by whoever may read its table"}
	}
	return v["table"], nil
}

// What a get of a version shows the caller.
const (
	versionHidden = iota
	versionBare   // without its table
	versionTable
)

func (e *evaluation) sees(v model.Record) (int, error) {
	if e.ask.Allowed == nil { // (a test's: nobody's rules)
		return versionTable, nil
	}
	if err := e.ask.Allowed(model.Request{Resource: model.ResDecisionVersion, Op: model.OpGet, Old: v}); errors.Is(err, model.ErrForbidden) {
		return versionHidden, nil
	} else if err != nil {
		return versionHidden, err
	}
	masked, err := e.ask.Hidden(model.ResDecisionVersion, v)
	if err != nil || masked["table"] {
		return versionBare, err
	}
	return versionTable, nil
}

// unsaved is the table of the body as a save of it would keep it, for a caller who may save one. Its faults are those of the save.
func (e *evaluation) unsaved(dec model.Record) (any, error) {
	rec := model.StampCreate(model.Record{"decision_id": dec["id"], "table": model.NormalizeJSON(e.body.Table)}, model.StampOf(e.ctx))
	create := model.Request{Resource: model.ResDecisionVersion, Op: model.OpCreate, New: rec}
	if err := e.ask.Allowed(create); errors.Is(err, model.ErrForbidden) {
		return nil, &model.Answer{Status: http.StatusForbidden, Code: model.CodeForbidden, Detail: "a table that is not saved is tried by whoever may save it: a version of this decision"}
	} else if err != nil {
		return nil, err
	}
	create.At = e.req.At
	set, err := e.j.spec().Check(model.WithHooked(e.ctx, &model.Hooked{Reader: e.rd}), create, dec, rec)
	if err != nil {
		a := &model.Answer{Status: http.StatusUnprocessableEntity, Code: model.CodeHookRefused, Detail: err.Error()}
		if said := model.FieldErrors(err); len(said) > 0 {
			a.Detail, a.Members = said[0].Detail, map[string]any{"errors": itemsOf(said[:min(len(said), maxSaid)]), "errors_truncated": len(said) > maxSaid}
			if len(said) > 1 {
				a.Detail = fmt.Sprintf("%d fields are refused; see errors", len(said))
			}
		}
		return nil, a
	}
	if made, changed := set["table"]; changed {
		return made, nil
	}
	return rec["table"], nil
}

// shape says whether the body has what an evaluation of its table takes, whatever the table says.
func (e *evaluation) shape() error {
	b := e.body
	if e.resource == "" {
		if b.RecordID != "" || b.Record != nil || b.Action != "" || b.New != nil {
			return bad("a value table is evaluated with inputs, and with facts for somebody else")
		}
		return nil
	}
	res, known := e.j.cat.Resources[e.resource]
	if !known {
		return e.undetermined(defaultRow, "")
	}
	may := slices.Sorted(slices.Values(slices.AppendSeq(actions(res), maps.Keys(res.FileOps()))))
	may = slices.DeleteFunc(may, func(a string) bool { return a == string(model.OpList) }) // (what a list shows is the get's to say)
	switch {
	case b.Inputs != nil:
		return bad("the inputs of a permission table are computed: %s", bodyHow)
	case b.Action == "":
		return bad("action is required: %s", bodyHow)
	case !slices.Contains(may, b.Action):
		return bad("action: not an action that can be evaluated here: one of %s", strings.Join(may, ", "))
	case b.Action == string(model.OpCreate) && (b.RecordID != "" || b.Record != nil):
		return bad(`a create finds no record: {"action": "create", "new": {"<field>": "<value>"}}`)
	case b.Action != string(model.OpCreate) && (b.RecordID == "") == (b.Record == nil):
		return bad("either record_id or record is required, the record as it is before the request: %s", bodyHow)
	}
	m, declared := res.ActionByName(b.Action)
	switch op := model.Op(b.Action); {
	case op == model.OpCreate || op == model.OpUpdate || op == model.OpPatch || declared && (m.Any || len(m.Input) > 0):
		if b.New == nil {
			return faulty([]model.FieldError{{Field: "/new", Code: model.CodeRequired, Detail: "new: " + b.Action + ` takes what the request sends: {"new": {"<field>": "<value>"}}. An update empties what it leaves out, a patch keeps it`}})
		}
	case b.New != nil && !declared:
		return bad("new: %s takes nothing", b.Action)
	}
	return e.known()
}

// known makes the record that is made up as a stored one is: a value that is none of its field, and a member that is no field, are faults.
func (e *evaluation) known() error {
	if e.body.Record == nil {
		return nil
	}
	res := e.j.cat.Resources[e.resource]
	rec, faults := model.Record{}, []model.FieldError(nil)
	for _, name := range slices.Sorted(maps.Keys(e.body.Record)) {
		v := e.body.Record[name]
		typ, known := typeOf(res, name)
		switch {
		case strings.HasPrefix(name, "_"): // of a document that was read: its links, its controls
			continue
		case !known:
			faults = append(faults, model.FieldError{Field: "/record/" + model.PointerToken(name), Code: model.CodeUnknownField, Detail: fmt.Sprintf("%q is not a field of %s", name, e.resource)})
			continue
		case v == nil:
			rec[name] = v
			continue
		}
		if n, isNumber := v.(json.Number); isNumber && typ == model.Decimal { // a condition takes a number for one too
			v = n.String()
		}
		if text, isText := v.(string); isText && typ != model.Int && typ != model.Bool { // one that a write would bring into the form
			if made, ok := model.ParamValue(typ, text); ok {
				v = made
			}
		}
		if rec[name] = v; !model.Types[typ].Check(v) {
			faults = append(faults, model.FieldError{Field: "/record/" + name, Code: model.CodeWrongType, Detail: fmt.Sprintf("record/%s is not %s", name, model.Types[typ].Form)})
		}
	}
	if faults != nil {
		return faulty(faults)
	}
	e.body.Record = rec
	return nil
}

// typeOf is the type of a field of res, or of a system field.
func typeOf(res model.Resource, name string) (model.Type, bool) {
	if f, declared := res.Field(name); declared {
		return f.Type, true
	}
	if name == "id" {
		return model.Ref, true
	}
	i := slices.IndexFunc(FieldsOf(res), func(f condition.Field) bool { return f.Name == name })
	if !isSystem(name) || i < 0 {
		return 0, false
	}
	for t, of := range model.Types {
		if of.Name == FieldsOf(res)[i].Kind {
			return t, true
		}
	}
	return 0, false
}

// sentAs is what a JSON value is called by its kind, as the decoder names it.
func sentAs(kind string) string {
	switch kind {
	case "string":
		return "a text"
	case "array":
		return "a list"
	case "bool":
		return "true or false"
	}
	return "a " + kind
}

// undetermined answers that the row cannot be computed; why, when it is known, is what is missing.
func (e *evaluation) undetermined(row model.RowName, why string) *model.Answer {
	slog.WarnContext(e.ctx, "evaluate: undetermined", "decision", e.decision, "row", row.Key, "version_id", e.vid)
	return &model.Answer{Status: http.StatusUnprocessableEntity, Code: model.CodeUndetermined, Detail: "the table cannot be computed" + why,
		Members: e.named(map[string]any{"decision": e.decision}, row)}
}

// named is the answer b with the row that decided it, as the 403 names one, and the version that has the row.
func (e *evaluation) named(b map[string]any, row model.RowName) map[string]any {
	b["row"] = row.Key
	if row.Title != "" {
		b["row_title"] = row.Title
	}
	if e.vid != "" {
		b["version_id"] = e.vid
	}
	if len(e.hookSet) > 0 {
		b["hook_set"] = e.hookSet
	}
	return b
}

// A fact is one that a body may give of who asks: its example, for a refusal that asks for it, what it takes, and how it is put in the request the rows are
// judged on. put is false for a value that is none of them.
type fact struct {
	name, example, takes string
	put                  func(q *model.Request, cr *Credential, v any) bool
}

// text puts a string, orNull a string or, for a null, nothing (there is none), and texts a list of strings.
func orNull(put func(*model.Request, *Credential, any) bool) func(*model.Request, *Credential, any) bool {
	return func(q *model.Request, cr *Credential, v any) bool { return v == nil || put(q, cr, v) }
}
func text(in func(q *model.Request, cr *Credential, s string), among ...string) func(*model.Request, *Credential, any) bool {
	return func(q *model.Request, cr *Credential, v any) bool {
		s, ok := v.(string)
		if ok = ok && (len(among) == 0 || slices.Contains(among, s)); ok {
			in(q, cr, s)
		}
		return ok
	}
}
func texts(in func(q *model.Request, cr *Credential, l []string)) func(*model.Request, *Credential, any) bool {
	return func(q *model.Request, cr *Credential, v any) bool {
		all, ok := v.([]any)
		out := make([]string, 0, len(all))
		for _, one := range all {
			if s, isText := one.(string); isText {
				out = append(out, s)
			}
		}
		if !ok || len(out) != len(all) {
			return false
		}
		in(q, cr, out)
		return true
	}
}

// facts are those of [Facts], but the action and the instant, which the body and the moment say.
var facts = []fact{
	{"$actor.id", `"<id>"`, "the id of whoever asks, or null for nobody, a visitor,", orNull(text(func(q *model.Request, _ *Credential, s string) { q.Actor = s }))},
	{"$actor.owner", "false", "true or false, or null when nobody knows", func(_ *model.Request, cr *Credential, v any) bool {
		is, ok := v.(bool)
		if ok {
			cr.Owner = &is
		}
		return ok || v == nil
	}},
	{"$actor.via", "[]", "a list of the ids of the agents and the apps between, empty for none", texts(func(q *model.Request, _ *Credential, l []string) { q.Via = model.Chain(l...) })},
	{"$request.kind", `"person"`, "one of " + strings.Join(Kinds, ", "), text(func(q *model.Request, _ *Credential, s string) {
		if q.Kind = model.Kind(s); s == kindUnknown {
			q.Kind = model.KindUnknown
		}
	}, Kinds...)},
	{"$request.token", `"access"`, "one of " + strings.Join(TokenKinds, ", ") + ", or null for none", orNull(text(func(_ *model.Request, cr *Credential, s string) { cr.Kind, cr.Held = s, true }, TokenKinds...))},
	{"$request.scopes", "[]", "a list of scopes", texts(func(_ *model.Request, cr *Credential, l []string) { cr.Scopes, cr.Held = l, true })},
	{"$request.amr", "[]", "a list of the methods of the sign-in", texts(func(_ *model.Request, cr *Credential, l []string) { cr.AMR = l })},
	{"$request.auth_age", "60", "the seconds since the sign-in, or null for none", func(q *model.Request, cr *Credential, v any) bool {
		n, ok := v.(json.Number)
		age, err := n.Int64()
		if ok && err == nil && age >= 0 && age <= 1<<31 {
			cr.AuthTime = q.At.Add(-time.Duration(age) * time.Second)
			return true
		}
		return v == nil
	}},
	{"$request.anonymous", "false", "true for a visitor, whose $actor.id is null, or false", func(q *model.Request, _ *Credential, v any) (ok bool) {
		q.Anonymous, ok = v.(bool)
		return ok
	}},
	{"$request.handler", `""`, `the name of a module, or "" for none`, text(func(q *model.Request, _ *Credential, s string) { q.Handler = s })},
	{"$request.approval_request", "null", "the id of an approval_request, or null for none", orNull(text(func(q *model.Request, _ *Credential, s string) { q.Approval = s }))},
	{"$request.writers", "[]", "a list of the ids of whoever wrote the record", texts(func(q *model.Request, _ *Credential, l []string) {
		for _, id := range l {
			q.Writers = append(q.Writers, model.Author{Actor: id})
		}
	})},
}

// example is the facts that the table reads, as a body gives them.
func example(read map[string]bool) string {
	var members []string
	for _, f := range facts {
		if read[f.name] || f.name == "$actor.id" {
			members = append(members, fmt.Sprintf("%q: %s", f.name, f.example))
		}
	}
	return "{" + strings.Join(members, ", ") + "}"
}

// who is the subject of the evaluation: who asks, as the facts of the body say it, in the place of the caller. Nothing of the caller is left then. Without facts the
// caller asks. That every fact that is read is said, and no other, is [evaluation.whole].
func (e *evaluation) who() (err error) {
	c := e.req
	if e.body.Facts == nil {
		e.subject = model.Request{Actor: c.Actor, Via: c.Via, Kind: c.Kind, Anonymous: c.Anonymous, Handler: c.Handler, At: c.At, ID: c.ID}
		e.cr, err = credentialFor(e.ctx, e.rd, c.Actor, e.p.owner)
		return err
	}
	q, cr, faults := model.Request{At: c.At, ID: c.ID}, Credential{}, []model.FieldError(nil)
	said := e.body.Facts
	for _, name := range slices.Sorted(maps.Keys(said)) {
		if !slices.ContainsFunc(facts, func(f fact) bool { return f.name == name }) {
			faults = append(faults, model.FieldError{Field: "/facts/" + model.PointerToken(name), Code: model.CodeUnknownFact,
				Detail: fmt.Sprintf("facts/%s: no fact of who asks (the action is a member of its own, action, and the instant is now)", name)})
		}
	}
	for _, f := range facts {
		if v, ok := said[f.name]; ok && !f.put(&q, &cr, v) {
			faults = append(faults, model.FieldError{Field: "/facts/" + f.name, Code: model.CodeWrongType, Detail: fmt.Sprintf("facts/%s: %s is required", f.name, f.takes)})
		}
	}
	if q.Anonymous && q.Actor != "" {
		faults = append(faults, model.FieldError{Field: "/facts/$request.anonymous", Code: model.CodeWrongType,
			Detail: "facts/$request.anonymous: it is true of a visitor, whose $actor.id is null, and of nobody else"})
	}
	if faults != nil {
		return faulty(faults)
	}
	// nobody is a visitor, whom only a row marked for them lets in, but a module that writes as itself, or where the body says that they are none (an app with no sign-in)
	if _, ok := said["$request.anonymous"]; !ok {
		q.Anonymous = q.Actor == "" && q.Handler == ""
	}
	e.subject, e.cr = q, cr
	return nil
}

// uncited puts no value in the place of each input that reads the request that a write cites, where none is cited: it has none for the write either, and nobody
// needs to see the votes for that.
// Law: Trial.uncited_votes_are_not_read
func (e *evaluation) uncited() {
	e.written = e.p
	if e.subject.Approval != "" || len(e.p.cited.inputs) == 0 {
		return
	}
	inputs := slices.Clone(e.p.rows[0].inputs)
	for i, in := range inputs {
		if e.p.cited.inputs[in.Name] {
			inputs[i].Value = condition.Value{Kind: condition.Nil}
		}
	}
	blank := *e.p
	blank.rows = slices.Clone(e.p.rows)
	for i := range blank.rows {
		blank.rows[i].inputs = inputs
	}
	e.p = &blank
}

// inputs are those that a row is judged with, none for a table of no row.
func (e *evaluation) inputs() []condition.Input {
	if len(e.p.rows) == 0 {
		return nil
	}
	return e.p.rows[0].inputs
}

// reached are the rows that may judge one of the actions, or the get that shows the record; every row of a table of values.
func (e *evaluation) reached(actions []string) (rows []int) {
	actions = append(slices.Clone(actions), string(model.OpGet))
	for i := range e.p.rows {
		if e.resource == "" || slices.ContainsFunc(actions, func(a string) bool { may, _ := actionIs(e.p.rows[i].when, a); return may }) {
			rows = append(rows, i)
		}
	}
	return rows
}

// reads are the facts, by their names, and the fields of the record that the rows read, through the inputs that they reach too.
func (e *evaluation) reads(rows []int) (said, fields map[string]bool) {
	said, fields = map[string]bool{}, map[string]bool{}
	seen, inputs := map[string]bool{}, e.declared()
	var name func(name string, top bool)
	name = func(n string, top bool) {
		slot, field, bound := strings.Cut(strings.TrimPrefix(n, "$"), ".")
		switch {
		case !bound:
			if top { // (else a field of the records that a list reads)
				fields[n] = true
			}
		case n == "$actor.present":
			said["$actor.id"] = true
		case slot == "request" && field == handlerRef:
			said["$request.handler"] = true
		case slot == "actor" || slot == "request":
			said[n] = true
		case slot == condition.InputSlot:
			if i := slices.IndexFunc(inputs, func(in condition.Input) bool { return in.Name == field }); i >= 0 && !seen[field] {
				seen[field] = true
				eachValueName(inputs[i].Value, name)
			}
		default: // old, new, record
			fields[field] = true
		}
	}
	for _, i := range rows {
		if r := e.p.rows[i]; r.when != nil {
			eachName(*r.when, name)
		}
		if e.resource == "" {
			for _, v := range e.t.Values[i] {
				if term, isTerm := v.(condition.Value); isTerm {
					eachValueName(term, name)
				}
			}
		}
	}
	return said, fields
}

// declared are the inputs of the table as they are written.
func (e *evaluation) declared() []condition.Input {
	return (&Evaluator{t: e.t}).declared()
}

// whole is the faults of a body that leaves out what the rows read, or says of who asks what they do not: so that no answer is of one person with the rights of another,
// and none seems to hang on what it does not. sets are the fields that the request writes: whether one changes is read of the record too.
// Law: Trial.nothing_unsaid
func (e *evaluation) whole(rows []int, sets []string) error {
	read, fields := e.reads(rows)
	var faults []model.FieldError
	if e.body.Facts != nil {
		for _, f := range facts {
			_, said := e.body.Facts[f.name]
			who := f.name == "$actor.id" || f.name == "$request.anonymous" && e.subject.Actor == "" // who it is is always said, and nobody is a visitor or none
			switch at := "/facts/" + f.name; {
			case !said && (read[f.name] || f.name == "$actor.id"):
				faults = append(faults, model.FieldError{Field: at, Code: model.CodeRequired, Detail: fmt.Sprintf(`facts/%s: %s is required: this table reads {"facts": %s}`, f.name, f.takes, example(read))})
			case said && !read[f.name] && !who:
				faults = append(faults, model.FieldError{Field: at, Code: model.CodeNotRead, Detail: fmt.Sprintf(`facts/%s: nothing here reads it: this table reads {"facts": %s}`, f.name, example(read))})
			}
		}
	} else if e.resource != "" && read["$request.writers"] && e.body.Action != string(model.OpCreate) && e.body.Action != string(model.OpGet) { // no get shows who wrote a record, and to these two it is NULL
		faults = append(faults, model.FieldError{Field: "/facts/$request.writers", Code: model.CodeRequired,
			Detail: fmt.Sprintf(`facts/$request.writers: who wrote the record is shown to nobody, so say it: {"facts": %s}`, example(read))})
	}
	if e.body.Record != nil {
		for _, f := range sets {
			fields[f] = true
		}
		for _, f := range slices.Sorted(maps.Keys(fields)) {
			if _, said := e.body.Record[f]; !said {
				faults = append(faults, model.FieldError{Field: "/record/" + f, Code: model.CodeRequired, Detail: fmt.Sprintf("record/%s is required, null where it is empty: the table reads it, or the request sets it", f)})
			}
		}
	}
	if faults != nil {
		return faulty(faults)
	}
	return nil
}

// shown is the premise of a trial: all that it reads of the records is what the caller says, a field that their own get shows on every record, or a list that they could
// make, by the rows in force. It is asked of the rows and of the facts alone, before any record is read, so the refusal says nothing of one.
// Law: Trial.stop_in_every_world
func (e *evaluation) shown(rows []int, sets []string) error {
	of := FactsOf(e.p.res, model.Request{Actor: e.subject.Actor, Via: e.subject.Via, Kind: e.subject.Kind, Anonymous: e.subject.Anonymous, Handler: e.subject.Handler,
		Approval: e.subject.Approval, Writers: e.subject.Writers, At: e.subject.At}, e.cr)
	w := &word{sight: sight{j: e.j, ctx: e.ctx, rd: e.rd, tried: &of, req: model.Request{Actor: e.req.Actor, Via: e.req.Via, Kind: e.req.Kind, Anonymous: e.req.Anonymous, Handler: e.req.Handler,
		At: e.req.At, ID: e.req.ID, Resource: e.resource, Op: model.OpGet}, made: e.body.RecordID == ""}, run: e.p, inputs: map[string]bool{}}
	if e.resource != "" && !w.made {
		var err error
		if _, w.p, err = e.j.inForce(e.rd, e.resource); err != nil {
			return err
		}
		if w.cr, err = credentialFor(e.ctx, e.rd, e.req.Actor, w.p != nil && w.p.owner); err != nil {
			return err
		}
	}
	if !w.made {
		e.eyes = w
	}
	for _, i := range rows {
		type read struct {
			at   string
			told func(w *word) (bool, error)
		}
		var reads []read
		for _, part := range e.p.rows[i].parts() {
			reads = append(reads, read{part.at, func(w *word) (ok bool, err error) {
				ok = true
				part.node.Atoms(func(a *condition.Node) {
					if ok && err == nil {
						ok, err = w.told(a)
					}
				})
				return ok, err
			}})
		}
		if e.resource == "" {
			for _, o := range e.t.Outputs {
				if term, isTerm := e.t.Values[i][o.Name].(condition.Value); isTerm {
					reads = append(reads, read{fmt.Sprintf("/rows/%d/then/%s", i, model.PointerToken(o.Name)), func(w *word) (bool, error) { return w.value(term) }})
				}
			}
		}
		for _, r := range reads {
			ok, err := r.told(w)
			if err != nil {
				return err
			}
			if ok {
				continue
			}
			mine := *w // the same with a record of the caller's own words: what still stops it is a list
			mine.made, mine.inputs = true, map[string]bool{}
			if ok, err = r.told(&mine); err != nil {
				return err
			}
			if ok {
				return e.hides(r.at, model.CodeNotShown, "a condition of this table reads a field that the application does not show you on every record: give a sample, a record that you make up (record)")
			}
			return e.hides(r.at, model.CodeListNotShown, "a condition of this table reads a list of records that you may not see whole, so nobody can tell you what it says: a sample does not help")
		}
	}
	if w.made {
		return nil
	}
	if e.resource != "" { // what the votes are compared with, which no condition of e.p reads: it stops no answer but the word that others could approve
		for _, i := range rows {
			if when := e.written.rows[i].when; when != nil {
				own, _, _ := readsOf(when, e.written.rows[i].inputs, model.OpGet)
				for _, f := range own {
					no, err := w.hidden(f)
					if err != nil {
						return err
					}
					e.unvoted = e.unvoted || no
				}
			}
		}
	}
	for _, f := range sets {
		if no, err := w.hidden(f); err != nil {
			return err
		} else if no {
			at := "/new"
			if _, sent := e.body.New[f]; sent {
				at += "/" + f
			}
			return e.hides(at, model.CodeNotShown, "the request sets a field that the application does not show you on every record, and whether it changes would tell what is in it: give a sample, a record that you make up (record)")
		}
	}
	return nil
}

// only leaves the rows in the plan, which were asked about, and no other: none of the rest may match the request, and nothing is read for it.
// Law: Trial.trial_tells_only_seen
func (e *evaluation) only(rows []int) {
	of := func(p *Plan) *Plan {
		some := *p
		some.rows = make([]planRow, len(rows))
		for k, i := range rows {
			some.rows[k] = p.rows[i]
		}
		return &some
	}
	e.p, e.written = of(e.p), of(e.written)
	reads := citations(e.written.rows).reads // (of the table as it is written: where no vote is cited, the inputs that count them are blank in e.p)
	e.p.cited.reads, e.written.cited.reads = reads, reads
}

// hides is the refusal of a trial that would read what the caller may not: at is the condition in the table, or the member of the body.
func (e *evaluation) hides(at, code, detail string) error {
	members := map[string]any{"field": at}
	if e.read && e.vid != "" { // the version that has the place
		members["version_id"] = e.vid
	}
	return &model.Answer{Status: http.StatusUnprocessableEntity, Code: code, Detail: detail, Members: members}
}

// untold is err, a refusal that says what the table reads, as whoever may not read the table is told of it: that it cannot be computed for them, and not why.
func (e *evaluation) untold(err error) error {
	if _, says := errors.AsType[*model.Answer](err); says && !e.read {
		return e.undetermined(defaultRow, "")
	}
	return err
}

// person says the caller sees who is tried on a stored record: themselves, nobody, or somebody whose own record, in a resource whose records act, a get of theirs
// shows. A hidden one and one there is not answer alike. Of one who is there the id is that of their record, however it was typed.
func (e *evaluation) person() (missing, err error) {
	id := e.subject.Actor
	if e.body.Facts == nil || id == "" || id == e.req.Actor || e.ask.Get == nil { // (a test's: nobody's rules)
		return nil, nil
	}
	for _, name := range slices.Sorted(maps.Keys(e.j.cat.Resources)) {
		if !e.j.cat.Resources[name].Actor {
			continue
		}
		rec, found, err := e.ask.Get(name, id)
		if err != nil {
			return nil, err
		}
		if found && model.IsLive(rec) {
			e.subject.Actor = versionlife.Str(rec, "id")
			return nil, nil
		}
	}
	if e.body.RecordID == "" {
		return nil, nil
	}
	return &model.Answer{Status: http.StatusNotFound, Code: model.CodeNotFound, Members: map[string]any{"field": "/facts/$actor.id"},
		Detail: "facts/$actor.id: nobody that you may see has this id: try it on a record that you make up (record)"}, nil
}

// record is the record that the request finds: the one made up, or the stored one that a get of the caller shows, with nothing in it that the application does not show them on
// every record. What is judged is this copy, so what the premise forgot would make an answer wrong, and tell nothing.
// Law: Trial.trial_tells_only_seen
func (e *evaluation) record() (model.Record, error) {
	if rec := e.body.Record; rec != nil {
		if rec["id"] == nil {
			rec["id"] = model.NewID()
		}
		e.found = rec
		return rec, nil
	}
	if e.p.res.Unstored { // no record of it is anywhere
		return nil, model.ErrNotFound
	}
	rec, found, err := e.ask.Get(e.resource, e.body.RecordID)
	if err != nil {
		return nil, err
	}
	gone := e.body.Action == string(model.OpRestore) || e.body.Action == string(model.OpErase) // they find a deleted one
	if !found || model.IsLive(rec) == gone {
		return nil, model.ErrNotFound
	}
	e.found = model.Record{}
	rec = maps.Clone(rec)
	for _, f := range e.p.res.FileFields() { // a file that it has not got is absent: where the caller is shown the field, that is said
		if _, has := rec[f.Name]; !has {
			rec[f.Name] = nil
		}
	}
	for name, v := range rec {
		no := name == model.WritersField
		if !no && name != "id" {
			if no, err = e.eyes.hidden(name); err != nil {
				return nil, err
			}
		}
		if !no {
			e.found[name] = v
		}
	}
	return e.found, nil
}

// permission is what the table says of the request of the body: the judge of the engine is asked as every write asks it, with this table in the place of the one in force.
func (e *evaluation) permission() (model.Record, error) {
	b, res := e.body, e.p.res
	as := func(q model.Request) model.Request { // the request as the subject makes it
		s := e.subject
		q.Actor, q.Via, q.Kind, q.Anonymous, q.Handler, q.Approval, q.At, q.ID = s.Actor, s.Via, s.Kind, s.Anonymous, s.Handler, s.Approval, s.At, s.ID
		if b.Facts != nil && q.Old != nil { // NULL at a create, a get and a list, as in the request itself
			q.Writers = s.Writers
		}
		return q
	}
	in := source{decision: e.decision, version: e.vid}
	t := model.Trial{Op: model.OpPatch, New: b.New, By: model.Actor{ID: e.subject.Actor, Via: e.subject.Via, Kind: e.subject.Kind, Anonymous: e.subject.Anonymous, Handler: e.subject.Handler},
		Judge: func(_ context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
			req = as(req)
			return e.p.answerNaming(rd, in, req, e.cr, false, func(w *model.Why, holds func(model.Cond) (bool, error)) error { return e.name(rd, req, w, holds) })
		},
		Waits: func(_ context.Context, _ model.Reader, req model.Request, rec model.Record, _ string, holds func(model.Cond) (bool, error)) (bool, error) {
			req = as(req)
			if e.unvoted || req.Actor == "" || req.Anonymous || !e.p.cited.reads || e.p.cited.odd {
				return false, nil
			}
			// (made: each field that the votes are compared with was told to the caller, by e.unvoted)
			w := &word{sight: sight{p: e.written, req: req, cr: e.cr, holds: holds, made: true}, rec: rec, inputs: map[string]bool{}}
			if err := w.approved(); err != nil {
				return false, err
			}
			return w.run.passes(w.runs, e.cr, holds)
		},
		Reads: func(actions, sets []string) error {
			rows := e.reached(actions)
			if err := e.untold(e.whole(rows, sets)); err != nil {
				return err
			}
			if err := e.untold(e.shown(rows, sets)); err != nil {
				return err
			}
			if e.read && !slices.Contains([]model.Op{model.OpGet, model.OpDelete, model.OpRestore, model.OpErase}, model.Op(actions[0])) {
				_, fields := e.reads(rows)
				for _, f := range res.Fields {
					if f.HookSet && fields[f.Name] {
						e.hookSet = append(e.hookSet, f.Name)
					}
				}
			}
			e.only(rows)
			return e.missing
		},
		Record: e.record}
	switch op := model.Op(b.Action); op {
	case model.OpGet, model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore, model.OpErase:
		t.Op = op
	default:
		t.Action = b.Action
	}
	out, err := e.ask.Try(e.resource, t)
	if err != nil {
		return nil, err
	}
	ans, row := model.Record{"effect": allow}, defaultRow
	if ref := out.Refusal; ref != nil {
		ans["effect"] = deny
		why := ref.Why
		if why != nil {
			row = model.RowName{Key: why.Row, Title: why.RowTitle}
		}
		if ref.Cause != nil || why != nil && why.Code == model.CodeUndetermined {
			no := e.undetermined(row, "")
			if ref.Approvable {
				no.Members["approvable"] = true
			}
			return nil, no
		}
		if why != nil && why.Near != nil && e.read {
			ans["near"] = why.Near.Members()
		}
		if ref.Approvable {
			ans["approvable"] = true
		}
	} else if row, err = e.winner(as(out.Asked)); err != nil {
		return nil, err
	}
	if m, _ := res.ActionByName(b.Action); out.Stuck {
		ans["state"] = map[string]any{"field": m.Field, "value": e.found[m.Field], "from": m.From}
	}
	fields := []string{}
	for _, name := range e.p.maskNames() {
		if out.Shown && !out.Hidden[name] && !unshown(res, name) {
			fields = append(fields, name)
		}
	}
	ans["fields"] = fields
	return e.named(ans, row), nil
}

// winner is the allow row that lets the request through, on the record that it leaves, else on the one that it finds.
func (e *evaluation) winner(req model.Request) (model.RowName, error) {
	holds := on(e.rd, req.Resource, e.inHand(req))
	if req.Op != model.OpGet && req.Old == nil && req.New == nil { // an upload, which is asked of no record: a row that some record meets lets it through
		holds = func(model.Cond) (bool, error) { return true, nil }
	}
	return e.p.firstAllow(req, e.cr, holds)
}

// inHand is the record that req leaves, else the one that it finds.
func (e *evaluation) inHand(req model.Request) model.Record {
	if req.New != nil {
		return req.New
	}
	return e.found
}

// on judges a condition on the record rec in hand, nil for a reader that cannot.
func on(rd model.Reader, resource string, rec model.Record) func(model.Cond) (bool, error) {
	hand, ok := rd.(handReader)
	if !ok || rec == nil {
		return nil
	}
	return func(c model.Cond) (bool, error) { return hand.HoldsOn(resource, rec, c) }
}

// name names the allow row that the request came nearest to, as [Judge.name] does for a 403. All that the rows read was told to the caller before ([evaluation.shown]), so every
// condition is judged. A request that is refused before its record is looked at is told of that record too.
func (e *evaluation) name(rd model.Reader, req model.Request, w *model.Why, holds func(model.Cond) (bool, error)) error {
	if holds == nil {
		holds = on(rd, req.Resource, e.inHand(req))
	}
	near, err := e.p.nearest(req, e.cr, FactsOf(e.p.res, req, e.cr).changed, holds, func(*condition.Node, []condition.Input) (bool, error) { return true, nil })
	if near != nil {
		near.Version = e.vid
	}
	w.Near = near
	return err
}

// value is what a table of values gives. The one in force is a function of the application that its owners let the caller ask, so what it counts is its own to
// tell; any other table, and one asked for somebody else, reads only what the caller could.
func (e *evaluation) value(dec model.Record, table any) (model.Record, error) {
	v := &Evaluator{cat: e.j.cat, t: e.t, res: e.p.res, anchor: model.ResDecisionVersion, req: e.subject, cr: e.cr, rd: e.rd, vid: e.vid}
	v.req.Resource, v.req.Op, v.req.Action = v.res.Name, model.OpPatch, "evaluate"
	if err := v.inputs(e.inputs(), e.body.Inputs); err != nil {
		return nil, err
	}
	rows := e.reached(nil)
	if e.body.Facts != nil {
		if err := e.whole(rows, nil); err != nil {
			return nil, err
		}
	}
	function := e.body.VersionID == "" && e.body.Table == nil && e.body.Facts == nil
	if !function {
		if err := e.shown(rows, nil); err != nil {
			return nil, err
		}
	}
	ans, row, determined, err := v.value()
	switch {
	case err != nil:
		return nil, err
	case !determined:
		return nil, e.undetermined(row, "")
	}
	if e.body.VersionID == "" && e.body.Table == nil {
		versionlife.Evaluated(e.ctx, versionlife.Str(dec, "id"), e.vid, table)
	}
	return e.named(ans, row), nil
}

// An Evaluator judges the rows of one table of values for one request.
type Evaluator struct {
	cat    App
	t      DecisionTable
	res    model.Resource
	req    model.Request
	cr     Credential
	anchor string       // the resource of the stored record an aggregate is asked on
	vid    string       // that record for a value table, which has none of its own
	rd     model.Reader // nil: no data is read

	computed []condition.Input // the inputs of the table, with a literal in the place of each that the caller gives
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

// article is the type typ named with its article, as a message says it: "an id", "an int", "a time".
func article(typ string) string {
	if strings.IndexAny(typ, "aeiou") == 0 {
		return "an " + typ
	}
	return "a " + typ
}

// inputs puts what the caller gives in the inputs list of the table: exactly those that have a type.
func (e *Evaluator) inputs(list []condition.Input, given map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if _, ok := e.t.Params[name]; !ok {
			return bad("inputs/%s: not an input the caller gives", name)
		}
	}
	list = slices.Clone(list)
	for i, in := range list {
		if typ, param := e.t.Params[in.Name]; param {
			v, sent := given[in.Name]
			if !sent || !model.FitsParam(typ, v) {
				return faulty([]model.FieldError{{Field: "/inputs/" + in.Name, Code: model.CodeRequired, Detail: fmt.Sprintf("inputs/%s: %s is required", in.Name, article(typ))}})
			}
			list[i].Value = literal(kindOf(typ), v)
		}
	}
	if len(list) == 0 {
		return nil
	}
	if _, err := e.kinds(list); err != nil { // the table was checked: only a literal of the caller's can fail
		return bad("%v", err)
	}
	e.computed = list
	return nil
}

// env is what a row reads of the record rec: the facts of the request, the record in hand, the inputs and the resources they read.
func (e *Evaluator) env(rec map[string]any) condition.Env {
	env := FactsOf(e.res, e.req, e.cr).env(e.res)
	inHand(env, e.res, rec)
	env = withRelated(env, e.cat, e.computed)
	env.Inputs = e.computed
	return env
}

// row judges one row on rec. A row that reads records is asked of the version of the table, which is stored, or of no record at all for a table that is not saved.
func (e *Evaluator) row(r Row, rec map[string]any) (model.Tri, error) {
	if holds := on(e.rd, e.anchor, model.Record{}); e.vid == "" && r.When != nil && holds != nil {
		when, err := parseWhen(r.When)
		if err != nil {
			return model.TriUnknown, err
		}
		c, err := when.Bind(e.env(rec))
		if err != nil {
			return model.TriUnknown, err
		}
		if v, ok := model.ConstOf(c); ok {
			return v, nil
		}
		return triOn(holds, c)
	}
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
			// A whole term may still exceed the signed range of its declared output.
			// Check the result here, not the intermediate decimal arithmetic.
			if o.Type == "int" && !model.FitsParam(o.Type, v) {
				return nil, false, nil
			}
		}
		out[o.Name] = v
	}
	return out, true, nil
}

// value is a value table. FIRST: the first row that is true, and no row before it may be unjudgeable. PRIORITY: the true row whose value
// ranks first, and no row that cannot be judged may rank before it. No true row and none unjudgeable: the default; without one, or with a
// row that cannot be judged, undetermined.
func (e *Evaluator) value() (map[string]any, model.RowName, bool, error) {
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
			return nil, defaultRow, false, err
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
		return nil, e.t.Rows[unsure].name(), false, nil
	case best >= 0:
		outs, computed, err := e.outputs(best)
		return map[string]any{"outputs": outs}, e.t.Rows[best].name(), computed, err
	case e.t.Default != nil:
		return map[string]any{"outputs": e.t.Default}, defaultRow, true, nil
	}
	return nil, defaultRow, false, nil
}
