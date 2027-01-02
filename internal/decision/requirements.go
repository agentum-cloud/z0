// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// Why a line of the report has its verdict. A client has its own words for each, and takes one it does not know as whyUnseen.
const (
	whyEvery   = "every_record"  // the rule allows it on every record
	whyChanges = "field_changes" // it allows it where the field named in "field" changes
	whyFrom    = "field_from"    // the same where that field starts at one of "from"
	whyRefused = "refused"       // the rule refuses it
	whyEach    = "each_record"   // it depends on the record, on who is in a list or on a limit of the fields
	whyUnseen  = "unseen"        // the caller may not see enough to be told
)

const (
	certainYes = "allowed"
	certainNo  = "denied"
	uncertain  = "unknown"
)

// Law: Controls.known_sound
func (p *Plan) access(f Facts, fields []string) string {
	if p == nil || p.Closed != "" {
		return uncertain
	}
	if f.present && p.owner && f.owner == nil {
		return uncertain
	}
	if f.action == "get" && len(fields) != 0 {
		names := p.maskNames()
		fields = slices.DeleteFunc(slices.Clone(fields), func(name string) bool { return !slices.Contains(names, name) })
	}
	return p.possible(f.question(newWork())).access(fields)
}

func (m possibleRows) access(fields []string) string {
	// The bounds of a caller with no id say "never" of every record too.
	// Law: Untouched.never_where_empty
	_, all, ok, _ := scopeOf(m.allows, m.denies, fields)
	switch {
	case !ok:
		// Law: Untouched.never_sound
		return certainNo
	case all:
		// Law: Untouched.always_sound
		return certainYes
	}
	return uncertain
}

func (r review) required(p *Plan, flow string, n model.Requirement) string {
	verdict, _ := r.requirement(p, flow, n)
	return verdict
}

func (r review) requirement(p *Plan, flow string, n model.Requirement) (string, string) {
	if n.Unsupported || p == nil || p.Closed != "" {
		return uncertain, ""
	}
	cr, err := credentialFor(r.ctx, r.rd, flow, p.owner)
	if err != nil || flow == "" {
		return uncertain, ""
	}
	f := Facts{actor: flow, present: true, kind: string(model.KindService), owner: cr.Owner, action: n.Operation}
	if n.Phase == "before" { // no run is there yet to have a token
		f.unasked = []string{"$request.token"}
	} else {
		f.held = true
		f.token = TokenRun
	}
	// The engine derives a move from the final record. A patch can
	// therefore ask about another action, and a named action with
	// extra edits also asks for a plain patch (engine.asksOf).
	base := p.access(f, nil)
	if f.action == string(model.OpPatch) || f.action == string(model.OpUpdate) {
		// A hook or a full replacement can also change an omitted field.
		onlyNamed := f.action == string(model.OpPatch) && p.res.Hook == nil
		for _, move := range p.res.Actions {
			if move.Field == "" || onlyNamed && !slices.Contains(n.Written, move.Field) {
				continue
			}
			derived := f
			derived.action = move.Name
			if p.access(derived, nil) != base {
				return uncertain, ""
			}
		}
		if !onlyNamed && base == certainYes {
			for _, field := range p.res.Fields {
				if !field.HookSet && p.access(f, []string{field.Name}) != certainYes {
					return uncertain, ""
				}
			}
		}
	} else if move, ok := p.res.ActionByName(f.action); ok && base == certainYes {
		extra := slices.DeleteFunc(slices.Clone(n.Written), func(name string) bool {
			return name == move.Field || slices.Contains(move.Input, name)
		})
		plain := f
		plain.action = string(model.OpPatch)
		if len(extra) > 0 && p.access(plain, extra) != certainYes {
			return uncertain, ""
		}
	}
	if base == certainNo {
		// The first deny that can hold must itself be TRUE. A possible
		// earlier deny or a derived action leaves the row unknown.
		// Law: Controls.known_sound
		if f.action != "patch" && f.action != "update" {
			q := f.question(newWork())
			for i := range p.rows {
				row := &p.rows[i]
				if row.then.Effect != deny {
					continue
				}
				b := q.bounds(row.when)
				if b.low == model.TriTrue {
					return certainNo, row.name().Key
				}
				if b.high != model.TriFalse {
					break
				}
			}
		}
		return certainNo, ""
	}
	// A hook can change other fields or write other records under their own rules.
	if p.res.Hook != nil && n.Operation != "get" && n.Operation != "list" {
		return uncertain, ""
	}
	if p.access(f, n.Written) != certainYes {
		return uncertain, ""
	}
	if len(n.Fields) > 0 {
		f.action = "get"
		if p.access(f, n.Fields) != certainYes {
			return uncertain, ""
		}
	}
	return certainYes, ""
}

