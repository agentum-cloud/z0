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

// parseQuery reads the query string of a list request; the cursor goes back as it came, for the engine to read. Any parameter it does
// not know is an error, so a misspelt filter cannot quietly return everything.
func (h resourceHandler) parseQuery(req *http.Request) (model.Query, string, error) {
	q := model.Query{Limit: model.DefaultLimit, SortField: model.DefaultSort, SortType: h.sorts[model.DefaultSort].Type}
	// not req.URL.Query(), which drops a pair it cannot read and so would turn a
	// broken filter into no filter at all
	vals, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return q, "", fmt.Errorf("the query string is malformed: %w", err)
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
			return q, "", fmt.Errorf("query parameter %q is given %d times", name, len(vs))
		}
		v := vs[0]
		switch name {
		case "limit":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > model.MaxLimit {
				return q, "", fmt.Errorf("limit must be an integer from 1 to %d", model.MaxLimit)
			}
			q.Limit = n
		case "cursor":
			cursor = v
		case "expand": // expandEdges reads it: it is no filter
		case "sort":
			k, ok := h.sorts[strings.TrimPrefix(v, "-")]
			if !ok {
				return q, "", fmt.Errorf("sort must be one of: %s (a - in front sorts downwards)", strings.Join(h.sortNames, ", "))
			}
			q.SortField, q.SortType, q.Desc = k.Name, k.Type, strings.HasPrefix(v, "-")
		case "include_deleted":
			switch v {
			case "true":
				q.IncludeDeleted = true
			case "false":
			default:
				return q, "", errors.New(`include_deleted must be "true" or "false"`)
			}
		default:
			p, ok := h.params[name]
			if !ok {
				return q, "", fmt.Errorf("unknown query parameter %q", name)
			}
			if p.Op == model.Contains { // the typed text, folded as the stored values are; text that folds to nothing is no filter
				if len(v) > model.MaxSearchBytes { // as typed, the spaces at its ends too
					return q, "", fmt.Errorf("query parameter %q is longer than %d bytes", name, model.MaxSearchBytes)
				}
				x, why := paramValue(p, v)
				if why != "" {
					return q, "", fmt.Errorf("query parameter %q: %q %s", name, v, why)
				}
				fold := h.r.SearchFoldOf()
				// trimmed before the fold: the space a person types before the next word is not looked for
				// Law: Contains.contains_padded
				if text := fold(strings.TrimSpace(x.(string))); text != "" {
					q.Filters = append(q.Filters, model.Where{Field: p.Field, Type: p.Type, Cmp: model.Contains, Value: text, Fold: fold})
				}
				continue
			}
			var val any
			if model.Cmps[p.Op].List {
				items := strings.Split(v, ",")
				switch {
				case v == "":
					return q, "", fmt.Errorf("query parameter %q is empty: give one to %d values, separated by commas", name, model.MaxIn)
				case len(items) > model.MaxIn:
					return q, "", fmt.Errorf("query parameter %q has %d values: at most %d", name, len(items), model.MaxIn)
				}
				vals := make([]any, len(items))
				for i, item := range items {
					x, why := paramValue(p, item)
					if why != "" {
						return q, "", fmt.Errorf("query parameter %q: value %d (%q) %s", name, i+1, item, why)
					}
					vals[i] = x
				}
				val = vals
			} else {
				x, why := paramValue(p, v)
				if why != "" {
					return q, "", fmt.Errorf("query parameter %q: %q %s", name, v, why)
				}
				val = x
			}
			q.Filters = append(q.Filters, p.Where(val))
		}
	}
	return q, cursor, nil // engine.List is the one decoder of the cursor: it alone knows the filters of the rule
}

// paramValue reads one value of the filter parameter p. why is "" when it is one, else what is wrong with it.
func paramValue(p model.Param, v string) (val any, why string) {
	val, ok := model.ParamValue(p.Type, v)
	if !ok {
		hint := ""
		if p.Type == model.Time && strings.Contains(v, " ") {
			hint = " (a + in a URL means a space; write a time zone offset as %2B)"
		}
		return nil, "must be " + model.Types[p.Type].Form + hint
	}
	if p.Enum != nil && !slices.Contains(p.Enum, v) { // a value no record can have is a mistake, not an empty list
		return nil, "is not one of: " + strings.Join(p.Enum, ", ")
	}
	return val, ""
}
