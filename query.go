package z0

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Filter is one condition of a list: the field, a comparison and a value in its
// Record form (a string, a json.Number or a bool). A NULL never matches.
type Filter struct {
	Field string
	Type  Type
	Op    string // "eq", "gt", "gte", "lt" or "lte"
	Value any
}

// Position is where a page ended: the sort value and the id of its last record.
type Position struct {
	Value any
	ID    string
}

// Query is what a Store needs to find one page of a list. The order is
// (SortField, id), both ascending or both descending, so it is total and a page
// can continue after a Position even when the record there changed or was deleted.
type Query struct {
	Filters        []Filter
	SortField      string // created_at, updated_at, or a field with Sort
	SortType       Type
	Desc           bool
	After          *Position // nil for the first page
	Limit          int
	IncludeDeleted bool
}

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
				return q, fmt.Errorf("query parameter %q: %q is not a valid value%s", name, v, hint)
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

// The cursor of a page is a token that holds where the page ended and which
// sort it belongs to. ponytail: it does not bind the filters, a cursor used with
// other filters just continues from that position.
type cursorToken struct {
	K string `json:"k"`
	D bool   `json:"d,omitempty"`
	V any    `json:"v"`
	I string `json:"i"`
}

func encodeCursor(key string, desc bool, last Record) string {
	b, _ := json.Marshal(cursorToken{key, desc, last[key], last["id"].(string)})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s, key string, t Type, desc bool) (*Position, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	var c cursorToken
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		err = dec.Decode(&c)
	}
	if _, ok := parseUUID(c.I); err != nil || !ok || c.V == nil || !types[t].check(c.V) {
		return nil, errors.New("cursor is not valid")
	}
	if c.K != key || c.D != desc {
		return nil, errors.New("cursor was made for another sort")
	}
	return &Position{c.V, c.I}, nil
}

// compareValue orders two values of type t in their Record form.
func compareValue(t Type, a, b any) int {
	switch t {
	case Int:
		x, _ := a.(json.Number).Int64()
		y, _ := b.(json.Number).Int64()
		return cmp.Compare(x, y)
	case Time:
		x, _ := time.Parse(time.RFC3339, a.(string))
		y, _ := time.Parse(time.RFC3339, b.(string))
		return x.Compare(y)
	case Bool:
		x, y := a.(bool), b.(bool)
		switch {
		case x == y:
			return 0
		case !x:
			return -1
		}
		return 1
	}
	return strings.Compare(a.(string), b.(string))
}

// matches says whether rec satisfies f; a field that is NULL satisfies nothing.
func matches(rec Record, f Filter) bool {
	v := rec[f.Field]
	if v == nil {
		return false
	}
	c := compareValue(f.Type, v, f.Value)
	switch f.Op {
	case "eq":
		return c == 0
	case "gt":
		return c > 0
	case "gte":
		return c >= 0
	case "lt":
		return c < 0
	}
	return c <= 0 // lte
}
