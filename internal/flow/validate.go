// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The codes of the save check. Every fault is a model.FieldError whose Field is the JSON Pointer into the record ("/definition/steps/1/wait/until");
// one answer holds every fault, not the first.
const (
	faultInvalidJSON   = condition.FaultInvalidJSON
	faultDuplicateKey  = condition.FaultDuplicateKey
	faultUnknownKey    = condition.FaultUnknownKey
	faultWrongType     = condition.FaultWrongType // a member that is missing, empty or of the wrong JSON type
	faultTooLarge      = condition.FaultTooLarge
	faultBadName       = condition.FaultBadName
	faultBadDuration   = condition.FaultBadDuration
	faultSchema        = "schema" // a member that is allowed only with another one
	faultDuplicateName = "duplicate_name"
	faultNotSupported  = "not_supported"
)

const (
	maxBytes = 256 << 10
	maxSteps = 100
	// maxEachSteps is the most steps in the body of an each.
	maxEachSteps = 16
	// MaxWait is the longest a wait lasts.
	MaxWait = 90 * 24 * time.Hour
	base    = "/definition"
)

var (
	nodeName  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	reference = regexp.MustCompile(`^\$(input|item|steps\.([a-z][a-z0-9_]*))\.([a-z][a-z0-9_]*)$`)
	outputRef = regexp.MustCompile(`^\$response\.body#/([a-z][a-z0-9_]*(?:/[a-z][a-z0-9_]*)?)$`) // a field of the answer, or one of the outputs of a table: outputs/<name>
	// callMembers are what a step that calls an operation has; a delay and a wait have none of them.
	callMembers = []string{"operationId", "parameters", "requestBody", "outputs", "compensate", "expect"}
	// Expectable are the refusals of a state that a step may list in expect: never a 401, a 403 or a 404.
	Expectable = []string{model.CodeActionRefused, model.CodeUniqueConflict, model.CodePreconditionFailed}
)

type checker struct {
	c        *catalogue
	decision func(name string) (id string, ok bool) // the table a name or an id says, when the caller may read it
	errs     []model.FieldError
	slots    map[string][]condition.Field // what a condition and a reference may read: "input", and "steps.<id>" of the steps before
	steps    map[string]bool              // step ids already taken, true for a computation
	event    string                       // the trigger's type
	on       model.Resource               // its resource
	hasOn    bool
	now      time.Time // the instant of the save: a deadline written as an instant lies after it
}

func (v *checker) fail(at, code, detail string) {
	v.errs = append(v.errs, model.FieldError{Field: at, Code: code, Detail: detail})
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// validate reads a definition against the catalogue: the definition as it is stored (the names of decision tables replaced by their ids), the
// type of its trigger, and every fault. now is the instant of the request that saves it.
func validate(def []byte, c *catalogue, now time.Time, decision func(string) (string, bool)) (root any, trigger string, errs []model.FieldError) {
	v := &checker{c: c, decision: decision, slots: map[string][]condition.Field{}, steps: map[string]bool{}, now: now}
	switch {
	case len(def) > maxBytes:
		v.fail(base, faultTooLarge, "at most 262144 bytes")
	case !json.Valid(def):
		v.fail(base, faultInvalidJSON, "not one JSON value")
	default:
		dec := json.NewDecoder(bytes.NewReader(def))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			v.fail(base, faultInvalidJSON, "not one JSON value")
			break
		}
		dec = json.NewDecoder(bytes.NewReader(def))
		dec.UseNumber() // The duplicate-key pass must accept the same numbers as the first pass.
		if dups(dec, base, func(at string) { v.fail(at, faultDuplicateKey, "a member name appears once in an object") }) != nil {
			v.fail(base, faultInvalidJSON, "not one JSON value")
			break
		}
		v.top(root)
		skipped(root, func(at, step string, never bool) {
			if never {
				v.fail(at, FaultStepNeverRan, "the step "+step+" never ran when this one runs: the `when` of one has a condition and that of the other its not. Read a step that ran, or move this one")
			}
		})
	}
	for i := range v.errs { // a pointer names a member that is there: a member that is missing is told at the object that lacks it
		for v.errs[i].Field != base {
			if _, there := valueAt(root, strings.TrimPrefix(v.errs[i].Field, base)); there {
				break
			}
			v.errs[i].Field = v.errs[i].Field[:strings.LastIndex(v.errs[i].Field, "/")]
		}
	}
	return root, v.event, v.errs
}

// valueAt is what the JSON Pointer p ("" or "/a/0/b") names in x; ok is false for a member that is not there.
func valueAt(x any, p string) (v any, ok bool) {
	if p == "" {
		return x, true
	}
	seg, rest, _ := strings.Cut(p[1:], "/")
	if rest != "" {
		rest = "/" + rest
	}
	seg = model.PointerUnescape(seg)
	switch t := x.(type) {
	case map[string]any:
		if c, ok := t[seg]; ok {
			return valueAt(c, rest)
		}
	case []any:
		if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(t) {
			return valueAt(t[i], rest)
		}
	}
	return nil, false
}

// dups reports every member name that an object of the document holds twice, at the pointer of its second appearance.
func dups(dec *json.Decoder, at string, out func(string)) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	if d == '{' {
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			k, _ := kt.(string)
			child := at + "/" + model.PointerToken(k)
			if seen[k] {
				out(child)
			}
			seen[k] = true
			if err := dups(dec, child, out); err != nil {
				return err
			}
		}
	} else {
		for i := 0; dec.More(); i++ {
			if err := dups(dec, at+"/"+strconv.Itoa(i), out); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token()
	return err
}

// object is a member that must be an object with the allowed members only.
func (v *checker) object(at string, x any, allowed ...string) (map[string]any, bool) {
	o, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultWrongType, "allowed: an object of "+strings.Join(allowed, " "))
		return nil, false
	}
	for _, k := range keys(o) {
		if !slices.Contains(allowed, k) {
			v.fail(at+"/"+model.PointerToken(k), faultUnknownKey, "allowed: "+strings.Join(allowed, " "))
		}
	}
	return o, true
}

