// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"maps"
	"slices"
)

// The vocabulary of the rules of a resource: the actions a policy row names and the fields a Where accepts, read from the code that
// checks them, never from a second list.

// ActionVocab are the names a policy row may use for an operation of r: the name of every catalogue row that the rules are asked about by its name, which those of a file are
// not ([Resource.FileOps]). A Private resource has no operation: its rows name the delete its parents' cascade judges and the erase of retention, and nothing else (no read: none of
// its records is ever shown).
func (r Resource) ActionVocab() []string {
	if r.Private {
		return []string{string(OpDelete), string(OpErase)}
	}
	var out []string
	for _, o := range Catalogue(r) {
		if o.Field == "" {
			out = append(out, o.Name)
		}
	}
	return out
}

// FileOps are the operations of the File fields of r, each with the names by which the rules are asked about it: an upload writes a file that no record has yet, and a
// download and an open are the get of its record.
func (r Resource) FileOps() map[string][]string {
	out := map[string][]string{}
	for _, o := range Catalogue(r) {
		switch {
		case o.Field == "":
		case o.Body == BodyFile:
			out[o.Name] = []string{string(OpCreate), string(OpUpdate)}
		default:
			out[o.Name] = []string{string(o.Op)}
		}
	}
	return out
}

// EvaluateVocab are the operations that the permission table in force of r can be asked about, on a stored record: a list, a create, a restore and an erase have none.
func (r Resource) EvaluateVocab() []string {
	return slices.DeleteFunc(append(r.ActionVocab(), slices.Sorted(maps.Keys(r.FileOps()))...), func(name string) bool {
		return slices.Contains([]string{string(OpList), string(OpCreate), string(OpRestore), string(OpErase)}, name)
	})
}

// FieldVocab is a field a Where of r accepts, and the comparisons it takes. Query says the list's query string takes it too (never for a
// Private resource, which has no list).
type FieldVocab struct {
	Name  string   `json:"name"`
	Kind  string   `json:"kind"`
	Enum  []string `json:"enum,omitempty"`
	Cmps  []string `json:"cmps"`
	Query bool     `json:"query,omitempty"`
	Part  string   `json:"part,omitempty"` // of an edge that is a Part(): the resource of the whole, whose version each write of the record bumps
}

// vocab is the vocabulary of a resource built once, by [Link]: it depends on the fields alone (never on the policy, the data or the
// time), so the judge, which asks it for every question of every record of a page, does not rebuild it. fields is the slice it was built
// from: a resource whose Fields were replaced or grown since Link has no valid cache and builds it again.
type vocab struct {
	fields []Field
	list   []FieldVocab
}

func (r Resource) cached() ([]FieldVocab, bool) {
	c := r.vocab
	if c == nil || len(c.fields) != len(r.Fields) || len(r.Fields) > 0 && &c.fields[0] != &r.Fields[0] {
		return nil, false
	}
	return c.list, true
}

// Vocabulary lists the fields a Where of r accepts (every declared field but a Secret, and the system columns), each with the
// comparisons [Resource.fieldCmp] allows. A resource that [Link] made answers from the list it built then; the answer is the
// caller's own copy, so nothing a caller changes reaches the next one.
func (r Resource) Vocabulary() []FieldVocab {
	list, ok := r.cached()
	if !ok {
		return r.buildVocabulary()
	}
	out := make([]FieldVocab, len(list))
	for i, v := range list {
		v.Cmps, v.Enum = slices.Clone(v.Cmps), slices.Clone(v.Enum)
		out[i] = v
	}
	return out
}

func (r Resource) buildVocabulary() []FieldVocab {
	names := []string{"id", "version", "created_at", "updated_at", "created_by", "updated_by", "created_kind", "created_via"}
	for _, f := range r.Fields {
		names = append(names, f.Name)
	}
	params := FilterParams(r)
	var out []FieldVocab
	for _, name := range names {
		v := FieldVocab{Name: name, Cmps: []string{}}
		for _, op := range cmpOrder {
			if t, err := r.fieldCmp(name, op); err == nil {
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
			if f.Part {
				v.Part = f.Target
			}
		}
		v.Query = !r.Private && slices.ContainsFunc(params, func(p Param) bool { return p.Field == name }) // a Private resource has no list to query
		out = append(out, v)
	}
	if _, declared := r.Field(WritersName); r.Writers && !declared { // a set, read by a row in the where of an aggregate: no filter or sort takes it
		out = append(out, FieldVocab{Name: WritersName, Kind: "[]" + Types[String].Name, Cmps: []string{}})
	}
	return out
}

// cmpOrder is the order the catalogue lists the comparisons in: every key of [Cmps], once (a test holds it to that).
var cmpOrder = []Cmp{Eq, In, Gt, Gte, Lt, Lte}
