// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// A Field is a column of a resource a row may test: its kind as the catalogue gives it ("string", "int", "bool", "time", "date",
// "decimal", "ref"...), its closed domain when it has one (an Enum), and the digits after the point of a decimal.
type Field struct {
	Name     string
	Kind     string
	Enum     []string
	Scale    int
	Required bool // the record never holds NULL here (the schema requires it, or z0 sets it): a deny row cannot meet a NULL on it
	System   bool // id, created_at, updated_at, created_by, updated_by: a row may test them, a patch never sets them
}

// A Resource is what a table may name of a resource of the running app: the actions a row may test and the fields of its record.
type Resource struct {
	Name    string
	Actions []string // every operation name and "read" (a get and a list together)
	Fields  map[string]Field
	Writers bool // the resource keeps the set of the actors that wrote each record
}

// A Catalogue is the running app as a document is checked against it: its resources by name. The closed domains of a column (an
// Enum's values, the actions, the kinds, a boolean) are read from it, so a document is judged against the release that serves it.
type Catalogue map[string]Resource

// The kinds of a caller a row may test; "unknown" and "system" are never issued to a token but a row may name them.
var Kinds = []string{"person", "agent", "service", "unknown", "system"}

var comparableKinds = []string{"string", "int", "bool", "time", "text", "date", "decimal", "ref", "email", "phone", "url", "domain", "ip", "cidr"}

var snake = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// NewCatalogue reads the catalogue of the schemas an app runs, through the public z0.Operations and the fields the schemas declare: no
// second list of what the app can do. A resource is named as z0 names it (the type's name in snake case).
func NewCatalogue(schemas []z0.Interface) (Catalogue, error) {
	ops, err := z0.Operations(schemas)
	if err != nil {
		return nil, err
	}
	byRes := map[string][]z0.Operation{}
	for _, o := range ops {
		if o.Resource != "" {
			byRes[o.Resource] = append(byRes[o.Resource], o)
		}
	}
	cat := Catalogue{}
	for _, s := range schemas {
		t := reflect.TypeOf(s)
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		name := strings.ToLower(snake.ReplaceAllString(t.Name(), "${1}_${2}"))
		rows, ok := byRes[name]
		if !ok {
			return nil, fmt.Errorf("policy: the resource of %s is not among the operations of the schemas", t.Name())
		}
		r := Resource{Name: name, Fields: map[string]Field{}, Actions: []string{"read"}}
		if w, ok := any(s).(interface{ Writers() bool }); ok {
			r.Writers = w.Writers()
		}
		enums := map[string][]string{}
		required := map[string]bool{}
		for _, o := range rows {
			if !slices.Contains(r.Actions, o.Name) {
				r.Actions = append(r.Actions, o.Name)
			}
			if o.Name == "get" {
				var sch struct {
					Properties map[string]struct {
						Enum   []string `json:"enum"`
						Format string   `json:"format"`
					} `json:"properties"`
					Required []string `json:"required"`
				}
				if err := json.Unmarshal(o.OutputSchema, &sch); err != nil {
					return nil, fmt.Errorf("policy: the record of %s: %w", name, err)
				}
				for _, k := range sch.Required {
					required[k] = true
				}
				for k, p := range sch.Properties {
					enums[k] = p.Enum
					if p.Format == "uuid" { // an id or an edge
						r.Fields[k] = Field{Name: k, Kind: "ref", System: k == "id", Required: k == "id"}
					}
				}
			}
		}
		for _, k := range []string{"created_at", "updated_at"} {
			r.Fields[k] = Field{Name: k, Kind: "time", System: true, Required: true}
		}
		for _, k := range []string{"created_by", "updated_by"} {
			r.Fields[k] = Field{Name: k, Kind: "string", System: true}
		}
		for _, f := range s.Fields() {
			fi := f.Info()
			if fi.Secret || !slices.Contains(comparableKinds, fi.Kind) {
				continue
			}
			r.Fields[fi.Name] = Field{Name: fi.Name, Kind: fi.Kind, Enum: enums[fi.Name], Scale: fi.Scale, Required: required[fi.Name]}
		}
		slices.Sort(r.Actions)
		cat[name] = r
	}
	return cat, nil
}