// list is a member that must be a list of 1 to max entries.
func (v *checker) list(at string, x any, limit int) []any {
	l, ok := x.([]any)
	switch {
	case !ok || len(l) == 0:
		v.fail(at, faultWrongType, "allowed: a list of 1 to "+strconv.Itoa(limit))
	case len(l) > limit:
		v.fail(at, faultTooLarge, "allowed: at most "+strconv.Itoa(limit))
		return l[:limit]
	}
	return l
}

func (v *checker) top(root any) {
	o, ok := v.object(base, root, "trigger", "steps")
	if !ok {
		return
	}
	if t, has := o["trigger"]; has {
		v.trigger(base+"/trigger", t)
	}
	for i, s := range v.list(base+"/steps", o["steps"], maxSteps) {
		v.step(base+"/steps/"+strconv.Itoa(i), s, false)
	}
}

func (v *checker) trigger(at string, x any) {
	o, ok := v.object(at, x, "type", "criteria", "fields", "schedule", "at")
	if !ok {
		return
	}
	_, hasType := o["type"]
	sched, hasSchedule := o["schedule"]
	date, hasAt := o["at"]
	switch {
	case btoi(hasType)+btoi(hasSchedule)+btoi(hasAt) != 1:
		v.fail(at, "one_of", "allowed: exactly one of type, schedule and at")
		return
	case hasAt:
		v.at(at, o, date)
		return
	case hasSchedule:
		v.schedule(at, o, sched)
		return
	}
	typ, _ := o["type"].(string)
	ev, code, detail := v.c.start(typ)
	if code != "" {
		v.fail(at+"/type", code, detail)
	} else {
		v.event, v.on, v.hasOn = typ, ev.resource, true
		v.slots["input"] = v.c.fieldsOf(ev.resource.Name)
	}
	if c, has := o["criteria"]; has {
		decl := map[string][]condition.Field{}
		if v.hasOn {
			decl["input"] = v.slots["input"]
			if ev.Op != model.OpCreate { // a row was there before the write
				decl["old"] = v.slots["input"]
			}
			if ev.Op != model.OpDelete { // and one is left by it
				decl["new"] = v.slots["input"]
			}
		}
		v.cond(at+"/criteria", c, decl)
	}
	if f, has := o["fields"]; has {
		if !v.hasOn || ev.Action != nil || ev.Op != model.OpUpdate && ev.Op != model.OpPatch {
			v.fail(at+"/fields", faultSchema, "allowed: only with an update or a patch")
			return
		}
		for i, n := range v.list(at+"/fields", f, 64) {
			name, _ := n.(string)
			if fd, known := v.on.Field(name); !known || fd.Secret {
				v.fail(at+"/fields/"+strconv.Itoa(i), condition.FaultUnknownPath, "allowed: a field of "+v.on.Name+" that is no Secret")
			}
		}
	}
}

// start is the write that an event names, or why no flow starts from it, as a code and a detail; the code is "" when one may.
func (c *catalogue) start(event string) (ev operation, code, detail string) {
	ev, found := c.events[event]
	name, _, _ := strings.Cut(event, ".")
	switch {
	case OwnResource(name):
		return ev, "module_resource", "a flow is never started by the engine's own resources"
	case !found:
		return ev, "unknown_event", "allowed: <resource>.<create|update|patch|delete|restore|action> of the app"
	}
	return ev, "", ""
}

// The words of [Uses].
const (
	UseStart = "start"
	UseStep  = "step"
)

// Uses is what a flow may do with each operation of rs, by its operationId: start from it, call it in a step, both or neither. Each is the answer of the check
// that a save makes, so whoever offers what it lists offers nothing that the save refuses for what the operation is.
func Uses(rs []model.Resource) map[string][]string {
	v := &checker{c: newCatalogue(rs, nil)}
	out := map[string][]string{}
	for id, op := range v.c.ops {
		if _, code, _ := v.c.start(op.Key(op.resource)); code == "" {
			out[id] = append(out[id], UseStart)
		}
		if code, _ := v.refusal(op, callStep); code == "" {
			out[id] = append(out[id], UseStep)
		}
	}
	return out
}

// at checks the trigger `at`: a resource of the app (never the engine's), a field of it of kind time or date that is no Secret and is declared Filter (the
// scan asks the list for the dues in a range, which only an indexed field answers), and an offset, any Go duration (negative: before the date). The
// criteria read the fields of the record, as an event's do; `fields` has no meaning (no write starts the run).
func (v *checker) at(at string, trigger map[string]any, x any) {
	if _, has := trigger["fields"]; has {
		v.fail(at+"/fields", faultSchema, "allowed: only with an update or a patch")
	}
	o, ok := v.object(at+"/at", x, "resource", "field", "offset")
	if !ok {
		return
	}
	name, _ := o["resource"].(string)
	res, known := v.c.res[name]
	switch {
	case !known:
		v.fail(at+"/at/resource", "unknown_resource", "allowed: a resource of the app")
	case OwnResource(name):
		v.fail(at+"/at/resource", "module_resource", "a flow is never started by the engine's own resources")
		known = false
	default:
		v.event, v.on, v.hasOn = TriggerPrefixAt+name, res, true // the version stores at:<resource>; a write of a watched record leaves a row (flow_driver)
		v.slots["input"] = v.c.fieldsOf(name)
		fname, _ := o["field"].(string)
		switch f, found := res.Field(fname); {
		case !found || f.Secret:
			v.fail(at+"/at/field", condition.FaultUnknownPath, "allowed: a field of "+name+" that is no Secret")
		case f.Type != model.Time && f.Type != model.Date:
			v.fail(at+"/at/field", "not_a_time", "allowed: a field of kind time or date")
		case !f.Filter:
			v.fail(at+"/at/field", condition.FaultUnindexedRead, "allowed: a field declared Filter(): the scan lists the records due in a range")
		}
	}
	if s, has := o["offset"]; has {
		str, _ := s.(string)
		if _, err := time.ParseDuration(str); err != nil {
			v.fail(at+"/at/offset", faultBadDuration, "allowed: a Go duration (-720h, 24h)")
		}
	}
	if c, has := trigger["criteria"]; has {
		decl := map[string][]condition.Field{}
		if known {
			decl["input"] = v.slots["input"]
		}
		v.cond(at+"/criteria", c, decl)
	}
}

