// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

const (
	maxCells         = 32
	maxComputedBytes = 64 << 10
)

// cells checks every value against the same declarations. Only the caller
// publishes the resulting fields, together, for end and later steps.
// Law: FlowCompute.no_sibling
func (v *checker) cells(at string, x any) []condition.Field {
	cells, _ := x.(map[string]any)
	switch {
	case len(cells) == 0:
		v.fail(at, faultWrongType, "compute needs an object of 1 to 32 cells")
		return nil
	case len(cells) > maxCells:
		v.fail(at, faultTooLarge, "compute takes at most 32 cells")
		return nil
	}
	var out []condition.Field
	literals := map[string]any{}
	for _, name := range keys(cells) {
		p := at + "/" + model.PointerToken(name)
		if !nodeName.MatchString(name) {
			v.fail(p, faultBadName, "allowed: [a-z][a-z0-9_]{0,39}")
			continue
		}
		value := cells[name]
		direct := false
		switch t := value.(type) {
		case string:
			if strings.HasPrefix(t, "$") {
				if !reference.MatchString(t) {
					v.fail(p, condition.FaultUnknownPath, "expected a field reference")
					continue
				}
				value = map[string]any{"ref": t}
				direct = true
			}
		case map[string]any:
			if lit, ok := t[LiteralKey]; ok && len(t) == 1 {
				value = lit
				p += "/literal"
				switch lit.(type) {
				case []any, map[string]any:
					v.fail(p, faultWrongType, "a cell holds a scalar")
					continue
				}
			}
		case []any:
			v.fail(p, faultWrongType, "a cell holds a scalar")
			continue
		}
		if _, term := value.(map[string]any); !term {
			literals[name] = value
		}
		term := condition.Value{Kind: condition.Nil}
		var err error
		if value != nil {
			raw, _ := json.Marshal(value)
			term, err = condition.ParseValue(raw)
		}
		var kind string
		if err == nil {
			kind, err = term.Check(v.slots)
		}
		if err != nil {
			v.condFaults(p, err, direct)
			continue
		}
		if model.FitsParam("int", value) {
			kind = "int"
		}
		f := column(name, kind)
		if term.Kind == condition.Ref {
			slot := term.Slot
			if slot == "steps" {
				slot += "." + term.Step
			}
			for _, src := range v.slots[slot] {
				if src.Name == term.Field {
					f = src
					f.Name = name
					break
				}
			}
		}
		out = append(out, f)
	}
	if !fitsCells(literals) {
		v.fail(at, faultTooLarge, "the result of compute exceeds 64 KiB")
	}
	return out
}

func (v *checker) numericCell(ref map[string]any) bool {
	name, _ := ref["ref"].(string)
	m := reference.FindStringSubmatch(name)
	return m != nil && v.steps[m[2]] && slices.ContainsFunc(v.slots[m[1]], func(f condition.Field) bool {
		return f.Name == m[3] && (f.Kind == "decimal" || f.Kind == "int")
	})
}

func fitsCells(out map[string]any) bool {
	b, err := json.Marshal(map[string]any{"ok": out})
	return err == nil && len(b) <= maxComputedBytes
}

// Compute returns the cells or the failure kept under no.
// The environment and its instant are unchanged.
// Law: FlowCompute.order_independent
func Compute(s Step, env condition.Env) (map[string]any, map[string]any) {
	out := make(map[string]any, len(s.Compute))
	var first string
	// Law: FlowCompute.all_or_nothing
	for name, cell := range s.Compute {
		x, ok := Value(cell, false, env)
		if !ok || !cellValue(x) {
			// Law: FlowCompute.least_failure
			if first == "" || name < first {
				first = name
			}
			continue
		}
		out[name] = x
	}
	if first != "" {
		return nil, map[string]any{"code": IncidentValue, "cell": first}
	}
	if !fitsCells(out) {
		return nil, map[string]any{"code": faultTooLarge}
	}
	return out, nil
}

func cellValue(x any) bool {
	switch x.(type) {
	case nil, string, bool, json.Number:
		return len(model.JSONFaults(x)) == 0
	}
	return false
}

// A computed answer has exactly the declared keys, even for NULL.
// Law: FlowCompute.cell_value
func (s Step) computed(row map[string]any) bool {
	o, _ := row["outcome"].(map[string]any)
	if len(o) != 1 {
		return false
	}
	if row["status"] == StepFailed {
		no, _ := o["no"].(map[string]any)
		if no["code"] == faultTooLarge {
			return len(no) == 1
		}
		_, named := s.Compute[versionlifeStr(no, "cell")]
		return named && len(no) == 2 && no["code"] == IncidentValue
	}
	ok, _ := o["ok"].(map[string]any)
	if row["status"] != StepCompleted || len(ok) != len(s.Compute) || !fitsCells(ok) {
		return false
	}
	for name := range s.Compute {
		if x, found := ok[name]; !found || !cellValue(x) {
			return false
		}
	}
	return true
}

// ValueFailure identifies a missing table result and its first dependent
// cell. The table failed, so the computation has no row.
func (s Step) ValueFailure(steps []Step, answer map[string]any) map[string]any {
	no := map[string]any{"code": IncidentValue}
	if s.Signature == nil {
		return no
	}
	values, _ := answer["outputs"].(map[string]any)
	id := s.ID
	if s.Sub != "" {
		id = s.Sub
	}
	for _, alias := range keys(s.Outputs) {
		if values[strings.TrimPrefix(s.Outputs[alias], "outputs/")] != nil {
			continue
		}
		for _, step := range steps {
			body := []Step{step}
			if step.Each != nil {
				body = step.Each.Body
			}
			for _, b := range body {
				for _, cell := range keys(b.Compute) {
					used := false
					_ = valueReads("", b.Compute[cell], func(site condition.ReadSite) { used = used || site.Name == "$steps."+id+"."+alias })
					if used {
						no["alias"], no["cell"] = alias, cell
						return no
					}
				}
			}
		}
	}
	return no
}
