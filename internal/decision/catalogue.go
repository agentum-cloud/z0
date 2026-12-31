// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

type ruleField struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Enum    []string `json:"enum,omitempty"`
	Empty   bool     `json:"empty"`
	Cmps    []string `json:"cmps"`
	Refused []string `json:"refused,omitempty"`
}

// RuleCatalogue builds only the requested pages, once per application.
// No record or decision in force is read.
func RuleCatalogue(cat App) func(string) any {
	pages := map[string]func() []ruleField{}
	for name, r := range cat.Resources {
		pages[name] = sync.OnceValue(func() []ruleField { return ruleFields(cat, r) })
	}
	return func(name string) any {
		if page := pages[name]; page != nil {
			return page()
		}
		return nil
	}
}

func ruleFields(cat App, r model.Resource) []ruleField {
	decl := declOf(cat, r, nil)
	var out []ruleField
	for _, slot := range []string{condition.Subject, "old", "new", "actor", "request"} {
		for _, field := range decl[slot] {
			if field.Secret || field.Name == model.WritersName && slot != "request" {
				continue
			}
			f := ruleField{Name: field.Name, Kind: field.Kind, Enum: field.Values, Empty: nullable(r, field.Name)}
			if slot != condition.Subject {
				f.Name = "$" + slot + "." + field.Name
				f.Empty = true
			}
			if slot == "actor" || slot == "request" {
				f.Enum = closedValues(cat, r, f.Name)
				switch f.Name {
				case "$actor.present", "$request.anonymous", "$request.action", "$request.kind", "$request.handler", "$request.at":
					f.Empty = false
				}
			}
			// A generated field, for example, can only be read on some actions.
			action := ""
			if !cat.accepts(r.Name, f.Name, "eq", nil, action) {
				for _, a := range actions(r) {
					if cat.accepts(r.Name, f.Name, "eq", nil, a) {
						action = a
					} else {
						f.Refused = append(f.Refused, a)
					}
				}
				if action == "" {
					continue
				}
			}
			for _, op := range condition.Comparisons() {
				if cat.accepts(r.Name, f.Name, string(op), f.sample(op), action) {
					f.Cmps = append(f.Cmps, string(op))
				}
			}
			if len(f.Cmps) > 0 {
				out = append(out, f)
			}
		}
	}
	return out
}

func (cat App) accepts(resource, name, op string, value any, action string) bool {
	when := model.Record{"field": name, op: value}
	if action != "" {
		when = model.Record{"all": []any{model.Record{"field": "$request.action", "eq": action}, when}}
	}
	raw, _ := json.Marshal(when)
	_, err := saved(CheckDecisionTable(cat, resource, []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"rows":[{"key":"check","then":{"effect":"deny"},"when":`+string(raw)+`}]}`)))
	return err == nil
}

func (f ruleField) sample(op model.Cmp) any {
	var value any = "x"
	switch f.Kind {
	case "int", "decimal":
		value = 1
	case "bool":
		value = true
	case "phone":
		value = "+14155552671"
	case "url":
		value = "https://example.com"
	case "ip":
		value = "192.0.2.1"
	case "cidr":
		value = "192.0.2.0/24"
	case "domain":
		value = "example.com"
	case "email":
		value = "a@example.com"
	case "ref", "uuid":
		value = "00000000-0000-4000-8000-000000000001"
	case "date":
		value = "2026-01-01"
	case "time":
		value = "2026-01-01T00:00:00Z"
	}
	if len(f.Enum) > 0 {
		value = f.Enum[0]
	}
	if op.IsSetCmp() || strings.HasPrefix(f.Kind, "[]") && (op == model.Eq || op == model.Ne) {
		return model.Record{"set": []any{value}}
	}
	if slices.Contains([]model.Cmp{model.In, model.NotIn}, op) {
		return []any{value}
	}
	return value
}