// schedule checks the trigger `schedule`: exactly one of every (a duration of at least a minute) and cron (five fields) with its tz. No record starts
// the run, so there is no criteria and no fields to judge, and $input has no field.
func (v *checker) schedule(at string, trigger map[string]any, x any) {
	for _, k := range []string{"criteria", "fields"} {
		if _, has := trigger[k]; has {
			v.fail(at+"/"+k, "schedule_has_no_record", "a schedule starts from no record")
		}
	}
	o, ok := v.object(at+"/schedule", x, "every", "cron", "tz")
	if !ok {
		return
	}
	every, hasEvery := o["every"]
	cron, hasCron := o["cron"]
	_, hasTZ := o["tz"]
	switch {
	case hasEvery == hasCron:
		v.fail(at+"/schedule", "one_of", "allowed: exactly one of every and cron")
	case hasEvery:
		if hasTZ {
			v.fail(at+"/schedule/tz", faultSchema, "allowed: only with cron")
		}
		s, _ := every.(string)
		if d, err := time.ParseDuration(s); err != nil || d < MinEvery {
			v.fail(at+"/schedule/every", faultBadDuration, "allowed: a Go duration (24h, 90m) of at least "+MinEvery.String())
		}
	default:
		expr, _ := cron.(string)
		tz, _ := o["tz"].(string)
		if _, err := NewCron(expr, tz); err != nil {
			field := "cron"
			if strings.HasPrefix(err.Error(), "tz:") || !hasTZ {
				field = "tz"
			}
			v.fail(at+"/schedule/"+field, "bad_"+field, err.Error())
		}
	}
}

// cond reads and checks a condition at its pointer against what decl declares; every fault is the condition's own, moved under at.
func (v *checker) cond(at string, x any, decl map[string][]condition.Field) (condition.Node, bool) {
	b, err := json.Marshal(x)
	var n condition.Node
	if err == nil {
		if n, err = condition.ParseNode(b); err == nil {
			err = n.Check(decl)
		}
	}
	v.condFaults(at, err, false)
	return n, err == nil
}

// condFaults moves the faults of a condition error under at; flat puts every one at at itself (the condition was made up from a value).
func (v *checker) condFaults(at string, err error, flat bool) {
	var ce *condition.Error
	if !errors.As(err, &ce) {
		if err != nil {
			v.fail(at, faultWrongType, "allowed: a condition")
		}
		return
	}
	for _, f := range ce.Faults {
		if flat {
			v.fail(at, f.Code, f.Detail)
		} else {
			v.fail(at+f.Field, f.Code, f.Detail)
		}
	}
}

// decl is what a condition at this point may read: the slots (a caller adds the record it judges).
func (v *checker) decl() map[string][]condition.Field {
	d := make(map[string][]condition.Field, len(v.slots)+1)
	for k, f := range v.slots {
		d[k] = f
	}
	return d
}

