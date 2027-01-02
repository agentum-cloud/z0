// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// Preview reads a saved version and at most one record in the caller's snapshot.
func (o Ops) Preview() model.ReadOp {
	text := model.Record{"type": "string"}
	object := model.Record{"type": "object"}
	source := model.Record{"type": "object", "required": []string{"field", "reads"}, "properties": model.Record{
		"field": text, "reads": model.Record{"type": "array", "items": text},
	}}
	step := model.Record{"type": "object", "required": []string{"step_id", "status"}, "properties": model.Record{
		"step_id": text, "status": model.Record{"type": "string", "enum": []string{"not_evaluated", "computed", "skipped", "ended", "would_call", "blocked", "waiting"}},
		"operationId": text, "parameters": object, "requestBody": object, "outputs": object, "code": text, "field": text,
		"sources": model.Record{"type": "array", "items": source}, "wait": object, "delay": text,
	}}
	return model.ReadOp{
		Name: "preview", Summary: "Try a saved flow without starting a run", Required: []string{"definition", "flow_id"}, ViewOnly: true,
		Comment: "Send record_id for a record you can read, or record for a sample. Only an edit sample with record can include old. For a manual or scheduled flow send {}. Stops before any call or wait.",
		Body: model.Record{"type": "object", "additionalProperties": false, "properties": model.Record{
			"record_id": model.Record{"type": "string", "format": "uuid"}, "record": object, "old": object,
		}, "not": model.Record{"required": []string{"record", "record_id"}}, "dependentRequired": model.Record{"old": []string{"record"}}},
		Answer: model.Record{"type": "object", "required": []string{"version_id", "at", "trigger", "complete", "effects_sent", "steps"}, "properties": model.Record{
			"version_id": text, "at": model.Record{"type": "string", "format": "date-time"},
			"trigger":  model.Record{"type": "string", "enum": []string{"matched", "not_matched", "assumed", "unknown"}},
			"complete": model.Record{"type": "boolean"}, "effects_sent": model.Record{"type": "integer", "const": 0},
			"steps": model.Record{"type": "array", "items": step}, "source": text, "old": text, "code": text, "field": text,
		}},
		Run: func(_ context.Context, _ model.Reader, req model.Request, ask model.Asks, version, body model.Record) (model.Record, error) {
			def := version["definition"]
			input, err := o.previewInput(def, body, ask)
			if err != nil {
				return nil, err
			}
			return o.preview(versionlifeStr(version, "id"), def, input, req.At), nil
		},
	}
}

type previewInput struct {
	record, old model.Record
	source      string
	gone        bool
	skipped     map[string]bool
}

func sampleOf(r model.Resource, raw any, path string) (model.Record, error) {
	bad := func(field string) error {
		return &model.Answer{Status: 400, Code: model.CodeInvalidBody, Detail: model.CapText("Check the sample field at "+field+".", model.MaxFieldDetail)}
	}
	rec, ok := raw.(map[string]any)
	if !ok || rec == nil {
		return nil, bad(path)
	}
	rec = maps.Clone(rec)
	for _, k := range keys(rec) {
		x := rec[k]
		field := path + "/" + model.PointerToken(k)
		f, known := r.Field(k)
		switch {
		case known:
			if f.Secret {
				return nil, bad(field)
			}
		case k == "id":
			f.Type = model.Ref
		case model.IsSystem(k) && k != model.WritersField:
			switch {
			case k == "version":
				f.Type = model.Int
			case strings.HasSuffix(k, "_at"):
				f.Type = model.Time
			default:
				f.Type = model.String
			}
		default:
			return nil, bad(field)
		}
		if x == nil && k != "id" {
			continue
		}
		if !model.Types[f.Type].Check(x) {
			return nil, bad(field)
		}
		if code, _ := model.Violation(f, x); code != "" {
			return nil, bad(field)
		}
		if f.Type == model.JSON {
			rec[k] = model.NormalizeJSON(x)
		} else if text, ok := x.(string); ok {
			rec[k] = model.NormalizeValue(f, text)
		}
	}
	return rec, nil
}

