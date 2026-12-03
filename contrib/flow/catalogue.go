// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// catalogue is the running app as a definition is checked against it: its operations by "resource.control" and, for each resource, the
// fields a condition may name.
type catalogue struct {
	ops    map[string]z0.Operation
	fields map[string][]z0.FieldInfo
}

var snakeCase = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// nameOf is the name of the resource of a schema, as z0 makes it (a schema is a named type, as z0.New requires).
func nameOf(s z0.Interface) string {
	t := reflect.TypeOf(s)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return strings.ToLower(snakeCase.ReplaceAllString(t.Name(), "${1}_${2}"))
}

func newCatalogue(schemas []z0.Interface) (*catalogue, error) {
	ops, err := z0.Operations(schemas)
	if err != nil {
		return nil, err
	}
	c := &catalogue{ops: map[string]z0.Operation{}, fields: map[string][]z0.FieldInfo{}}
	refs := map[string][]z0.FieldInfo{}
	for _, o := range ops {
		if o.Resource == "" {
			continue
		}
		c.ops[o.Resource+"."+o.Name] = o
		if o.Name == "get" { // the edges are the properties of the record in the form of an id
			var sch struct {
				Properties map[string]struct {
					Format string `json:"format"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(o.OutputSchema, &sch); err != nil {
				return nil, fmt.Errorf("flow: the record of %s: %w", o.Resource, err)
			}
			for k, p := range sch.Properties {
				if p.Format == "uuid" {
					refs[o.Resource] = append(refs[o.Resource], z0.FieldInfo{Name: k, Kind: "ref"})
				}
			}
		}
	}
	for _, s := range schemas {
		name := nameOf(s)
		fs := append([]z0.FieldInfo(nil), refs[name]...)
		slices.SortFunc(fs, func(a, b z0.FieldInfo) int { return strings.Compare(a.Name, b.Name) }) // a map made them: the catalogue is the same each time
		for _, f := range s.Fields() {
			fs = append(fs, f.Info())
		}
		c.fields[name] = fs
	}
	return c, nil
}
