// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"maps"
	"slices"
	"strconv"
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

func (o Ops) claimed(res, op string, written []string) bool {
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
	return claimed
}

// Requirements uses the same walk as Names. An item call first opens its
// target, including when it only needs the revision for an undo.
func (o Ops) Requirements(def any) (out []model.Requirement) {
	add := func(phase, res, op string, fields, written []string, sources ...model.RequirementSource) {
		fields = slices.Concat(fields, written)
		slices.Sort(fields)
		claimed := o.claimed(res, op, written)
		out = append(out, model.Requirement{Phase: phase, Resource: res, Operation: op, Fields: slices.Compact(fields), Written: written, Unsupported: claimed, Sources: sources})
	}
	trig, err := TriggerOf(def)
	typ, on := o.triggerOn(def)
	if err != nil || typ != "" && on == "" {
		out = append(out, model.Requirement{Unsupported: true})
	}
	if on != "" {
		fields := observed(trig.Criteria, slices.Clone(trig.Fields))
		sources := []model.RequirementSource{{Field: base + "/trigger"}}
		var stepID, at string
		collect := func(site condition.ReadSite) {
			slot, field, ok := strings.Cut(site.Name, ".")
			if ok && (slot == "$input" || slot == "$new" || slot == "$old") {
				fields = append(fields, field)
				sources = append(sources, model.RequirementSource{StepID: stepID, Field: at + site.Pointer})
			}
		}
		if trig.Criteria != nil {
			trig.Criteria.Reads(base+"/trigger/criteria", collect)
		}
		if err := walkAt(def, func(s Step, p string) {
			stepID, at = s.ID, p
			if err := s.reads(collect); err != nil {
				out = append(out, model.Requirement{Unsupported: true})
			}
		}); err != nil {
			out = append(out, model.Requirement{Unsupported: true})
		}
		if trig.At.Field != "" {
			fields = append(fields, trig.At.Field)
			add("before", on, "list", fields, nil, sources...)
		}
		add("before", on, "get", fields, nil, sources...)
		add("manual", on, "get", fields, nil, sources...)
	}
	call := func(step, at, phase, id string, params, body map[string]any, fields []string, reads ...model.RequirementSource) {
		source := func(path string) model.RequirementSource {
			return model.RequirementSource{StepID: step, Field: at + path}
		}
		operation := source("/operationId")
		op, r, ok := o.Find(id)
		if !ok {
			out = append(out, model.Requirement{Phase: phase, Unsupported: true})
			return
		}
		if _, has := params["id"]; has && op.Name != "get" {
			add(phase, r.Name, "get", nil, nil, source("/parameters/id"))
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
		written := keys(body)
		var sources []model.RequirementSource
		for _, key := range written {
			src := source("/requestBody/" + model.PointerToken(key))
			sources = append(sources, src)
			if f, ok := r.Field(key); ok && f.Type == model.Ref && body[key] != nil {
				add(phase, f.Target, "get", nil, nil, src)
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
					add(phase, edge.From, "delete", nil, nil, operation)
					cascade(child)
				}
			}
			cascade(r)
		}
		if op.Action != nil && op.Action.Field != "" {
			written = append(written, op.Action.Field)
		}
		if len(sources) == 0 {
			sources = append(sources, operation)
		}
		add(phase, r.Name, op.Name, fields, written, append(sources, reads...)...)
		if id == EvaluateID || op.Read != nil || op.Needs == model.StateDeleted {
			out[len(out)-1].Unsupported = true
		}
	}
	err = walkAt(def, func(s Step, at string) {
		switch {
		case s.Wait != nil:
			add("wait", s.Wait.Resource, "get", observed(s.Wait.Until, nil), nil, model.RequirementSource{StepID: s.ID, Field: at + "/wait/record/resource"})
		case s.Each != nil:
			call(s.ID, at+"/each", "each", s.Each.Operation, s.Each.Parameters, nil, s.Each.Fields, s.readSources(at)...)
		case s.Operation != "":
			call(s.ID, at, "step", s.Operation, s.Parameters, s.Body, slices.Collect(maps.Values(s.Outputs)), s.readSources(at)...)
		case s.Delay <= 0 && s.Compute == nil:
			out = append(out, model.Requirement{Unsupported: true})
		}
		if s.Undo != nil {
			call(s.ID, at+"/compensate", "compensate", s.Undo.Operation, s.Undo.Parameters, s.Undo.Body, nil)
		}
	})
	if err != nil {
		out = append(out, model.Requirement{Unsupported: true})
	}
	return out
}

// readSources points to the aliases that keep an answer or the leaves that read an item.
func (s Step) readSources(at string) (sources []model.RequirementSource) {
	for _, alias := range keys(s.Outputs) {
		sources = append(sources, model.RequirementSource{StepID: s.ID, Field: at + "/outputs/" + model.PointerToken(alias)})
	}
	if s.Each != nil {
		for i, b := range s.Each.Body {
			p := at + "/steps/" + strconv.Itoa(i)
			_ = b.reads(func(site condition.ReadSite) {
				if strings.HasPrefix(site.Name, "$item.") {
					sources = append(sources, model.RequirementSource{StepID: b.ID, Field: p + site.Pointer})
				}
			})
		}
	}
	return sources
}

func walkAt(def any, visit func(Step, string)) error {
	steps, err := StepsOf(def)
	for i, s := range steps {
		p := base + "/steps/" + strconv.Itoa(i)
		visit(s, p)
		if s.Each != nil {
			for j, b := range s.Each.Body {
				visit(b, p+"/steps/"+strconv.Itoa(j))
			}
		}
	}
	return err
}