func (o Ops) previewInput(def any, body model.Record, ask model.Asks) (previewInput, error) {
	var in previewInput
	bad := &model.Answer{Status: 400, Code: model.CodeInvalidBody, Detail: "Give one record_id or a typed record sample for a record trigger. Only edit samples with record take old. Otherwise send {}."}
	typ, on := o.triggerOn(def)
	if typ == "" && on == "" {
		if len(body) != 0 {
			return in, bad
		}
		return in, nil
	}
	r, ok := o.Resource(on)
	if !ok {
		in.gone = true
		return in, nil
	}
	_, id := body["record_id"]
	_, sample := body["record"]
	_, old := body["old"]
	op := o.c.events[typ].Op
	if id == sample || len(body) > 2 || len(body) == 2 && !old || old && (!sample || op != model.OpUpdate && op != model.OpPatch) {
		return in, bad
	}
	if sample {
		in.source = "sample"
		var err error
		in.record, err = sampleOf(r, body["record"], "/record")
		if err == nil && old {
			in.old, err = sampleOf(r, body["old"], "/old")
		}
		return in, err
	}
	key := model.CanonicalID(versionlifeStr(body, "record_id"))
	if key == "" {
		return in, bad
	}
	in.source = "current"
	rec, found, err := ask.Shown(on, key, op == model.OpDelete)
	if err != nil {
		return in, err
	}
	if !found {
		return in, model.ErrNotFound
	}
	in.record = rec
	return in, nil
}

// missing checks presence, never truth or non-nullness. Check all operands
// before binding even a short-circuiting condition or comparing two fields.
func (in previewInput) missing(name string, rd Reading) string {
	slot, f, ok := strings.Cut(name, ".")
	if !ok {
		f = name
	}
	rec := in.record
	switch slot {
	case "$old":
		rec = in.old
	case "$steps":
		id, key, _ := strings.Cut(f, ".")
		if _, has := rd.Done[id][key]; !has && !in.skipped[id] {
			return "missing_output"
		}
		return ""
	}
	if _, has := rec[f]; !has {
		if in.source == "current" && slot != "$old" {
			return model.CodeNotShown
		}
		return "missing_input"
	}
	return ""
}

// A current record illustrates delivery only. It says nothing about the
// event that preceded it. Use Fires only for supplied event images.
func (o Ops) previewTrigger(def any, in previewInput, at time.Time, out model.Record) string {
	if in.gone {
		out["code"], out["field"] = IncidentOperationGone, base+"/trigger"
		return "unknown"
	}
	t, err := TriggerOf(def)
	if err != nil {
		return "unknown"
	}
	event := o.c.events[t.Type]
	date := t.At.Field != ""
	judge := in.source == "sample" && (date || event.Op == model.OpCreate || event.Op == model.OpDelete || in.old != nil)
	old, next := in.old, in.record
	if event.Op == model.OpDelete {
		old, next = in.record, nil
		in.old = old
	}
	check := func(site condition.ReadSite) {
		// Even an assumed event must stop at a field the caller cannot see.
		name := site.Name
		if in.source == "current" {
			name = strings.Replace(name, "$old.", "$input.", 1)
		}
		if why := in.missing(name, Reading{}); why != "" && out["code"] == nil && (judge || why == model.CodeNotShown || date) {
			out["code"], out["field"] = why, site.Pointer
		}
	}
	if date {
		check(condition.ReadSite{Name: t.At.Field, Pointer: base + "/trigger/at/field"})
		if judge && out["code"] == nil {
			if _, due := t.At.Due(in.record); !due {
				return "not_matched"
			}
		}
	}
	for i, f := range t.Fields {
		for _, slot := range []string{"$old.", "$new."} {
			check(condition.ReadSite{Name: slot + f, Pointer: base + "/trigger/fields/" + strconv.Itoa(i)})
		}
	}
	if t.Criteria != nil {
		t.Criteria.Reads(base+"/trigger/criteria", check)
	}
	if out["code"] != nil {
		return "unknown"
	}
	if !judge {
		return "assumed"
	}
	var ok bool
	if date {
		ok, err = o.Holds(t, def, at, nil, next)
	} else {
		ok, err = o.Fires(event.resource.Name, def, at, old, next)
	}
	if err != nil {
		out["code"], out["field"] = IncidentWhen, base+"/trigger/criteria"
		return "unknown"
	}
	if !ok {
		return "not_matched"
	}
	return "matched"
}