// step checks the step at at. In the body of an each (body) it is a call or a computation: wait, delay, end and each are members it has not.
func (v *checker) step(at string, x any, body bool) {
	allowed := append([]string{"stepId", "when", "compute"}, callMembers...)
	if m, _ := x.(map[string]any); m["operationId"] == EvaluateID {
		allowed = append(allowed, "signature")
	}
	if !body {
		allowed = append(allowed, "end", "delay", "wait", "each", "steps")
	}
	o, ok := v.object(at, x, allowed...)
	if !ok {
		return
	}
	id, _ := o["stepId"].(string)
	_, taken := v.steps[id]
	switch {
	case !nodeName.MatchString(id):
		v.fail(at+"/stepId", faultBadName, "allowed: [a-z][a-z0-9_]{0,39}")
	case id == strings.TrimSuffix(UndoPrefix, ":"): // the node "undo:<id>" is a row of the plan, and the id "undo" would read as its prefix
		v.fail(at+"/stepId", faultBadName, `"undo" is the prefix of the rows of a compensation`)
	case taken:
		v.fail(at+"/stepId", faultDuplicateName, "a stepId appears once")
	}
	fresh := nodeName.MatchString(id) && !taken
	if fresh { // before its body: a step of the body never takes the id of its each
		_, v.steps[id] = o["compute"]
	}
	if w, has := o["when"]; has {
		v.cond(at+"/when", w, v.decl())
	}
	cells, compute := o["compute"]
	_, delay := o["delay"]
	_, wait := o["wait"]
	_, call := o["operationId"]
	_, each := o["each"]
	if _, sub := o["steps"]; sub && !each && !body {
		v.fail(at+"/steps", faultSchema, "allowed: only with each")
	}
	if body { // wait, delay and each are told unknown_key, once
		delay, wait, each = false, false, false
	}
	var out []condition.Field
	switch {
	case btoi(delay)+btoi(wait)+btoi(call)+btoi(each)+btoi(compute) != 1:
		v.fail(at, "one_action", "allowed: exactly one of operationId, delay, wait, each and compute")
	case call && body:
		out = v.call(at, o, callItem)
	case call:
		out = v.call(at, o, callStep)
	default:
		for _, k := range callMembers {
			if _, has := o[k]; has && (!wait || k != "expect") { // a wait may list expect: wait_timeout
				code := "one_action"
				if k == "compensate" && wait {
					code = "no_compensate"
				}
				v.fail(at+"/"+k, code, "only a call takes this member")
			}
		}
		switch {
		case compute:
			out = v.cells(at+"/compute", cells)
		case delay:
			v.dur(at+"/delay", o["delay"], 0)
		case each:
			out = v.each(at, o)
		default:
			v.wait(at+"/wait", o["wait"])
			if e, has := o["expect"]; has {
				out = append(out, v.expect(at+"/expect", e, []string{IncidentWaitTimeout}, false)...)
			}
		}
	}
	if fresh {
		v.slots["steps."+id] = out
	}
	if e, has := o["end"]; has && !body {
		v.cond(at+"/end", e, v.decl())
	}
	if c, has := o["compensate"]; has && call {
		fields := []string{"operationId", "parameters", "requestBody"}
		if m, _ := c.(map[string]any); m["operationId"] == EvaluateID {
			fields = append(fields, "signature")
		}
		if co, ok := v.object(at+"/compensate", c, fields...); ok {
			v.call(at+"/compensate", co, callUndo)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// each checks an each step: a list operation of the app, its parameters (equality or a range on the Filter fields of the listed resource, read before any
// item is there) and its body, 1 to 16 calls or computations that read $item, a field of a listed record that is no Secret. It answers the slot of the step,
// which a later step reads: how many items ran and how many ended in an expected refusal. A step of the body is read in the body alone: its
// slot goes with it, its id stays taken.
func (v *checker) each(at string, o map[string]any) []condition.Field {
	var item []condition.Field
	if e, ok := v.object(at+"/each", o["each"], "operationId", "parameters"); ok {
		if op, ok := v.operation(at+"/each/operationId", e["operationId"], callEach); ok {
			item = slices.DeleteFunc(v.c.fieldsOf(op.resource.Name), func(f condition.Field) bool { return f.Secret })
			v.filters(at+"/each/parameters", e["parameters"], op.resource, false)
		}
	}
	taken := maps.Clone(v.steps)
	v.slots["item"] = item
	for i, s := range v.list(at+"/steps", o["steps"], maxEachSteps) {
		v.step(at+"/steps/"+strconv.Itoa(i), s, true)
	}
	delete(v.slots, "item")
	for id := range v.steps {
		if _, existed := taken[id]; !existed {
			delete(v.slots, "steps."+id)
		}
	}
	return eachFields()
}

// filters checks the parameters x of a list of res, an each's or a list step's: each an equality or a range on a Filter field that is no Secret,
// whose value is read before the list is made. sorts takes `sort` too (sort).
func (v *checker) filters(at string, x any, res model.Resource, sorts bool) {
	p, isObject := x.(map[string]any)
	if x != nil && !isObject {
		v.fail(at, faultWrongType, "allowed: an object of field: value")
	}
	for _, k := range keys(p) {
		pk := at + "/" + model.PointerToken(k)
		if sorts && k == "sort" {
			v.sort(pk, p[k], res)
			continue
		}
		switch f, known := filtered(res, k); {
		case !known || f.Secret:
			v.fail(pk, condition.FaultUnknownPath, "allowed: a field of "+res.Name+" that is no Secret, or its range (_gt, _gte, _lt, _lte)")
		case !f.Filter:
			v.fail(pk, condition.FaultUnindexedRead, "allowed: a field declared Filter(): the list asks for the records that are equal to the value, or in its range")
		default:
			v.value(pk, p[k], v.c.fieldsOf(res.Name), f.Name)
		}
	}
}

// sort checks the sort of a list step: a literal, a sort key of the list of res (model.SortKeys: a Sort field that is no Secret, created_at or
// updated_at), with a - in front to sort downwards. The driver sends it as it is, so the save and the run read the same name.
func (v *checker) sort(at string, x any, res model.Resource) {
	s, _ := x.(string)
	name := strings.TrimPrefix(s, "-")
	f, known := res.Field(name)
	keyed := slices.ContainsFunc(model.SortKeys(res), func(k model.SortKey) bool { return k.Name == name })
	switch {
	case f.Secret || !known && !keyed:
		v.fail(at, condition.FaultUnknownPath, "allowed: a literal sort key of "+res.Name+" (a field declared Sort(), created_at or updated_at), with a - in front to sort downwards")
	case !keyed:
		v.fail(at, condition.FaultUnindexedRead, "allowed: a field declared Sort(): the list is sorted by an index")
	}
}

// filtered is the field the parameter k of an each's list filters: the field named k (equality), else the field of k as a range parameter of the
// list, <field>_gt, _gte, _lt or _lte, which the list itself offers for a Filter field of an ordered type (model.FilterParams). A range is a
// filter of the list the driver sends as it is, so the save and the run read the same name.
func filtered(r model.Resource, k string) (model.Field, bool) {
	if f, ok := r.Field(k); ok {
		return f, true
	}
	for _, p := range model.FilterParams(r) {
		if p.Name == k && slices.Contains([]model.Cmp{model.Gt, model.Gte, model.Lt, model.Lte}, p.Op) {
			return r.Field(p.Field)
		}
	}
	return model.Field{}, false
}

// eachFields are the outputs of the join of an each, as the save and the judge declare them.
func eachFields() []condition.Field {
	kind := model.Types[model.Int].Name
	return []condition.Field{{Name: "count", Kind: kind}, {Name: "failed", Kind: kind}}
}

// listFields are the outputs of a list step over the resource res, as the save and the judge declare them: the ids it listed, in order, and the
// first of them (NULL for none).
func listFields(res string) []condition.Field {
	id := model.Types[model.Ref].Name
	return []condition.Field{{Name: "ids", Kind: "[]" + id, Target: res}, {Name: "first", Kind: id, Target: res}}
}

// listOp says op lists the records of a resource a page at a time: the operation of an each, or of a list step.
func listOp(op model.Operation) bool { return op.Op == model.OpList && op.Result == model.ResultPage }

// ListOp is listOp of the operation of an id, for the driver: a step that calls it is a list step.
func (o Ops) ListOp(id string) bool {
	op, _, found := o.Find(id)
	return found && listOp(op)
}

// call checks a call of the place kind (a step's, a step of an each's body, a compensate's): the operation, its parameters and body, and what
// the step keeps of the answer (outputs, expect). It returns the fields of the slot of the step; a compensate keeps nothing.
func (v *checker) call(at string, o map[string]any, kind calls) []condition.Field {
	op, ok := v.operation(at+"/operationId", o["operationId"], kind)
	if !ok {
		return nil
	}
	if listOp(op.Operation) {
		return v.listStep(at, o, op)
	}
	before := len(v.errs)
	v.parameters(at, o["parameters"], op)

	var out []condition.Field
	if x, has := o["outputs"]; has {
		out = v.outputs(at+"/outputs", x, op)
	}
	var kept []condition.Field
	if e, has := o["expect"]; has {
		kept = v.expect(at+"/expect", e, Expectable, true)
	}
	for _, f := range out {
		switch {
		case slices.ContainsFunc(kept, func(k condition.Field) bool { return k.Name == f.Name }):
			v.fail(at+"/outputs/"+f.Name, faultBadName, "a step with expect keeps the code and the row of the refusal under these names")
		case decisionTrace(op.ID, f.Name):
			v.fail(at+"/outputs/"+f.Name, "reserved_decision_output", "a decision keeps row and version_id for its trace: choose another output name")
		}
	}
	var args map[string]string
	if op.ID == EvaluateID && len(v.errs) == before {
		args = v.signature(at, o, out)
	}
	v.body(at+"/requestBody", o["requestBody"], op, args)
	return append(out, kept...)
}

// listStep checks a list step: its filters and sort, and none of the members of a call that sends: no requestBody, outputs, compensate (a read
// has nothing to undo), or expect (a refused list is an incident; an empty one is no refusal). It keeps the ids it lists and the first.
func (v *checker) listStep(at string, o map[string]any, op operation) []condition.Field {
	for _, k := range []string{"requestBody", "outputs", "expect", "compensate"} {
		if _, has := o[k]; has {
			v.fail(at+"/"+k, faultUnknownKey, "a list step keeps the ids it lists: allowed: stepId when end operationId parameters")
		}
	}
	v.filters(at+"/parameters", o["parameters"], op.resource, true)
	return listFields(op.resource.Name)
}

// maxExpectRows is the most rows a step lists in expect.
const maxExpectRows = 16

// rowKey is the form of the key of a row of a table.
var rowKey = regexp.MustCompile(model.RowKeyForm)

// expect checks what a step lists in expect: codes it may list (allowed), and, on a call (rows), {"row": "<key>"}, a row of the table of the
// call's target whose refusal is the step's outcome, never default (a lost grant would branch quietly). It answers the fields the step then keeps.
// Law: FlowExpect.saved_no_bare
func (v *checker) expect(at string, x any, allowed []string, rows bool) []condition.Field {
	limit := len(allowed)
	if rows {
		limit += maxExpectRows
	}
	for i, c := range v.list(at, x, limit) {
		p := at + "/" + strconv.Itoa(i)
		if m, isRow := c.(map[string]any); isRow && rows {
			if o, ok := v.object(p, m, "row"); ok {
				if k, _ := o["row"].(string); !rowKey.MatchString(k) || k == model.RowDefault {
					v.fail(p+"/row", "bad_code", "allowed: the key of a row of the table of the call's target ("+model.RowKeyForm+"), never "+model.RowDefault)
				}
			}
			continue
		}
		if s, _ := c.(string); !slices.Contains(allowed, s) {
			detail := "allowed: " + strings.Join(allowed, " ")
			if rows {
				detail += `, or {"row": "<key>"}`
			}
			v.fail(p, "bad_code", detail)
		}
	}
	return expectFields(rows, true)
}

// calls is what a place of a definition may call (operation): a step's call, one record's operation or a list (ids only); a step of an each's
// body, one record's operation (a list there would read each_max records for each item); a compensate's, one record's operation; an each's, a
// list.
type calls int

const (
	callStep calls = iota
	callItem
	callUndo
	callEach
)

// operation is the operation of an id the place kind may call.
func (v *checker) operation(at string, x any, kind calls) (operation, bool) {
	id, _ := x.(string)
	op, ok := v.c.ops[id]
	if !ok {
		v.fail(at, "unknown_operation", "allowed: an operationId of the app; close ones: "+strings.Join(v.close(id, kind), ", ")+"; the entry's catalogue link lists all")
		return operation{}, false
	}
	if code, detail := v.refusal(op, kind); code != "" {
		v.fail(at, code, detail)
		return operation{}, false
	}
	return op, true
}

// refusal is why the place kind may not call op, as a code and a detail; the code is "" when it may.
func (v *checker) refusal(op operation, kind calls) (code, detail string) {
	switch {
	case OwnResource(op.resource.Name):
		return "module_resource", "the engine's own resources cannot be called by a flow"
	case op.Writes && model.IsDefinition(op.resource.Name): // (evaluate and the reads are none)
		return "module_resource", "a run is no request: " + model.OnlyRequests
	case op.Action != nil && ownedByCore(op):
		return faultNotSupported, "a run is no person: the write " + op.Action.Name + " of " + op.resource.Name + " is made by core's own route alone"
	case kind == callEach && !listOp(op.Operation):
		return faultNotSupported, "an each lists the records of a resource: its operation is a list"
	case kind == callItem && listOp(op.Operation): // as an each in an each: each item would list up to each_max records
		return faultNotSupported, "a step of an each's body lists nothing: a list there would read up to z0.flow.each_max records for each item"
	case kind != callUndo && listOp(op.Operation): // a list, of an each or a step: the checks of a call below do not refuse it
	case op.Op == "" || op.Result == model.ResultPage || op.Result == model.ResultFile || op.Result == model.ResultBatch:
		return faultNotSupported, "a step calls no upload, download or batch, and a compensate no list"
	case op.Effect != model.EffectRead && !op.Idempotent:
		return faultNotSupported, "a step that writes calls an operation that takes an Idempotency-Key: a lost answer is sent again under it"
	case v.event != "" && v.event == op.Key(op.resource):
		return "self_trigger", "the call would make the event that starts this flow"
	}
	return "", ""
}

// close lists at most 12 of the operationIds a step may call, the ones that share the most words (the parts between underscores) with id
// first, then by name; with no word in common, the first 12 by name.
func (v *checker) close(id string, kind calls) []string {
	words := strings.Split(id, "_")
	var ids []string
	for k, op := range v.c.ops {
		if code, _ := v.refusal(op, kind); code == "" {
			ids = append(ids, k)
		}
	}
	shared := func(k string) (n int) {
		for _, w := range strings.Split(k, "_") {
			if slices.Contains(words, w) {
				n++
			}
		}
		return n
	}
	slices.Sort(ids)
	slices.SortStableFunc(ids, func(a, b string) int { return shared(b) - shared(a) })
	return ids[:min(len(ids), 12)]
}

// ownedByCore says the action of op is an Only entry of core (the activate of a Digest resource): no step makes it, as no run does.
func ownedByCore(op operation) bool {
	o, _ := op.resource.ActionOwner(op.Action.Name)
	return o == model.CoreOwner
}

func (v *checker) parameters(at string, x any, op operation) {
	need := strings.Contains(op.Path, "{id}")
	p, has := x.(map[string]any)
	if x != nil && !has {
		v.fail(at+"/parameters", faultWrongType, "allowed: an object of the path parameters")
		return
	}
	for _, k := range keys(p) {
		if k != "id" || !need {
			v.fail(at+"/parameters/"+model.PointerToken(k), "unknown_parameter", "allowed: the path parameters of "+op.ID)
		}
	}
	val, given := p["id"]
	switch {
	case need && !given:
		v.fail(at+"/parameters", "missing_parameter", op.ID+" needs the path parameter id")
	case !given || !need:
	case op.ID == EvaluateID:
		v.decisionID(at+"/parameters/id", p)
	default: // the id field's target is op's resource: value refuses an id of another (sameTarget)
		v.value(at+"/parameters/id", val, v.c.fieldsOf(op.resource.Name), "id")
	}
}

// decisionID replaces the name of a decision table by its id, which the version keeps: a table renamed later is still the one called. An id of a
// table that is there stays (the check of an activation reads what a save wrote). Only a table the saving caller may read is found.
func (v *checker) decisionID(at string, p map[string]any) {
	name, _ := p["id"].(string)
	if name == "" {
		v.fail(at, faultWrongType, "allowed: the name of a decision table")
		return
	}
	if id, ok := v.decision(name); ok {
		p["id"] = id
		return
	}
	v.fail(at, "unknown_decision", "allowed: the name of a decision table of the app")
}

// body checks the requestBody of a call: its members are fields the operation may write, or the inputs of an evaluate.
func (v *checker) body(at string, x any, op operation, args map[string]string) {
	if x == nil {
		return
	}
	switch op.Body {
	case model.BodyCreate, model.BodyRecord, model.BodyPatch, model.BodyAction:
	default:
		if op.ID != EvaluateID {
			v.fail(at, faultUnknownKey, op.ID+" takes no body")
			return
		}
	}
	allowed := []string{"record_id", "action", "new", "inputs"}
	b, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultWrongType, "allowed: an object of field: value")
		return
	}
	for _, k := range keys(b) {
		p := at + "/" + model.PointerToken(k)
		if op.ID == EvaluateID {
			switch {
			case !slices.Contains(allowed, k):
				v.fail(p, condition.FaultUnknownPath, "allowed: "+strings.Join(allowed, " "))
			case k == "inputs":
				v.inputs(p, b[k], args)
			case k == "new":
				v.inputs(p, b[k], nil)
			default:
				v.value(p, b[k], evaluateFields(v.c.fieldsOf(op.resource.Name)), k)
			}
			continue
		}
		f, known := op.resource.Field(k)
		switch {
		case !known || op.Action != nil && !slices.Contains(op.Action.Input, k) && (!op.Action.Any || op.Action.Field != k):
			v.fail(p, condition.FaultUnknownPath, "no "+k+" in "+op.ID)
		case f.Secret:
			v.fail(p, condition.FaultSecretField, "a flow never holds a secret")
		case f.ServerSet(), f.Given() && op.Body == model.BodyCreate: // what a run refuses for every value; an update or a patch may repeat the stored value of a Generated, HookSet or Immutable field, which only the run can compare
			v.fail(p, model.CodeGenerated, "no body writes "+k+": the database, the module or z0 gives it")
		default: // a Strict field too: a create may name its Default, a patch or a replace its stored value or an action's edge (StrictFault), which only the run can compare

			v.value(p, b[k], v.c.fieldsOf(op.resource.Name), k)
		}
	}
}

// evaluateFields are the members of an evaluate's body besides its objects, as values: record_id names a record, so it is of the kind of the id
// in of (the fields of decision), and action is a text.
func evaluateFields(of []condition.Field) []condition.Field {
	i := slices.IndexFunc(of, func(f condition.Field) bool { return f.Name == "id" })
	return []condition.Field{{Name: "record_id", Kind: of[i].Kind}, {Name: "action", Kind: model.Types[model.String].Name}}
}

// inputs checks what an evaluate is given as the inputs of a table, or as the new of a request: an object whose members are literals (the table checks their type),
// references that name what the step can read, or terms over it; the object itself is the operation's shape, never a term.
func (v *checker) inputs(at string, x any, args map[string]string) {
	m, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultWrongType, "allowed: an object of name: value")
		return
	}
	for _, k := range keys(m) {
		p := at + "/" + model.PointerToken(k)
		if args != nil {
			if typ := args[k]; typ != "" {
				v.checkArgument(p, m[k], typ)
			} else {
				v.fail(p, condition.FaultUnknownPath, "not a parameter of this table")
			}
			continue
		}
		if t, isTerm := m[k].(map[string]any); isTerm {
			if _, literal := t[LiteralKey]; !literal || len(t) != 1 {
				b, _ := json.Marshal(t) // a decoded definition marshals
				val, err := condition.ParseValue(b)
				if err == nil {
					_, err = val.Check(v.decl())
				}
				v.condFaults(p, err, true)
			}
			continue
		}
		s, isRef := m[k].(string)
		if !isRef || !strings.HasPrefix(s, "$") {
			continue
		}
		if !reference.MatchString(s) {
			v.fail(p, "bad_expression", "allowed: $input.<field> or $steps.<step>.<output>")
			continue
		}
		b, _ := json.Marshal(map[string]any{"field": s, "ne": nil})
		n, err := condition.ParseNode(b)
		if err == nil {
			err = n.Check(v.decl())
		}
		v.condFaults(p, err, true)
	}
}

