// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
)

// The parameters of a list, read from the query string of a request.

// The paging bounds and the sort a list has when the request names none.
const (
	DefaultLimit = 50
	MaxLimit     = 200
	DefaultSort  = "created_at"
)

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
}

// ListParams are the parameters of every list, in the order OpenAPI shows them.
var ListParams = []ListParam{
	{Name: "limit", Type: Int, Default: DefaultLimit, Min: 1, Max: MaxLimit},
	{Name: "cursor", Type: String, Link: true, Desc: "the next value of the previous page; it belongs to the sort that made it"},
	{Name: "sort", Type: String, Default: DefaultSort, Desc: "a - in front sorts downwards; the record id breaks ties"},
	{Name: "include_deleted", Type: Bool, Default: false, Desc: "also list the deleted records"},
}

var rangeOps = []string{"gt", "gte", "lt", "lte"}

// ordered says whether a type has an order that ranges and sorting can use.
func ordered(t Type) bool { return t == Int || t == Time }

// Param is one filter query parameter.
type Param struct {
	Name, Field string
	Type        Type
	Op          string
	Enum        []string // the values a record can have, for an equality filter on a field with an Enum
}

// FilterParams lists the filter parameters of r in a fixed order: created_at and
// updated_at ranges, then, for each field with Filter, name and its ranges.
// OpenAPI, Validate and the handler all read it.
func FilterParams(r Resource) []Param {
	var ps []Param
	for _, name := range []string{"created_at", "updated_at"} {
		for _, op := range rangeOps {
			ps = append(ps, Param{Name: name + "_" + op, Field: name, Type: Time, Op: op})
		}
	}
	for _, f := range r.Fields {
		if !f.Filter {
			continue
		}
		ps = append(ps, Param{Name: f.Name, Field: f.Name, Type: f.Type, Op: "eq", Enum: f.Enum})
		if ordered(f.Type) {
			for _, op := range rangeOps {
				ps = append(ps, Param{Name: f.Name + "_" + op, Field: f.Name, Type: f.Type, Op: op})
			}
		}
	}
	return ps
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