type review struct {
	j   *Judge
	ctx context.Context
	rd  model.Reader
	req model.Request
	ask model.Asks
}

// visible needs the actual get, including its scope and the mask of this record.
func (r review) visible(res string, rec model.Record, fields ...string) bool {
	if rec == nil || r.ask.Allowed(model.Request{Resource: res, Op: model.OpGet, Old: rec}) != nil {
		return false
	}
	hidden, err := r.ask.Hidden(res, rec)
	return err == nil && !slices.ContainsFunc(fields, func(s string) bool { return hidden[s] })
}

func (r review) record(res, id string, fields ...string) model.Record {
	if id == "" {
		return nil
	}
	rec, found, err := r.rd.Get(res, id)
	if err != nil || !found || !r.visible(res, rec, fields...) {
		return nil
	}
	return rec
}

// A made-up record cannot establish that the caller sees a field. Require
// unrestricted reads and a get mask that shows it without a record.
func (r review) sees(p *Plan, fields []string) bool {
	if p == nil || p.Closed != "" || p.res.Private {
		return false
	}
	q := r.req
	q.Resource, q.Action, q.Op, q.Old, q.New = p.res.Name, "", model.OpGet, model.Record{}, nil
	if r.ask.Allowed(q) != nil {
		return false
	}
	cr, err := credentialFor(r.ctx, r.rd, q.Actor, p.owner)
	if err != nil {
		return false
	}
	_, all, ok, _, err := p.Scope(q, cr)
	if err != nil || !ok || !all || p.access(FactsOf(p.res, q, cr), fields) != certainYes {
		return false
	}
	mask, err := p.Mask(q, cr)
	if err != nil {
		return false
	}
	for _, field := range fields {
		_, declared := p.res.Field(field)
		if _, hidden := mask[field]; hidden || unshown(p.res, field) || !declared && !isSystem(field) {
			return false
		}
	}
	return true
}

func (r review) current(resource string) (*Plan, string) {
	ds, e := r.rd.List(model.ResDecision, 1, model.CondEq("resource", resource))
	if e != nil || len(ds) != 1 || !r.visible(model.ResDecision, ds[0], "resource", "active_version_id") {
		return nil, ""
	}
	id := versionlife.Str(ds[0], "active_version_id")
	v := r.record(model.ResDecisionVersion, id, "table", "decision_id")
	if v == nil || v["decision_id"] != ds[0]["id"] {
		return nil, ""
	}
	return r.j.compiled(resource, v["table"]), id
}

func (r review) requirements(v model.Record, needs []model.Requirement) model.Record {
	fid := versionlife.Str(v, "flow_id")
	parent := r.record(model.ResFlow, fid, "name", "active_version_id")
	out := []model.Record{}
	hidden := false
	grouped := map[string]model.Record{}
	for _, n := range needs {
		row := model.Record{"phase": n.Phase, "verdict": uncertain, "reason": whyUnseen, "fields": []string{}}
		if parent == nil || n.Resource == "" {
			hidden = true
			continue
		}
		p, id := r.current(n.Resource)
		if !r.sees(p, n.Fields) {
			hidden = true
			continue
		}
		row["resource"], row["operation"], row["fields"], row["rule_version_id"] = n.Resource, n.Operation, append([]string{}, n.Fields...), id
		verdict, refusedBy := r.requirement(p, fid, n)
		row["verdict"] = verdict
		switch verdict {
		case certainYes:
			row["reason"] = whyEvery
			if move, ok := p.res.ActionByName(n.Operation); ok && move.Field != "" {
				row["reason"], row["field"] = whyChanges, move.Field
				if len(move.From) > 0 {
					row["reason"], row["from"] = whyFrom, slices.Clone(move.From)
				}
			}
		case certainNo:
			row["reason"] = whyRefused
			if refusedBy != "" {
				row["row"] = refusedBy
			}
		default:
			row["reason"] = whyEach
		}
		// Group only identical visible answers, including the rule version and row.
		key, _ := json.Marshal(row)
		if prev := grouped[string(key)]; prev != nil {
			row = prev
		} else {
			grouped[string(key)] = row
			out = append(out, row)
		}
		sources, _ := row["sources"].([]model.RequirementSource)
		for _, src := range n.Sources {
			if !slices.Contains(sources, src) {
				sources = append(sources, src)
			}
		}
		row["sources"] = sources
	}
	if hidden {
		out = append(out, model.Record{"phase": uncertain, "verdict": uncertain, "reason": whyUnseen, "fields": []string{}})
	}
	return model.Record{"requirements": out}
}

