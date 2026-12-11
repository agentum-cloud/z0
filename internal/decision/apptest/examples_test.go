// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// resourceOf is a hand-built resource of the examples: its fields, and its moves, which an action of a row names; the system columns
// (id, created_by, ...) are every resource's. A move goes from any state to its own of the field state.
func resourceOf(name string, moves []string, fields ...model.Field) model.Resource {
	r := model.Resource{Name: name, Plural: name + "s", Fields: fields}
	if len(moves) > 0 {
		r.Fields = append(r.Fields, model.Field{Name: "state", Type: model.String, Optional: true, Enum: moves})
	}
	for _, m := range moves {
		r.Moves = append(r.Moves, model.Move{Name: m, Field: "state", To: m, Any: true})
	}
	return r
}

func fieldOf(name string, t model.Type) model.Field { return model.Field{Name: name, Type: t} }

// exampleCatalogue is a catalogue the examples are checked against: hand built, with the resources of each example's own words.
func exampleCatalogue(extra ...string) decision.App {
	rs := []model.Resource{
		resourceOf("item", nil),
		resourceOf("note", nil),
		resourceOf("project", nil, fieldOf("team_id", model.String)),
		resourceOf("project_member", nil, fieldOf("person", model.String), fieldOf("team_id", model.String), fieldOf("active", model.Bool), fieldOf("role", model.String)),
		resourceOf("setting", []string{"confirm", "reject"}, fieldOf("redacted", model.Bool)),
		resourceOf("api_key", nil, fieldOf("name", model.String), fieldOf("actor", model.String), fieldOf("kind", model.String)),
		resourceOf("flow", nil),
		resourceOf("flow_version", []string{"activate", "retire", "discard"}),
		resourceOf("flow_run", []string{"retry", "pause", "resume", "compensate", "terminate"}),
		resourceOf("flow_step", nil),
		resourceOf("flow_wait", nil),
	}
	for _, n := range extra {
		rs = append(rs, resourceOf(n, nil))
	}
	// the modules' scopes no operation names, declared by their schemas (settings:read and :update are the setting's own)
	for i := range rs {
		switch rs[i].Name {
		case "setting":
			rs[i].Scopes = []string{"settings:reveal"}
		case "api_key":
			rs[i].Scopes = []string{"identity:keys"}
		}
	}
	return decision.AppOf(rs)
}
