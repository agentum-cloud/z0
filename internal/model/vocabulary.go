// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "slices"

// The vocabulary of the rules of a resource: the actions a policy row names and the fields a Where accepts, read from the code that
// checks them, never from a second list.

// Actions are the names a policy row may use for an operation of r: the name of every catalogue row, and "read" for a get and a
// list together.
func (r Resource) Actions() []string {
	var out []string
	for _, o := range Catalogue(r) {
		out = append(out, o.Name)
	}
	return append(out, "read")
}

// FieldVocab is a field a Where of r accepts, and the comparisons it takes. Query says the list's query string takes it too.
type FieldVocab struct {
	Name  string   `json:"name"`
	Kind  string   `json:"kind"`
	Enum  []string `json:"enum,omitempty"`
	Cmps  []string `json:"cmps"`
	Query bool     `json:"query,omitempty"`
}

// Vocabulary lists the fields a Where of r accepts (every declared field but a Secret, and the system columns), each with the
// comparisons [Resource.fieldCmp] allows.
func (r Resource) Vocabulary() []FieldVocab {
	names := []string{"id", "version", "created_at", "updated_at", "created_by", "updated_by", "created_kind", "created_via"}
	for _, f := range r.Fields {
		names = append(names, f.Name)
	}
	params := FilterParams(r)
	var out []FieldVocab
	for _, name := range names {
		v := FieldVocab{Name: name, Cmps: []string{}}
		for _, op := range cmpOrder {
			if t, _, err := r.fieldCmp(name, op); err == nil {
				v.Kind = Types[t].Name
				v.Cmps = append(v.Cmps, string(op))
			}
		}
		if f, _ := r.Field(name); len(v.Cmps) == 0 && (f.Type != JSON || f.Secret) {
			continue // a Secret
		} else if f.Type == JSON {
			v.Kind = Types[JSON].Name // listed so a reader knows the field is there, with no comparison
		}
		if f, ok := r.Field(name); ok {
			v.Enum = slices.Clone(f.Enum)
		}
		v.Query = slices.ContainsFunc(params, func(p Param) bool { return p.Field == name })
		out = append(out, v)
	}
	return out
}

// cmpOrder is the order the catalogue lists the comparisons in: every key of [Cmps], once (a test holds it to that).
var cmpOrder = []Cmp{Eq, In, Gt, Gte, Lt, Lte}

// ScopeImplication is what holding Scope gives beyond itself.
type ScopeImplication struct {
	Scope   string   `json:"scope"`
	Gives   []string `json:"gives"`              // the other scope names it counts as: the read of the resource
	OwnRead bool     `json:"own_read,omitempty"` // it reads only the records its actor created
}

// Implications says, for each scope name of r, what it gives beyond itself, by asking [HoldsScope] and [Resource.CheckScopes].
func (r Resource) Implications() []ScopeImplication {
	var out []ScopeImplication
	for _, s := range r.ScopeNames() {
		im := ScopeImplication{Scope: s, Gives: []string{}}
		for _, want := range r.ScopeNames() {
			if want != s && HoldsScope([]string{s}, want) {
				im.Gives = append(im.Gives, want)
			}
		}
		_, im.OwnRead = r.CheckScopes([]string{s}, Request{Op: OpList})
		out = append(out, im)
	}
	return out
}
