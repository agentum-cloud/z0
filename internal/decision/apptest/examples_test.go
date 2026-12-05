// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"slices"

	"github.com/agentum-cloud/z0/internal/decision"
)

// exampleCatalogue is a catalogue the examples are checked against: hand built, with the resources of each example's own words.
func exampleCatalogue(extra ...string) decision.App {
	std := []string{"read", "get", "list", "create", "update", "patch", "delete", "restore"}
	f := func(name, kind string, sys bool) Field { return Field{Name: name, Kind: kind, System: sys} }
	res := func(name string, actions []string, fields ...Field) Resource {
		r := Resource{Name: name, Actions: slices.Concat(std, actions), Fields: map[string]Field{"created_by": f("created_by", "string", true), "id": f("id", "ref", true)}}
		for _, fl := range fields {
			r.Fields[fl.Name] = fl
		}
		if name == "setting" {
			r.Scopes = []string{"settings:read", "settings:reveal", "settings:update"} // the module's scope, handed to the catalogue by WithScopes
		}
		if name == "flow_version" {
			r.Writers = true // the module keeps who wrote a version: the row apart-from-writers reads them
		}
		if name == "api_key" {
			r.Scopes = []string{"identity:keys"}
		}
		return r
	}
	cat := decision.App{
		"item":            res("item", nil),
		"note":            res("note", nil),
		"project":         res("project", nil, f("team_id", "string", false)),
		"project_member":  res("project_member", nil, f("person", "string", false), f("team_id", "string", false), f("active", "bool", false), f("role", "string", false)),
		"setting":         res("setting", []string{"confirm", "reject"}, f("redacted", "bool", false)),
		"api_key":         res("api_key", nil, f("name", "string", false), f("actor", "string", false), f("kind", "string", false)),
		"flow_version":    res("flow_version", []string{"publish", "activate", "retire", "discard", "renew", "adopt"}, f("high_impact", "bool", false)),
		"flow":            res("flow", nil),
		"flow_connection": res("flow_connection", nil),
		"flow_run":        res("flow_run", nil),
		"flow_step":       res("flow_step", nil),
		"flow_task":       res("flow_task", []string{"resolve"}),
		"flow_trigger":    res("flow_trigger", nil),
	}
	for _, n := range extra {
		cat.Resources[n] = res(n, nil)
	}
	return cat
}