// value checks what a step gives to a field of a resource as the condition "the field is equal to the value" is checked: a literal that fits
// the field's kind, a reference that names what the step can read, of the same kind, or a term of the one grammar over what the step can read
// whose kind fits (no read of records: an aggregate, values, a path, a field of a record). {"literal": x} is x as written: an object or a list
// is a value of a JSON field alone. fields are the fields of the resource field is of.
func (v *checker) value(at string, val any, fields []condition.Field, field string) {
	switch t := val.(type) {
	case string:
		if strings.HasPrefix(t, "$") {
			if !reference.MatchString(t) {
				v.fail(at, "bad_expression", "allowed: $input.<field> or $steps.<step>.<output>")
				return
			}
			val = map[string]any{"ref": t}
		}
	case map[string]any:
		lit, literal := t[LiteralKey]
		if !literal || len(t) != 1 {
			break // a term
		}
		if slices.ContainsFunc(fields, func(f condition.Field) bool { return f.Name == field && f.Kind == model.Types[model.JSON].Name }) {
			return // any JSON value: the operation's own validation reads it
		}
		switch lit.(type) {
		case string, bool, json.Number:
			val = lit
		default:
			v.fail(at, faultWrongType, "allowed: a literal object, list or null is the value of a JSON field alone")
			return
		}
	case bool, json.Number:
	default:
		v.fail(at, faultWrongType, "allowed: a string, a number, a boolean, a reference, a term or {\"literal\": value}")
		return
	}
	d := v.decl()
	d[condition.Subject] = fields
	// Check a computed number as a numeric term. Leave the reference itself
	// intact for binding and the destination's check of the actual value.
	if ref, ok := val.(map[string]any); ok && len(ref) == 1 && v.numericCell(ref) {
		val = map[string]any{"+": []any{ref, 0}}
	}
	b, _ := json.Marshal(map[string]any{"field": field, "eq": val})
	n, err := condition.ParseNode(b)
	if err == nil {
		err = n.Check(d)
	}
	v.condFaults(at, err, true)
	if i := slices.IndexFunc(fields, func(f condition.Field) bool { return f.Name == field }); i >= 0 && fields[i].Target != "" {
		v.sameTarget(at, val, fields[i].Target) // an edge takes an id of its target alone
	}
}

