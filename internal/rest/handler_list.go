// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// parseQuery reads the query string of a list request. Any parameter it does
// not know is an error, so a misspelt filter cannot quietly return everything.
func (h resourceHandler) parseQuery(req *http.Request) (model.Query, error) {
	q := model.Query{Limit: defaultLimit, SortField: "created_at", SortType: model.Time}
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
			val, ok := model.ParamValue(p.Type, v)
			if !ok {
				hint := ""
				if p.Type == model.Time && strings.Contains(v, " ") {
					hint = " (a + in a URL means a space; write a time zone offset as %2B)"
				}
				return q, fmt.Errorf("query parameter %q: %q must be %s%s", name, v, model.Types[p.Type].Form, hint)
			}
			if enum := h.enumOf(p); enum != nil && !slices.Contains(enum, v) { // a value no record can have is a mistake, not an empty list
				return q, fmt.Errorf("query parameter %q: %q is not one of: %s", name, v, strings.Join(enum, ", "))
			}
			q.Filters = append(q.Filters, model.Filter{Field: p.Field, Type: p.Type, Op: p.Op, Value: val})
		}
	}
	if cursor != "" {
		pos, err := model.DecodeCursor(cursor, q.SortField, q.SortType, q.Desc)
		if err != nil {
			return q, err
		}
		q.After = pos
	}
	return q, nil
}

// enumOf is the Enum of the field a filter parameter is on; only a text field has one, and it has no ranges.
func (h resourceHandler) enumOf(p model.Param) []string {
	for _, f := range h.r.Fields {
		if f.Name == p.Field {
			return f.Enum
		}
	}
	return nil
}
