// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
)

// The parameters of a list, read from the query string of a request.

// reservedParams are query parameters of every list.
var reservedParams = []string{"limit", "cursor", "sort", "include_deleted"}

var rangeOps = []string{"gt", "gte", "lt", "lte"}

var OpWords = map[string]string{"eq": "equal to", "gt": "greater than", "gte": "greater than or equal to",
	"lt": "less than", "lte": "less than or equal to"}

// ordered says whether a type has an order that ranges and sorting can use.
func ordered(t Type) bool { return t == Int || t == Time }

// Param is one filter query parameter.
type Param struct {
	Name, Field string
	Type        Type
	Op          string
}

// FilterParams lists the filter parameters of r in a fixed order: created_at and
// updated_at ranges, then, for each field with Filter, name and its ranges.
// OpenAPI, Validate and the handler all read it.
func FilterParams(r Resource) []Param {
	var ps []Param
	for _, name := range []string{"created_at", "updated_at"} {
		for _, op := range rangeOps {
			ps = append(ps, Param{name + "_" + op, name, Time, op})
		}
	}
	for _, f := range r.Fields {
		if !f.Filter {
			continue
		}
		ps = append(ps, Param{f.Name, f.Name, f.Type, "eq"})
		if ordered(f.Type) {
			for _, op := range rangeOps {
				ps = append(ps, Param{f.Name + "_" + op, f.Name, f.Type, op})
			}
		}
	}
	return ps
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