// outputs checks what a step keeps of the answer: each name takes a field the operation answers, never a Secret.
func (v *checker) outputs(at string, x any, op operation) []condition.Field {
	m, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultWrongType, "allowed: an object of name: $response.body#/field")
		return nil
	}
	var out []condition.Field
	for _, name := range keys(m) {
		p := at + "/" + model.PointerToken(name)
		src, _ := m[name].(string)
		ref := outputRef.FindStringSubmatch(src)
		switch {
		case !nodeName.MatchString(name):
			v.fail(p, faultBadName, "allowed: [a-z][a-z0-9_]{0,39}")
		case op.Result != model.ResultRecord:
			v.fail(p, "outputs_need_record", op.ID+" answers no record")
		case ref == nil:
			v.fail(p, "bad_expression", "allowed: $response.body#/<field>")
		case op.ID == EvaluateID: // the outputs of a table are its own: the answer is read when the step runs
			out = append(out, condition.Field{Name: name, Kind: model.Types[model.String].Name})
		default:
			f := v.c.fieldsOf(op.resource.Name)
			i := slices.IndexFunc(f, func(f condition.Field) bool { return f.Name == ref[1] })
			switch {
			case i < 0:
				v.fail(p, condition.FaultUnknownPath, "no "+ref[1]+" in the answer of "+op.ID)
			case f[i].Secret:
				v.fail(p, condition.FaultSecretField, "a flow never holds a secret")
			default:
				f[i].Name = name // the copy's
				out = append(out, f[i])
			}
		}
	}
	return out
}

