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

// The places a field of the record is read in: by its name, as $old.f and
// as $new.f.
var fieldPlaces = map[string]string{"bare": "", "old": "$old.", "new": "$new."}

// A ruleName is a name that a row may read. A field stands once, with its
// places. Another name begins with $ and has none.
type ruleName struct {
	Name    string              `json:"name"`
	Places  []string            `json:"places,omitempty"`
	Kind    string              `json:"kind"`
	Enum    []string            `json:"enum,omitempty"`
	Empty   bool                `json:"empty"` // of a field: read bare
	Cmps    []string            `json:"cmps"`  // in every place
	Also    map[string][]string `json:"also,omitempty"`
	Refused map[string][]string `json:"refused,omitempty"` // the actions that cannot read it, by place
}

type ruleView struct {
	Resource string     `json:"resource"`
	Names    []ruleName `json:"names"`
}

// RuleCatalogue builds only the requested pages, once per application.
// No record or decision in force is read.
func RuleCatalogue(cat App) func(string) any {
	pages := map[string]func() ruleView{}
	for name, r := range cat.Resources {
		pages[name] = sync.OnceValue(func() ruleView { return ruleView{name, ruleNames(cat, r)} })
	}
	return func(name string) any {
		if page := pages[name]; page != nil {
			return page()
		}
		return nil
	}
}

func ruleNames(cat App, r model.Resource) (out []ruleName) {
	decl := declOf(cat, r, nil)
	if r.Private { // its rows read no record ([checkPrivate])
		decl[condition.Subject] = nil
	}
	for _, field := range decl[condition.Subject] {
		n := ruleName{Name: field.Name, Kind: field.Kind, Enum: field.Values, Empty: nullable(r, field.Name)}
		cmps := map[string][]string{}
		for _, place := range []string{"bare", "old", "new"} {
			found, refused := comparisons(cat, r, decl, fieldPlaces[place]+field.Name, n)
			if len(found) == 0 {
				continue
			}
			n.Places, cmps[place] = append(n.Places, place), found
			if len(refused) > 0 {
				if n.Refused == nil {
					n.Refused = map[string][]string{}
				}
				n.Refused[place] = refused
			}
		}
		if len(n.Places) == 0 {
			continue
		}
		n.Cmps = slices.DeleteFunc(slices.Clone(cmps[n.Places[0]]), func(op string) bool {
			return slices.ContainsFunc(n.Places, func(place string) bool { return !slices.Contains(cmps[place], op) })
		})
		for _, place := range n.Places {
			if more := slices.DeleteFunc(cmps[place], func(op string) bool { return slices.Contains(n.Cmps, op) }); len(more) > 0 {
				if n.Also == nil {
					n.Also = map[string][]string{}
				}
				n.Also[place] = more
			}
		}
		out = append(out, n)
	}
	for _, slot := range []string{"actor", "request"} {
		for _, field := range decl[slot] {
			n := ruleName{Name: "$" + slot + "." + field.Name, Kind: field.Kind}
			if r.Private && !ofRequest(n.Name) {
				continue
			}
			n.Enum = closedValues(cat, r, n.Name)
			n.Empty = !slices.Contains([]string{"$actor.present", "$request.anonymous", "$request.action", "$request.kind", "$request.handler", "$request.at"}, n.Name)
			if n.Cmps, _ = comparisons(cat, r, decl, n.Name, n); len(n.Cmps) > 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

// comparisons asks the check of a save about a row that reads name: which
// operators it takes, and for which actions it takes none. A generated field,
// for example, is read on some actions alone.
func comparisons(cat App, r model.Resource, decl map[string][]condition.Field, name string, n ruleName) (cmps, refused []string) {
	accepts := func(op model.Cmp, value any, action string) bool {
		when := model.Record{"field": name, string(op): value}
		if action != "" {
			when = model.Record{"all": []any{model.Record{"field": "$request.action", "eq": action}, when}}
		}
		raw, _ := json.Marshal(when)
		var f faults
		checkWhen(&f, cat, r, raw, decl, nil, "")
		_, err := saved(DecisionTable{Warnings: checkRows(cat, r, Table{Rows: []Row{{When: raw, Then: Then{Effect: deny}}}}, nil)}, f.err())
		return err == nil
	}
	action := ""
	if !accepts(model.Eq, nil, action) {
		for _, a := range actions(r) {
			if accepts(model.Eq, nil, a) {
				action = a
			} else {
				refused = append(refused, a)
			}
		}
		if action == "" {
			return nil, nil
		}
	}
	for _, op := range condition.Comparisons() {
		if accepts(op, n.sample(op), action) {
			cmps = append(cmps, string(op))
		}
	}
	return cmps, refused
}

// sample is a value of the kind of n for the right side of op.
func (n ruleName) sample(op model.Cmp) any {
	var value any = "x"
	switch strings.TrimPrefix(n.Kind, "[]") {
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
	if len(n.Enum) > 0 {
		value = n.Enum[0]
	}
	if op.IsSetCmp() || strings.HasPrefix(n.Kind, "[]") && (op == model.Eq || op == model.Ne) {
		return model.Record{"set": []any{value}}
	}
	if op == model.In || op == model.NotIn {
		return []any{value}
	}
	return value
}