// preview has no reader, principal, handler or clock. Its entire input is
// public declarations, the visible definition, projected data and one instant.
// Law: FlowPreview.preview_tells_only_seen
func (o Ops) preview(id string, def any, in previewInput, at time.Time) model.Record {
	steps, err := StepsOf(def)
	rows := make([]model.Record, len(steps))
	out := model.Record{"version_id": id, "at": model.TimeText(at), "effects_sent": 0, "complete": false, "steps": rows}
	if in.source != "" {
		out["source"] = in.source
	}
	if in.old != nil {
		out["old"] = "sample"
	}
	if err != nil {
		out["trigger"], out["code"], out["field"] = "unknown", IncidentValue, base+"/steps"
		return out
	}
	for i, s := range steps {
		rows[i] = model.Record{"step_id": s.ID, "status": "not_evaluated"}
	}
	trigger := o.previewTrigger(def, in, at, out)
	out["trigger"] = trigger
	if trigger == "unknown" || trigger == "not_matched" {
		out["complete"] = trigger == "not_matched"
		return out
	}
	in.skipped = make(map[string]bool)
	rd := Reading{Input: in.record, Done: map[string]map[string]any{}}
	for i, s := range steps {
		p := base + "/steps/" + strconv.Itoa(i)
		row := rows[i]
		env := o.Env(def, steps, rd, at)
		if s.When != nil {
			if !in.condition(row, p+"/when", IncidentWhen, s.When, rd, env) {
				return out
			}
			if row["status"] == "skipped" {
				in.skipped[s.ID] = true
				continue
			}
		}
		if !in.arguments(row, p, s, rd) {
			return out
		}
		switch {
		case s.Compute != nil:
			cells, no := Compute(s, env)
			if no != nil {
				field := p + "/compute"
				if cell := versionlifeStr(no, "cell"); cell != "" {
					field += "/" + model.PointerToken(cell)
				}
				blockPreview(row, versionlifeStr(no, "code"), field)
				return out
			}
			row["status"], row["outputs"] = "computed", cells
			rd.Done[s.ID] = cells
			if s.End != nil {
				if !in.condition(row, p+"/end", IncidentEnd, s.End, rd, o.Env(def, steps, rd, at)) {
					return out
				}
				if row["status"] == "ended" {
					out["complete"] = true
					return out
				}
			}
		case s.Wait != nil:
			o.previewWait(row, p, s, env)
			return out
		case s.Delay > 0:
			row["status"], row["code"], row["delay"] = "waiting", "future_unknown", s.Delay.String()
			return out
		default:
			o.previewCall(row, p, s, env)
			return out
		}
	}
	out["complete"] = true
	return out
}

func blockPreview(row model.Record, code, field string) {
	row["status"], row["code"], row["field"] = "blocked", code, field
}

func (in previewInput) condition(row model.Record, p, code string, n *condition.Node, rd Reading, env condition.Env) bool {
	n.Reads(p, func(site condition.ReadSite) {
		if why := in.missing(site.Name, rd); why != "" && row["code"] == nil {
			blockPreview(row, why, site.Pointer)
		}
	})
	if row["code"] != nil {
		return false
	}
	result, err := Judge(n, env.At, env.Fold, env.Slots)
	if err != nil || result == model.TriUnknown {
		blockPreview(row, code, p)
		return false
	}
	if code == IncidentWhen && result == model.TriFalse {
		row["status"] = "skipped"
	}
	if code == IncidentEnd && result == model.TriTrue {
		row["status"] = "ended"
	}
	return true
}