// Requirements is a ReadOp so discovery, scope checks and batch all use
// the same operation as a direct POST.
func (j *Judge) Requirements(walk func(any) []model.Requirement, next func(any, time.Time) (time.Time, bool)) model.ReadOp {
	text := model.Record{"type": "string"}
	item := model.Record{"type": "object", "required": []string{"phase", "fields", "reason", "verdict"}, "properties": model.Record{
		"resource": text, "phase": text, "operation": text, "rule_version_id": text, "fields": model.Record{"type": "array", "items": text},
		"verdict": model.Record{"type": "string", "enum": []string{certainYes, certainNo, uncertain}}, "reason": model.Record{"type": "string", "enum": []string{whyEvery, whyChanges, whyFrom, whyRefused, whyEach, whyUnseen}},
		"row": text, "sources": model.Record{"type": "array", "items": model.Record{"type": "object", "required": []string{"field"}, "properties": model.Record{"step_id": text, "field": text}}},
		"field": text, "from": model.Record{"type": "array", "items": text}}}
	return model.ReadOp{Name: "requirements", Summary: "Check what the account of this flow needs", Comment: "Send {}. Checks the rules now. An unknown answer needs review. Nothing is saved or started.", Required: []string{"definition", "flow_id"},
		Body:   model.Record{"type": "object", "additionalProperties": false, "properties": model.Record{}},
		Answer: model.Record{"type": "object", "required": []string{"requirements"}, "properties": model.Record{"requirements": model.Record{"type": "array", "items": item}, "next": model.Record{"type": "string", "format": "date-time"}}},
		Run: func(ctx context.Context, rd model.Reader, req model.Request, ask model.Asks, rec, body model.Record) (model.Record, error) {
			if len(body) != 0 {
				return nil, &model.Answer{Status: 400, Code: model.CodeInvalidBody, Detail: "Send an empty object."}
			}
			def := rec["definition"]
			out := (review{j, ctx, rd, req, ask}).requirements(rec, walk(def))
			if at, ok := next(def, req.At); ok {
				out["next"] = at.UTC().Format(time.RFC3339Nano)
			}
			return out, nil
		}}
}

// SourceWarnings asks about get under the flow account only where the
// caller can see the decision, its active version and the table itself.
// Law: Untouched.always_sound
func (j *Judge) SourceWarnings(driver string, walk func(any, func(string, string, string, bool))) func(context.Context, model.Reader, model.Request, model.Asks, model.Record) []any {
	return func(ctx context.Context, rd model.Reader, req model.Request, ask model.Asks, v model.Record) []any {
		// A drive reads the version again at every step.
		if req.Handler == driver || credentialFrom(ctx).Kind == TokenRun {
			return nil
		}
		r := review{j, ctx, rd, req, ask}
		fid := versionlife.Str(v, "flow_id")
		plans := map[string]*Plan{}
		type key struct {
			res, field string
			before     bool
		}
		warn := map[key]bool{}
		var out []any
		walk(v["definition"], func(resource, field, at string, before bool) {
			if resource == "" || len(out) >= 100 {
				return
			}
			k := key{resource, field, before}
			if _, checked := warn[k]; !checked {
				if _, seen := plans[resource]; !seen {
					plans[resource], _ = r.current(resource)
				}
				p := plans[resource]
				phase := "step"
				if before {
					phase = "before"
				}
				warn[k] = p != nil && r.required(p, fid, model.Requirement{Phase: phase, Resource: resource, Operation: "get", Fields: []string{field}}) != certainYes
			}
			if warn[k] {
				out = append(out, model.Record{"code": model.WarnHiddenSource, "field": at, "detail": "The flow account may not see this field. A missing value can become null and clear the destination."})
			}
		})
		return out
	}
}
