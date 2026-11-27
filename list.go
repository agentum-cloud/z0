package z0

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The parameters of a list, read from the query string of a request.

// reservedParams are query parameters of every list.
var reservedParams = []string{"limit", "cursor", "sort", "include_deleted"}

var rangeOps = []string{"gt", "gte", "lt", "lte"}

var opWords = map[string]string{"eq": "equal to", "gt": "greater than", "gte": "greater than or equal to",
	"lt": "less than", "lte": "less than or equal to"}

// ordered says whether a type has an order that ranges and sorting can use.
func ordered(t Type) bool { return t == Int || t == Time }

// param is one filter query parameter.
type param struct {
	Name, Field string
	Type        Type
	Op          string
}

// filterParams lists the filter parameters of r in a fixed order: created_at and
// updated_at ranges, then, for each field with Filter, name and its ranges.
// OpenAPI, Validate and the handler all read it.
func filterParams(r Resource) []param {
	var ps []param
	for _, name := range []string{"created_at", "updated_at"} {
		for _, op := range rangeOps {
			ps = append(ps, param{name + "_" + op, name, Time, op})
		}
	}
	for _, f := range r.Fields {
		if !f.Filter {
			continue
		}
		ps = append(ps, param{f.Name, f.Name, f.Type, "eq"})
		if ordered(f.Type) {
			for _, op := range rangeOps {
				ps = append(ps, param{f.Name + "_" + op, f.Name, f.Type, op})
			}
		}
	}
	return ps
}

type sortKey struct {
	Name string
	Type Type
}

// sortKeys lists what a list of r can be sorted by.
func sortKeys(r Resource) []sortKey {
	ks := []sortKey{{"created_at", Time}, {"updated_at", Time}}
	for _, f := range r.Fields {
		if f.Sort {
			ks = append(ks, sortKey{f.Name, f.Type})
		}
	}
	return ks
}

// parseQuery reads the query string of a list request. Any parameter it does
// not know is an error, so a misspelt filter cannot quietly return everything.
func (h resourceHandler) parseQuery(req *http.Request) (Query, error) {
	q := Query{Limit: defaultLimit, SortField: "created_at", SortType: Time}
	// not req.URL.Query(), which drops a pair it cannot read and so would turn a
	// broken filter into no filter at all
	vals, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return q, fmt.Errorf("the query string is malformed: %v", err)
	}
	names := make([]string, 0, len(vals))
	for n := range vals {
		names = append(names, n)
	}
	sort.Strings(names) // a fixed order, so the same bad request always gets the same message
	cursor := ""
	for _, name := range names {
		vs := vals[name]
		if len(vs) != 1 {
			return q, fmt.Errorf("query parameter %q is given %d times", name, len(vs))
		}
		v := vs[0]
		switch name {
		case "limit":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > maxLimit {
				return q, fmt.Errorf("limit must be an integer from 1 to %d", maxLimit)
			}
			q.Limit = n
		case "cursor":
			cursor = v
		case "sort":
			k, ok := h.sorts[strings.TrimPrefix(v, "-")]
			if !ok {
				return q, fmt.Errorf("sort must be one of: %s (a - in front sorts downwards)", strings.Join(h.sortNames, ", "))
			}
			q.SortField, q.SortType, q.Desc = k.Name, k.Type, strings.HasPrefix(v, "-")
		case "include_deleted":
			switch v {
			case "true":
				q.IncludeDeleted = true
			case "false":
			default:
				return q, errors.New(`include_deleted must be "true" or "false"`)
			}
		default:
			p, ok := h.params[name]
			if !ok {
				return q, fmt.Errorf("unknown query parameter %q", name)
			}
			val, ok := paramValue(p.Type, v)
			if !ok {
				hint := ""
				if p.Type == Time && strings.Contains(v, " ") {
					hint = " (a + in a URL means a space; write a time zone offset as %2B)"
				}
				return q, fmt.Errorf("query parameter %q: %q must be %s%s", name, v, types[p.Type].form, hint)
			}
			if enum := h.enumOf(p); enum != nil && !slices.Contains(enum, v) { // a value no record can have is a mistake, not an empty list
				return q, fmt.Errorf("query parameter %q: %q is not one of: %s", name, v, strings.Join(enum, ", "))
			}
			q.Filters = append(q.Filters, Filter{p.Field, p.Type, p.Op, val})
		}
	}
	if cursor != "" {
		pos, err := decodeCursor(cursor, q.SortField, q.SortType, q.Desc)
		if err != nil {
			return q, err
		}
		q.After = pos
	}
	return q, nil
}

// enumOf is the Enum of the field a filter parameter is on; only a text field has one, and it has no ranges.
func (h resourceHandler) enumOf(p param) []string {
	for _, f := range h.r.Fields {
		if f.Name == p.Field {
			return f.Enum
		}
	}
	return nil
}

// paramValue reads a query string value as the Record form of type t.
func paramValue(t Type, s string) (any, bool) {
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
	if s, ok := v.(string); ok && types[t].normalize != nil {
		v = types[t].normalize(s)
	}
	return v, types[t].check(v)
}
