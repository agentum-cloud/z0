// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// valueReads follows the same distinction as Value: a direct reference, a term,
// or a literal (including a whole JSON document).
func valueReads(at string, x any, visit func(condition.ReadSite)) error {
	switch v := x.(type) {
	case string:
		if strings.HasPrefix(v, "$") {
			if !reference.MatchString(v) {
				return fmt.Errorf("%s: malformed reference", at)
			}
			visit(condition.ReadSite{Pointer: at, Name: v})
		}
	case map[string]any:
		if _, ok := v[LiteralKey]; ok && len(v) == 1 {
			return nil
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		term, err := condition.ParseValue(raw)
		if err != nil {
			return err
		}
		term.Reads(at, visit)
	}
	return nil
}

// memberReads takes values at the operation's parameter and body slots. The inputs
// and the new of evaluate are other sets of slots, even when an input is named "literal".
func memberReads(at, operation string, values map[string]any, visit func(condition.ReadSite)) error {
	return visitMembers(at, operation, values, func(path string, value any) error {
		return valueReads(path, value, visit)
	})
}

func visitMembers(at, operation string, values model.Record, visit func(string, any) error) error {
	for _, k := range keys(values) {
		p := at + "/" + model.PointerToken(k)
		if operation == EvaluateID && slices.Contains(evaluateObjects, k) {
			if inputs, ok := values[k].(map[string]any); ok {
				if err := visitMembers(p, "", inputs, visit); err != nil {
					return err
				}
				continue
			}
		}
		if err := visit(p, values[k]); err != nil {
			return err
		}
	}
	return nil
}

// reads visits the uses in one step. walkSteps visits the steps of an each separately.
func (s Step) reads(visit func(condition.ReadSite)) error {
	if s.When != nil {
		s.When.Reads("/when", visit)
	}
	if s.End != nil {
		s.End.Reads("/end", visit)
	}
	if s.Compute != nil {
		return memberReads("/compute", "", s.Compute, visit)
	}
	if s.Wait != nil {
		if s.Wait.Until != nil {
			s.Wait.Until.Reads("/wait/until", visit)
		}
		if err := valueReads("/wait/record/id", s.Wait.ID, visit); err != nil {
			return err
		}
		return valueReads("/wait/deadline", s.Wait.Deadline, visit)
	}
	if s.Each != nil {
		return memberReads("/each/parameters", s.Each.Operation, s.Each.Parameters, visit)
	}
	if err := memberReads("/parameters", s.Operation, s.Parameters, visit); err != nil {
		return err
	}
	if err := memberReads("/requestBody", s.Operation, s.Body, visit); err != nil {
		return err
	}
	if s.Undo != nil {
		if err := memberReads("/compensate/parameters", s.Undo.Operation, s.Undo.Parameters, visit); err != nil {
			return err
		}
		return memberReads("/compensate/requestBody", s.Undo.Operation, s.Undo.Body, visit)
	}
	return nil
}

// Sources lists the leaves which can read a field omitted by a get.
// A computed cell is checked where its own inputs are read.
func (o Ops) Sources(def any, visit func(resource, field, pointer string, before bool)) {
	_, input := o.triggerOn(def)
	type source struct{ resource, field string }
	outputs := map[string]source{}
	items := map[string]string{}
	_ = walkAt(def, func(s Step, p string) {
		if s.Each != nil {
			for _, b := range s.Each.Body {
				items[b.ID] = o.c.ops[s.Each.Operation].resource.Name
			}
		}
		if op, ok := o.c.ops[s.Operation]; ok && s.Operation != EvaluateID {
			for alias, f := range s.Outputs {
				outputs["$steps."+s.ID+"."+alias] = source{op.resource.Name, f}
			}
		}
		_ = s.reads(func(site condition.ReadSite) {
			switch slot, f, _ := strings.Cut(site.Name, "."); slot {
			case "$input":
				visit(input, f, p+site.Pointer, true)
			case "$item":
				visit(items[s.ID], f, p+site.Pointer, false)
			case "$steps":
				if from, ok := outputs[site.Name]; ok {
					visit(from.resource, from.field, p+site.Pointer, false)
				}
			}
		})
	})
}