// arguments walks only the values the step needs now. A wait's until
// belongs to a future read, and an undo to a compensation that may never run.
func (in previewInput) arguments(row model.Record, p string, s Step, rd Reading) bool {
	var sources []model.Record
	cell := func(path string, v any) error {
		reads := []string{}
		err := valueReads(path, v, func(site condition.ReadSite) {
			if why := in.missing(site.Name, rd); why != "" && row["code"] == nil {
				blockPreview(row, why, site.Pointer)
			}
			reads = append(reads, site.Name)
		})
		if err != nil && row["code"] == nil {
			blockPreview(row, IncidentValue, path)
		}
		sources = append(sources, model.Record{"field": path, "reads": reads})
		return err
	}
	members := func(path string, m model.Record) {
		_ = visitMembers(path, s.Operation, m, cell)
	}
	switch {
	case s.Wait != nil:
		_ = cell(p+"/wait/record/id", s.Wait.ID)
		if s.Wait.Deadline != nil {
			_ = cell(p+"/wait/deadline", s.Wait.Deadline)
		}
	case s.Each != nil:
		members(p+"/each/parameters", s.Each.Parameters)
	case s.Compute != nil:
		members(p+"/compute", s.Compute)
	default:
		members(p+"/parameters", s.Parameters)
		members(p+"/requestBody", s.Body)
	}
	if len(sources) > 0 {
		row["sources"] = sources
	}
	return row["code"] == nil
}

func (o Ops) previewCall(row model.Record, p string, s Step, env condition.Env) {
	if s.Each != nil {
		s.Operation, s.Parameters = s.Each.Operation, s.Each.Parameters
		p += "/each"
	}
	op, _, found := o.Find(s.Operation)
	if !found || op.Writes && !op.Idempotent {
		blockPreview(row, IncidentOperationGone, p+"/operationId")
		return
	}
	var ok bool
	if s.Parameters, ok = o.Values(s.Operation, s.Parameters, env); !ok {
		blockPreview(row, IncidentValue, p+"/parameters")
		return
	}
	if o.ListOp(s.Operation) {
		for _, k := range keys(s.Parameters) {
			if s.Parameters[k] == nil {
				blockPreview(row, IncidentValue, p+"/parameters/"+model.PointerToken(k))
				return
			}
		}
	}
	if s.Body, ok = o.Values(s.Operation, s.Body, env); !ok || !s.ArgumentsFit() {
		blockPreview(row, IncidentValue, p+"/requestBody")
		return
	}
	if b, err := json.Marshal([]any{s.Parameters, s.Body}); err != nil || len(b) > model.MaxJSONBytes {
		blockPreview(row, "limit", p)
		return
	}
	row["status"], row["operationId"], row["parameters"], row["requestBody"] = "would_call", s.Operation, s.Parameters, s.Body
}

func (o Ops) previewWait(row model.Record, p string, s Step, env condition.Env) {
	w := s.Wait
	if _, ok := o.Resource(w.Resource); !ok {
		blockPreview(row, IncidentOperationGone, p+"/wait/record/resource")
		return
	}
	id, ok := Value(w.ID, false, env)
	if !ok || id == nil || id == "" {
		blockPreview(row, IncidentValue, p+"/wait/record/id")
		return
	}
	wait := model.Record{"record": model.Record{"resource": w.Resource, "id": id}, "until": w.UntilRaw, "on_timeout": "incident"}
	if slices.Contains(s.Expect, IncidentWaitTimeout) {
		wait["on_timeout"] = IncidentWaitTimeout
	}
	if w.Deadline == nil && w.Timeout == 0 {
		wait["default_timeout"] = true
	} else {
		end, kind, err := w.endAt(env.At, func(ref any) (time.Time, error) {
			v, ok := Value(ref, false, env)
			if !ok {
				return time.Time{}, nil
			}
			return instant(v), nil
		})
		if err != nil {
			blockPreview(row, IncidentValue, p+"/wait/deadline")
			return
		}
		if kind == DeadlineDuration {
			wait["timeout"] = w.Timeout.String()
		}
		wait["deadline"] = model.TimeText(end)
	}
	row["status"], row["code"], row["wait"] = "waiting", "future_unknown", wait
}
