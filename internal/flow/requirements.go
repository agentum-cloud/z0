// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

func observed(n *condition.Node, fields []string) []string {
	if n != nil {
		n.Reads("", func(site condition.ReadSite) {
			name := strings.TrimPrefix(site.Name, "$record.")
			if name != "" && !strings.HasPrefix(name, "$") {
				fields = append(fields, name)
			}
		})
	}
	return fields
}

// Requirements uses the same walk as Names. An item call first opens its
// target, including when it only needs the revision for an undo.
func (o Ops) Requirements(def any) (out []model.Requirement) {
	add := func(phase, res, op string, fields, written []string) {
		fields = slices.Concat(fields, written)
		slices.Sort(fields)
		r := o.c.res[res]
		_, claimed := r.Only[op]
		if _, action := r.ActionByName(op); action {
			_, claimed = r.ActionOwner(op)
		} else if op == "patch" || op == "update" {
			for _, move := range r.Actions {
				if _, owned := r.ActionOwner(move.Name); owned && move.Field != "" && (op == "update" || slices.Contains(written, move.Field)) {
					claimed = true
				}
			}
		}
		out = append(out, model.Requirement{Phase: phase, Resource: res, Operation: op, Fields: slices.Compact(fields), Written: written, Unsupported: claimed})
	}
	trig, err := TriggerOf(def)
	typ, on := o.triggerOn(def)
	if err != nil || typ != "" && on == "" {
		out = append(out, model.Requirement{Unsupported: true})
	}
	if on != "" {
		fields := observed(trig.Criteria, slices.Clone(trig.Fields))
		collect := func(site condition.ReadSite) {
			slot, field, ok := strings.Cut(site.Name, ".")
			if ok && (slot == "$input" || slot == "$new" || slot == "$old") {
				fields = append(fields, field)
			}
		}
		if trig.Criteria != nil {
			trig.Criteria.Reads("", collect)
		}
		if err := walkSteps(def, func(s Step) {
			if err := s.reads(collect); err != nil {
				out = append(out, model.Requirement{Unsupported: true})
			}
		}); err != nil {
			out = append(out, model.Requirement{Unsupported: true})
		}
		if trig.At.Field != "" {
			fields = append(fields, trig.At.Field)
			add("before", on, "list", fields, nil)
		}
		add("before", on, "get", fields, nil)
		add("manual", on, "get", fields, nil)
	}
	call := func(phase, id string, params, body map[string]any, fields []string) {
		op, r, ok := o.Find(id)
		if !ok {
			out = append(out, model.Requirement{Phase: phase, Unsupported: true})
			return
		}
		if _, has := params["id"]; has && op.Name != "get" {
			add(phase, r.Name, "get", nil, nil)
		}
		if op.Name == "list" {
			for k, value := range params {
				if k == "sort" {
					name, _ := value.(string)
					fields = append(fields, strings.TrimPrefix(name, "-"))
				} else if f, ok := filtered(r, k); ok {
					fields = append(fields, f.Name)
				} else {
					fields = append(fields, k)
				}
			}
		}
		written := slices.Sorted(maps.Keys(body))
		for _, key := range written {
			if f, ok := r.Field(key); ok && f.Type == model.Ref && body[key] != nil {
				add(phase, f.Target, "get", nil, nil)
			}
		}
		if op.Op == model.OpDelete {
			// Each live child is a separate delete. Visit a resource only once, even on a cycle.
			seen := map[string]bool{r.Name: true}
			var cascade func(model.Resource)
			cascade = func(parent model.Resource) {
				for _, edge := range parent.Inbound {
					child, visible := o.c.res[edge.From]
					if !edge.Cascade || seen[edge.From] {
						continue
					}
					seen[edge.From] = true
					if !visible {
						out = append(out, model.Requirement{Phase: phase, Unsupported: true})
						continue
					}
					add(phase, edge.From, "delete", nil, nil)
					cascade(child)
				}
			}
			cascade(r)
		}
		if op.Action != nil && op.Action.Field != "" {
			written = append(written, op.Action.Field)
		}
		add(phase, r.Name, op.Name, fields, written)
		if id == EvaluateID || op.Read != nil || op.Needs == model.StateDeleted {
			out[len(out)-1].Unsupported = true
		}
	}
	err = walkSteps(def, func(s Step) {
		switch {
		case s.Wait != nil:
			add("wait", s.Wait.Resource, "get", observed(s.Wait.Until, nil), nil)
		case s.Each != nil:
			call("each", s.Each.Operation, s.Each.Parameters, nil, s.Each.Fields)
		case s.Operation != "":
			call("step", s.Operation, s.Parameters, s.Body, slices.Collect(maps.Values(s.Outputs)))
		case s.Delay <= 0:
			out = append(out, model.Requirement{Unsupported: true})
		}
		if s.Undo != nil {
			call("compensate", s.Undo.Operation, s.Undo.Parameters, s.Undo.Body, nil)
		}
	})
	if err != nil {
		out = append(out, model.Requirement{Unsupported: true})
	}
	return out
}