// wait checks a wait for a record: the record is one of the app and its id a reference of an id's kind, the condition reads fields of it and no
// instant, and the wait ends by a timeout of at most 90 days or by a deadline, one of the two.
func (v *checker) wait(at string, x any) {
	o, ok := v.object(at, x, "record", "until", "timeout", "deadline")
	if !ok {
		return
	}
	_, hasTimeout := o["timeout"]
	if d, has := o["deadline"]; has && hasTimeout {
		v.fail(at+"/deadline", "one_of", "allowed: one of timeout and deadline")
	} else if has {
		v.deadline(at+"/deadline", d)
	}
	var waitedOn model.Resource
	var known bool
	if rec, ok := v.object(at+"/record", o["record"], "resource", "id"); ok {
		name, _ := rec["resource"].(string)
		waitedOn, known = v.c.res[name]
		switch {
		case !known:
			v.fail(at+"/record/resource", "unknown_resource", "allowed: a resource of the app")
		case OwnResource(name):
			v.fail(at+"/record/resource", "module_resource", "a flow never waits for the engine's own resources")
			known = false
		}
		id, isString := rec["id"].(string)
		switch {
		case !isString || !reference.MatchString(id):
			v.fail(at+"/record/id", "bad_expression", "allowed: a reference, $input.<field> or $steps.<step>.<output>")
		case known: // the id field's target is the waited resource: value refuses an id of another (sameTarget)
			v.value(at+"/record/id", id, v.c.fieldsOf(waitedOn.Name), "id")
		}
	}
	switch u, has := o["until"]; {
	case !has:
		v.fail(at+"/until", faultWrongType, "allowed: a condition on the fields of the record waited for (required)")
	case known:
		if n, ok := v.cond(at+"/until", u, map[string][]condition.Field{condition.Subject: v.c.fieldsOf(waitedOn.Name)}); ok {
			n.EachValue(func(val *condition.Value) {
				if val.Kind == condition.Now {
					v.fail(at+"/until", "now_in_until", "an until is judged when its record is written: it reads no instant")
				}
			})
		}
	}
	if t, has := o["timeout"]; has {
		v.dur(at+"/timeout", t, MaxWait)
	}
}

