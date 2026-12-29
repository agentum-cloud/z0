// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// fixed binds only facts shared by every record and every invocation in this
// phase. In particular an unknown old value is not a SQL NULL. A deny whose
// condition might hold prevents a promise even beside an unconditional allow.
// Law: Controls.known_sound
func (p *Plan) fixed(f Facts, n *condition.Node) model.Tri {
	if n == nil {
		return model.TriTrue
	}
	switch n.Op {
	case model.Not:
		switch p.fixed(f, &n.Subs[0]) {
		case model.TriTrue:
			return model.TriFalse
		case model.TriFalse:
			return model.TriTrue
		}
	case model.All, model.Any:
		yes, no := model.TriTrue, model.TriFalse
		if n.Op == model.Any {
			yes, no = no, yes
		}
		result := yes
		for i := range n.Subs {
			v := p.fixed(f, &n.Subs[i])
			if v == no {
				return no
			}
			if v == model.TriUnknown {
				result = v
			}
		}
		return result
	default:
		stable := func(s string) bool {
			switch s {
			case "$actor.id", "$actor.present", "$actor.owner", "$request.kind", "$request.action", "$request.anonymous", "$request.handler", "$request.token":
				return true
			}
			return false
		}
		if !stable(n.Field) {
			return model.TriUnknown
		}
		for _, v := range n.Vals {
			if v.Kind == condition.Ref && !stable(v.RefText()) {
				return model.TriUnknown
			}
		}
		if v, ok := p.known(f, *n); ok {
			return v
		}
	}
	return model.TriUnknown
}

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
	var allows, denies []match
	for i := range p.rows {
		row := &p.rows[i]
		v := p.fixed(f, row.when)
		if v == model.TriFalse {
			continue
		}
		m := match{row: row, always: v == model.TriTrue}
		if row.then.Effect == deny {
			denies = append(denies, m)
		} else {
			allows = append(allows, m)
		}
	}
	_, all, ok, _ := scopeOf(allows, denies, fields)
	switch {
	case !ok:
		return certainNo
	case all:
		return certainYes
	}
	return uncertain
}

func (r review) required(p *Plan, flow string, n model.Requirement) string {
	if n.Unsupported || p == nil || p.Closed != "" {
		return uncertain
	}
	cr, err := credentialFor(r.ctx, r.rd, flow, p.owner)
	if err != nil || flow == "" {
		return uncertain
	}
	f := Facts{actor: flow, present: true, kind: string(model.KindService), owner: cr.Owner, action: n.Operation}
	if n.Phase != "before" {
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
				return uncertain
			}
		}
		if !onlyNamed && base == certainYes {
			for _, field := range p.res.Fields {
				if !field.HookSet && p.access(f, []string{field.Name}) != certainYes {
					return uncertain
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
			return uncertain
		}
	}
	if base == certainNo {
		return certainNo
	}
	// A hook can change other fields or write other records under their own rules.
	if p.res.Hook != nil && n.Operation != "get" && n.Operation != "list" {
		return uncertain
	}
	if p.access(f, n.Written) != certainYes {
		return uncertain
	}
	if len(n.Fields) > 0 {
		f.action = "get"
		if p.access(f, n.Fields) != certainYes {
			return uncertain
		}
	}
	return certainYes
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
	for _, n := range needs {
		row := model.Record{"phase": n.Phase, "verdict": uncertain, "reason": "Needs review", "fields": []string{}}
		if parent == nil || n.Resource == "" {
			hidden = true
			continue
		}
		p, id := r.current(n.Resource)
		if !r.sees(p, n.Fields) {
			hidden = true
			continue
		}
		out = append(out, row)
		row["resource"], row["operation"], row["fields"], row["rule_version_id"] = n.Resource, n.Operation, append([]string{}, n.Fields...), id
		verdict := r.required(p, fid, n)
		row["verdict"] = verdict
		switch verdict {
		case certainYes:
			row["reason"] = "The current rule allows this operation on every record."
			if move, ok := p.res.ActionByName(n.Operation); ok && move.Field != "" {
				row["reason"] = "The rule allows this step when " + move.Field + " changes."
				if len(move.From) > 0 {
					row["reason"] = "The rule allows this step when " + move.Field + " starts at " + strings.Join(move.From, " or ") + "."
				}
			}
		case certainNo:
			row["reason"] = "The current rule refuses this operation."
		default:
			row["reason"] = "Check conditions, membership and field limits for each record."
		}
	}
	if hidden {
		out = append(out, model.Record{"phase": uncertain, "verdict": uncertain, "reason": "Needs review", "fields": []string{}})
	}
	return model.Record{"requirements": out}
}

// Requirements is a ReadOp so discovery, scope checks and batch all use
// the same operation as a direct POST.
func (j *Judge) Requirements(walk func(any) []model.Requirement, next func(any, time.Time) (time.Time, bool)) model.ReadOp {
	text := model.Record{"type": "string"}
	item := model.Record{"type": "object", "required": []string{"phase", "fields", "reason", "verdict"}, "properties": model.Record{
		"resource": text, "phase": text, "operation": text, "rule_version_id": text, "fields": model.Record{"type": "array", "items": text},
		"verdict": model.Record{"type": "string", "enum": []string{certainYes, certainNo, uncertain}}, "reason": text}}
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
