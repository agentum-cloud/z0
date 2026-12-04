// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// exampleDoc is a document of testdata/examples, plain JSON: the tables of one file and the meta rows of another, "who" naming the admins
// given (none: every person).
func exampleDoc(t *testing.T, tables, meta string, admins ...string) (Document, []byte) {
	t.Helper()
	read := func(name string) (m map[string]any) {
		b, err := os.ReadFile("testdata/examples/" + name + ".json")
		if err == nil {
			err = json.Unmarshal(b, &m)
		}
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := read(tables)
	rows := read(meta)["meta"].(map[string]any)
	if len(admins) > 0 {
		rows["who"] = admins
	}
	m["meta"] = rows
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDocument(b)
	if err != nil {
		t.Fatal(err)
	}
	return d, b
}

func names(ns ...string) []any {
	out := make([]any, len(ns))
	for i, n := range ns {
		out[i] = n
	}
	return out
}

// tplCatalogue is a catalogue the examples are checked against: hand built, with the resources of each example's own words.
func tplCatalogue(extra ...string) Catalogue {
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
		if name == "api_key" {
			r.Scopes = []string{"identity:keys"}
		}
		return r
	}
	cat := Catalogue{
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
		cat[n] = res(n, nil)
	}
	return cat
}

// colsL is the columns of the tests: the golden ones, and a second column on the amount (two cells of one row on one field).
var colsL = strings.Replace(cols, `{"key":"writers"`, `{"key":"amount2","title":"A2","source":"record","field":"amount"},
 {"key":"actor","title":"Actor","source":"$actor","field":"id"},
 {"key":"anonymous2","title":"Anonymous","source":"$request","field":"anonymous"},
 {"key":"writers"`, 1)

func tbl(key, resource, columns, rows string) string {
	return fmt.Sprintf(`{"key":%q,"title":"T","resource":%q,"columns":%s,"rows":%s}`, key, resource, columns, rows)
}

func lintDoc(tables ...string) string {
	return `{"schema":1,"tables":[` + strings.Join(tables, ",") + `],"meta":` + metaOne + `}`
}

func orderDoc(rows ...string) string {
	return lintDoc(tbl("orders", "order", colsL, "["+strings.Join(rows, ",")+"]"))
}

func rowL(key, when, effect string) string {
	return fmt.Sprintf(`{"key":%q,"title":"R","when":%s,"effect":%q}`, key, when, effect)
}

func (l *lc) reportOf(id string) string {
	l.t.Helper()
	var s string
	if err := l.db.QueryRow(context.Background(), `SELECT coalesce(report::text, 'null') FROM policy_versions WHERE id = $1`, id).Scan(&s); err != nil {
		l.t.Fatal(err)
	}
	return s
}

// edit changes the JSON of a document and parses it again.
func edit(t *testing.T, b []byte, fn func(m map[string]any)) Document {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	out, _ := json.Marshal(m)
	d, err := ParseDocument(out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return d
}

// colsW is colsL, the columns of the tests of the sources.
var colsW = strings.Replace(cols, `{"key":"writers"`, `{"key":"amount2","title":"A2","source":"record","field":"amount"},
 {"key":"token","title":"Token","source":"$request","field":"token"},
 {"key":"scopes","title":"Scopes","source":"$request","field":"scopes"},
 {"key":"via","title":"Via","source":"$actor","field":"via"},
 {"key":"present","title":"Present","source":"$actor","field":"present"},
 {"key":"writers"`, 1)
