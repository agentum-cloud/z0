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
	"unicode"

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
	System   bool // id, created_at, updated_at and the stamps (created_by, ...): a row may test them, a patch never sets them
	// Target is the resource a reference points to, "" for any other field: a path walks it. Omitted when empty, so the hash of a
	// catalogue changes only where there is an edge.
	Target string `json:",omitempty"`
}

// A Resource is what a table may name of a resource of the running app: the actions a row may test and the fields of its record.
type Resource struct {
	Name    string
	Actions []string // every operation name and "read" (a get and a list together)
	Fields  map[string]Field
	Writers bool     // the resource keeps the set of the actors that wrote each record
	Scopes  []string // the scopes of its operations: the names a $request.scopes cell may test
	Keys    []string // of the resource "setting" only: the setting keys the app declares (WithSettingKeys); nil when the catalogue was not given them
	Secrets []string // the Secret fields: no row tests them, and a condition that names one is told so
}

// A Catalogue is the running app as a document is checked against it: its resources by name. The closed domains of a column (an
// Enum's values, the actions, the kinds, a boolean) are read from it, so a document is judged against the release that serves it.
type Catalogue map[string]Resource

// The kinds of a caller a row may test; "unknown" and "system" are never issued to a token but a row may name them.
var Kinds = []string{"person", "agent", "service", "unknown", "system"}

// The kinds of a token a row may test ($request.token); a token whose kind is none of these (or none is claimed) has no kind to test.
var TokenKinds = []string{"session", "access", "key", "oauth", "delegation", "run"}

// amrValues are the methods of a login a row may test ($request.amr): the ones contrib/identity writes.
var amrValues = []string{"pwd", "email", "otp", "mfa"}

// Scopes are the scopes the catalogue knows, sorted: the union of those of its resources. A $request.scopes cell names one of them.
func (c Catalogue) Scopes() []string {
	var out []string
	for _, r := range c {
		out = append(out, r.Scopes...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

var comparableKinds = []string{"string", "int", "bool", "time", "text", "date", "decimal", "ref", "email", "phone", "url", "domain", "ip", "cidr"}

// A CatalogueOption changes what [NewCatalogue] and [Decisions] read.
type CatalogueOption func(*catalogueOptions)

type catalogueOptions struct {
	scopes, keys, owners []string
	seedFile             string // [WithSeedFile]
}

// WithScopes declares scopes no operation of the schemas names (a module's, such as the reveal of a redacted setting), so that a
// $request.scopes cell may test them. The module's list is passed by whoever builds the catalogue: this package imports no module.
func WithScopes(names ...string) CatalogueOption {
	return func(o *catalogueOptions) { o.scopes = append(o.scopes, names...) }
}

var snake = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// WithSettingKeys gives the catalogue the keys of the settings the app declares, so that a document's high_impact list is checked against them
// (a key that none declares, a typo that would leave a key not high impact, is refused). Without it only the form of a key is checked.
// ponytail: the app lists them itself; a registry read at start would need the settings of core before the schemas are known.
func WithSettingKeys(keys ...string) CatalogueOption {
	return func(o *catalogueOptions) { o.keys = append(o.keys, keys...) }
}

// typeAndName is the type of a schema and the name of its resource (the snake case of the type).
func typeAndName(s z0.Interface) (reflect.Type, string) {
	t := reflect.TypeOf(s)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t, strings.ToLower(snake.ReplaceAllString(t.Name(), "${1}_${2}"))
}

// NewCatalogue reads the catalogue of the schemas an app runs, through the public z0.Operations and the fields the schemas declare: no
// second list of what the app can do. A resource is named as z0 names it (the type's name in snake case).
func NewCatalogue(schemas []z0.Interface, opts ...CatalogueOption) (Catalogue, error) {
	var o catalogueOptions
	for _, f := range opts {
		f(&o)
	}
	for _, sc := range o.scopes { // a scope is one OAuth word: not blank, no white space, at most 255 bytes
		if sc == "" || len(sc) > 255 || strings.ContainsFunc(sc, unicode.IsSpace) {
			return nil, fmt.Errorf("policy: WithScopes: %q is not a scope name (one word of at most 255 bytes)", sc)
		}
	}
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
		t, name := typeAndName(s)
		rows, ok := byRes[name]
		if !ok {
			return nil, fmt.Errorf("policy: the resource of %s is not among the operations of the schemas", t.Name())
		}
		r := Resource{Name: name, Fields: map[string]Field{}, Actions: []string{"read"}}
		if w, ok := any(s).(interface{ Writers() bool }); ok {
			r.Writers = w.Writers()
		}
		plural := ""
		enums := map[string][]string{}
		required := map[string]bool{}
		for _, o := range rows {
			if !slices.Contains(r.Actions, o.Name) {
				r.Actions = append(r.Actions, o.Name)
			}
			if o.Scope != "" && !slices.Contains(r.Scopes, o.Scope) {
				r.Scopes = append(r.Scopes, o.Scope)
			}
			if o.Name == "get" {
				plural, _, _ = strings.Cut(o.Scope, ":")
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
		// a declared action is no generated operation (POST /decisions/{id}/evaluate), and a row names it
		if a, ok := any(s).(interface{ ScopeActions() []string }); ok {
			for _, action := range a.ScopeActions() {
				r.Actions, r.Scopes = append(r.Actions, action), append(r.Scopes, plural+":"+action)
			}
		}
		for _, k := range []string{"created_at", "updated_at"} {
			r.Fields[k] = Field{Name: k, Kind: "time", System: true, Required: true}
		}
		for _, k := range []string{"created_by", "updated_by", "created_kind", "created_via"} {
			r.Fields[k] = Field{Name: k, Kind: "string", System: true}
		}
		r.Fields["version"] = Field{Name: "version", Kind: "int", System: true, Required: true} // "$old.version"
		for _, f := range s.Fields() {
			fi := f.Info()
			if fi.Secret {
				r.Secrets = append(r.Secrets, fi.Name)
			}
			if fi.Secret || !slices.Contains(comparableKinds, fi.Kind) {
				continue
			}
			r.Fields[fi.Name] = Field{Name: fi.Name, Kind: fi.Kind, Enum: enums[fi.Name], Scale: fi.Scale, Required: required[fi.Name]}
		}
		infos, err := z0.ConditionFields(s) // the one list with the edges, which are not among Fields()
		if err != nil {
			return nil, fmt.Errorf("policy: the fields of %s: %w", name, err)
		}
		for _, fi := range infos {
			if fl, ok := r.Fields[fi.Name]; ok {
				fl.Target = fi.Target
				r.Fields[fi.Name] = fl
			}
		}
		for _, sc := range o.scopes {
			if !slices.Contains(r.Scopes, sc) {
				r.Scopes = append(r.Scopes, sc)
			}
		}
		slices.Sort(r.Actions)
		slices.Sort(r.Scopes)
		if name == "setting" && o.keys != nil {
			r.Keys = slices.Compact(slices.Sorted(slices.Values(o.keys)))
		}
		cat[name] = r
	}
	return cat, nil
}