// deadline checks the instant a wait ends at: an RFC 3339 instant after the save, or a reference to a field of kind time of the input or of a step
// before (a date has no time of day, so it is no instant).
func (v *checker) deadline(at string, x any) {
	s, _ := x.(string)
	if !strings.HasPrefix(s, "$") {
		switch t, err := time.Parse(time.RFC3339, s); {
		case err != nil:
			v.fail(at, "not_an_instant", "allowed: an RFC 3339 instant or a reference to a time field")
		case !t.After(v.now):
			v.fail(at, "past_deadline", "allowed: an instant after this save")
		}
		return
	}
	m := reference.FindStringSubmatch(s)
	if m == nil {
		v.fail(at, "bad_expression", "allowed: $input.<field> or $steps.<step>.<output>")
		return
	}
	b, _ := json.Marshal(map[string]any{"field": s, "ne": nil})
	n, err := condition.ParseNode(b)
	if err == nil {
		err = n.Check(v.decl())
	}
	if err != nil {
		v.condFaults(at, err, true)
		return
	}
	i := slices.IndexFunc(v.slots[m[1]], func(f condition.Field) bool { return f.Name == m[3] })
	if i < 0 || v.slots[m[1]][i].Kind != model.Types[model.Time].Name {
		v.fail(at, "not_an_instant", "allowed: a reference to a field of kind time")
	}
}

// sameTarget refuses a reference, bare or {"ref": ...}, that names a record of another resource than the one an id is given to: the record waited
// for, the path id of a call, an edge (the first or the ids of a list step, an output of an edge, a record's own id: $input.id, $item.id, an
// output of id). Any other value is the checks' of its kind.
func (v *checker) sameTarget(at string, val any, resource string) {
	if t, isTerm := val.(map[string]any); isTerm && len(t) == 1 {
		val = t["ref"]
	}
	s, _ := val.(string)
	m := reference.FindStringSubmatch(s)
	if m == nil {
		return
	}
	slot := m[1]
	i := slices.IndexFunc(v.slots[slot], func(f condition.Field) bool { return f.Name == m[3] })
	if i >= 0 {
		if t := v.slots[slot][i].Target; t != "" && t != resource {
			v.fail(at, "wrong_target", "the reference names a "+t+", not a "+resource)
		}
	}
}

// dur reads a duration: a Go duration more than zero and, when limit is set, at most limit.
func (v *checker) dur(at string, x any, limit time.Duration) {
	if s, ok := x.(string); ok {
		if d, err := time.ParseDuration(s); err == nil && d > 0 && (limit == 0 || d <= limit) {
			return
		}
	}
	detail := "allowed: a Go duration (72h, 90m) of more than zero"
	if limit > 0 {
		detail += " and at most " + limit.String()
	}
	v.fail(at, faultBadDuration, detail)
}
