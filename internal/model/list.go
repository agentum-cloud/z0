// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"strconv"
)

// The parameters of a list, read from the query string of a request.

// The paging bounds and the sort a list has when the request names none.
const (
	DefaultLimit = 50
	MaxLimit     = 200
	MaxIn        = 200 // the longest In list; apart from MaxLimit so one can change without the other
	DefaultSort  = "created_at"
)

// PageBytes is the size at which a page stops taking records: a list of MaxLimit records of 1 MiB would
// be 200 MiB in memory and in one answer. A page holds fewer than limit records when they are large, and
// its next cursor says where the rest starts.
const PageBytes = 8 << 20

// RecordSize is what rec weighs when encoded, about: the text of its strings and a few bytes for every other value.
func RecordSize(rec Record) int {
	n := 0
	for k, v := range rec {
		n += len(k) + 8
		if s, ok := v.(string); ok {
			n += len(s)
		} else if _, ok := v.(map[string]any); ok {
			n += jsonSize(v)
		} else if _, ok := v.([]any); ok && k != WritersField {
			n += jsonSize(v)
		}
	}
	return n
}

// PageLen is how many of recs a page holds: all of them, or the longest prefix of at most PageBytes, and never
// fewer than one. A store may stop reading at the record that takes the sum over PageBytes (the
// second one at the earliest): that record is the one that tells the page there is a next.
func PageLen(recs []Record) int {
	return PageLenOf(len(recs), func(i int) int { return RecordSize(recs[i]) })
}

// PageLenOf is PageLen for n records of which size(i) says the weight of the i-th: a page that embeds the targets of its
// records counts them in.
func PageLenOf(n int, size func(i int) int) int {
	total := 0
	for i := range n {
		if total += size(i); total > PageBytes && i > 0 {
			return i
		}
	}
	return n
}

// ListParam is a query parameter every list has, besides its filters. The handler,
// OpenAPI, the hypermedia search control and Validate (the names a filter may not
// take) all read ListParams. Max is 0 where the parameter has no bounds.
type ListParam struct {
	Name    string
	Type    Type
	Default any
	Min     int
	Max     int
	Desc    string
	Link    bool // the client gets the value from a link, so the search control leaves it out
	Edges   bool // only a resource that has an edge takes it: its values are the names of the edges
}

// MaxExpand is how many edges one request may expand.
const MaxExpand = 4

// ListParams are the parameters of every list, in the order OpenAPI shows them.
var ListParams = []ListParam{
	{Name: "limit", Type: Int, Default: DefaultLimit, Min: 1, Max: MaxLimit},
	{Name: "cursor", Type: String, Link: true, Desc: "the next value of the previous page; it belongs to the sort that made it"},
	{Name: "sort", Type: String, Default: DefaultSort, Desc: "a - in front sorts downwards; the record id breaks ties"},
	{Name: "include_deleted", Type: Bool, Default: false, Desc: "also list the deleted records"},
	{Name: "expand", Type: String, Edges: true, Desc: "z0 Hypermedia only: the names of to-one edges, separated by commas (at most 4); each record then embeds its target in _embedded, if the actor can get it"},
}

var rangeOps = []Cmp{Gt, Gte, Lt, Lte}

// ordered says whether a type has an order that ranges and sorting can use.
func ordered(t Type) bool { return Types[t].Ordered }

// Param is one filter query parameter.
type Param struct {
	Name, Field string
	Type        Type
	Op          Cmp
	Enum        []string // the values a record can have, for a filter on a field with an Enum
}

// FilterParams lists the filter parameters of r in a fixed order: id_in, created_at and
// updated_at ranges, then, for each field with Filter, name, _ne, _null for an Optional field (its Type is Bool: the value says
// empty or not), _prefix for a Search field, _in for a Ref or an Enum, and its ranges.
// OpenAPI, Validate and the handler all read it.
func FilterParams(r Resource) []Param {
	ps := []Param{{Name: "id_in", Field: "id", Type: Ref, Op: In}}
	for _, name := range []string{"created_at", "updated_at"} {
		for _, op := range rangeOps {
			ps = append(ps, Param{Name: name + "_" + string(op), Field: name, Type: Time, Op: op})
		}
	}
	for _, f := range r.Fields {
		if !f.Filter {
			continue
		}
		ps = append(ps, Param{Name: f.Name, Field: f.Name, Type: f.Type, Op: Eq, Enum: f.Enum},
			Param{Name: f.Name + "_ne", Field: f.Name, Type: f.Type, Op: Ne, Enum: f.Enum})
		if f.Optional { // a required field is never empty: ?name_null= is no parameter of it, as _in is none of an Int
			ps = append(ps, Param{Name: f.Name + "_null", Field: f.Name, Type: Bool, Op: IsNull})
		}
		if f.Search {
			ps = append(ps, Param{Name: PrefixParam(f.Name), Field: f.Name, Type: String, Op: Prefix})
		}
		if Cmps[In].Allows(f.Type, f.Enum != nil, false) {
			ps = append(ps, Param{Name: f.Name + "_in", Field: f.Name, Type: f.Type, Op: In, Enum: f.Enum})
		}
		if ordered(f.Type) {
			for _, op := range rangeOps {
				ps = append(ps, Param{Name: f.Name + "_" + string(op), Field: f.Name, Type: f.Type, Op: op})
			}
		}
	}
	return ps
}

// Where is the filter p asks with the value v (ParamValue's; a []any for a list): the comparison p.Op of the field, but for two. _ne is
// "not equal to the value", an empty field included: SQL's IS DISTINCT FROM, written as an Any of IsNull and Ne (Ne alone is NULL on an
// empty field, and a list of ANDed filters could never ask for it), so _ne=v&_null=false is "holds a value other than v". The Any carries
// the Field, which the field mask of a read reads (engine.maskQuery). _null=true is IsNull, _null=false NotNull.
func (p Param) Where(v any) Where {
	switch p.Op {
	case Ne:
		return Where{Field: p.Field, Cmp: Any, Sub: []Where{{Field: p.Field, Type: p.Type, Cmp: IsNull}, {Field: p.Field, Type: p.Type, Cmp: Ne, Value: v}}}
	case IsNull:
		if v == false {
			return Where{Field: p.Field, Type: p.Type, Cmp: NotNull}
		}
		return Where{Field: p.Field, Type: p.Type, Cmp: IsNull}
	}
	return Where{Field: p.Field, Type: p.Type, Cmp: p.Op, Value: v}
}

// PrefixParam is the name of the filter parameter that finds a record by the first letters of the Search field name.
// Law: Prefix.prefix_noninterference
func PrefixParam(name string) string { return name + "_prefix" }

// TitleSearch is the Title field of r and the prefix parameter that finds a record of r by its first letters: "" for both when r has no
// Title field, and "" for the parameter when its Title does not declare Search.
func TitleSearch(r Resource) (title, param string) {
	for _, f := range r.Fields {
		if !f.Title {
			continue
		}
		if f.Search {
			return f.Name, PrefixParam(f.Name)
		}
		return f.Name, ""
	}
	return "", ""
}

// ExpandNames are the names ?expand= may take on r: its to-one edges (a Ref field is one), in the order of the declaration.
func ExpandNames(r Resource) []string {
	var out []string
	for _, f := range r.Fields {
		if f.Type == Ref {
			out = append(out, EdgeName(f))
		}
	}
	return out
}

// SortOptions are the values of the sort parameter of r: each key, and each key with a - in front.
func SortOptions(r Resource) []string {
	var out []string
	for _, k := range SortKeys(r) {
		out = append(out, k.Name, "-"+k.Name)
	}
	return out
}

type SortKey struct {
	Name string
	Type Type
}

// SortKeys lists what a list of r can be sorted by.
func SortKeys(r Resource) []SortKey {
	ks := []SortKey{{"created_at", Time}, {"updated_at", Time}}
	for _, f := range r.Fields {
		if f.Sort {
			ks = append(ks, SortKey{f.Name, f.Type})
		}
	}
	return ks
}

// ParamValue reads a query string value as the Record form of type t.
func ParamValue(t Type, s string) (any, bool) {
	var v any = s
	switch t {
	case Int:
		v = json.Number(s)
		if i, err := json.Number(s).Int64(); err == nil { // one text for one number: ?n=-0 is ?n=0, so one cursor digest
			v = json.Number(strconv.FormatInt(i, 10))
		}
	case Bool:
		switch s {
		case "true":
			v = true
		case "false":
			v = false
		default:
			return nil, false
		}
	}
	if s, ok := v.(string); ok && Types[t].Normalize != nil {
		v = Types[t].Normalize(s)
	}
	return v, Types[t].Check(v)
}
