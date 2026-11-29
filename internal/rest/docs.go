// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Docs is a parsed OpenAPI fragment of the routes a module serves itself (see ParseDocs, WithDocs).
type Docs struct {
	Paths   map[string]obj
	Schemas obj
	Tags    []obj
}

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

const schemaRef = "#/components/schemas/"

// ParseDocs reads a fragment {"paths": {...}, "components": {"schemas": {...}}, "tags": [...]}, every member optional and no other.
func ParseDocs(raw []byte) (Docs, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return Docs{}, errors.New("WithDocs: the fragment is not a JSON object")
	}
	var d Docs
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(top)) {
		var err error
		switch k {
		case "paths":
			err = json.Unmarshal(top[k], &d.Paths)
		case "tags":
			err = json.Unmarshal(top[k], &d.Tags)
		case "components":
			var c map[string]json.RawMessage
			if err = json.Unmarshal(top[k], &c); err != nil {
				break
			}
			for ck := range c {
				if ck != "schemas" {
					errs = append(errs, fmt.Errorf("WithDocs: components.%s: only components.schemas may be given", ck))
				}
			}
			if c["schemas"] != nil {
				err = json.Unmarshal(c["schemas"], &d.Schemas)
			}
		default:
			errs = append(errs, fmt.Errorf("WithDocs: member %q: only paths, components and tags may be given", k))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("WithDocs: %s is not of the shape OpenAPI gives it: %v", k, err))
		}
	}
	for _, t := range d.Tags {
		if name, _ := t["name"].(string); name == "" {
			errs = append(errs, errors.New("WithDocs: a tag has no name"))
		}
	}
	return d, errors.Join(errs...)
}

// mergeDocs puts the fragments in doc (paths, schemas, tags are those z0 generated). A public route must not need the bearer token of
// the document: an operation that states no security gets security: [], one that states a requirement is refused. A path or a schema
// that z0 made or that is given twice, and a $ref to a schema that is nowhere, are refused. The text of the refusal and the order of
// the tags do not depend on the order of the fragments.
func mergeDocs(doc obj, docs []Docs) error {
	paths, schemas := doc["paths"].(obj), doc["components"].(obj)["schemas"].(obj)
	var errs []error
	var tags []obj
	seen := map[string]bool{}
	for _, d := range docs {
		for p, item := range d.Paths {
			if _, taken := paths[p]; taken {
				errs = append(errs, fmt.Errorf("WithDocs: path %q is a path of z0 or is given twice", p))
				continue
			}
			for _, m := range slices.Sorted(maps.Keys(item)) {
				if !slices.Contains(httpMethods, m) {
					continue
				}
				op, ok := item[m].(obj)
				switch s, has := op["security"]; {
				case !ok:
					errs = append(errs, fmt.Errorf("WithDocs: %s %q is not an operation", m, p))
				case !has:
					op["security"] = []any{}
				case !isEmptyList(s):
					errs = append(errs, fmt.Errorf("WithDocs: %s %q states a security requirement: a public route states security: []", m, p))
				}
			}
			paths[p] = item
		}
		for name, s := range d.Schemas {
			if _, taken := schemas[name]; taken {
				errs = append(errs, fmt.Errorf("WithDocs: schema %q is a schema of z0 or is given twice", name))
				continue
			}
			schemas[name] = s
		}
		for _, t := range d.Tags {
			name := t["name"].(string)
			if seen[name] {
				errs = append(errs, fmt.Errorf("WithDocs: tag %q is given twice", name))
				continue
			}
			seen[name] = true
			tags = append(tags, t)
		}
	}
	for _, d := range docs {
		for _, p := range slices.Sorted(maps.Keys(d.Paths)) {
			errs = append(errs, refs(d.Paths[p], "path "+p, schemas)...)
		}
		for _, n := range slices.Sorted(maps.Keys(d.Schemas)) {
			errs = append(errs, refs(d.Schemas[n], "schema "+n, schemas)...)
		}
	}
	if len(errs) > 0 {
		slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
		return errors.Join(slices.CompactFunc(errs, func(a, b error) bool { return a.Error() == b.Error() })...)
	}
	if len(tags) > 0 {
		slices.SortFunc(tags, func(a, b obj) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
		doc["tags"] = tags
	}
	return nil
}

func has(m obj, k string) bool { _, ok := m[k]; return ok }

func isEmptyList(v any) bool { l, ok := v.([]any); return ok && len(l) == 0 }

// refs lists the $ref of v that do not name a schema of the document: only #/components/schemas/<name> is allowed.
func refs(v any, where string, schemas obj) []error {
	var errs []error
	switch v := v.(type) {
	case obj:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if s, ok := v[k].(string); ok && k == "$ref" {
				if name, ok := strings.CutPrefix(s, schemaRef); !ok || !has(schemas, name) {
					errs = append(errs, fmt.Errorf("WithDocs: %s: $ref %q is no schema of the document (give it, or use one z0 generates)", where, s))
				}
				continue
			}
			errs = append(errs, refs(v[k], where, schemas)...)
		}
	case []any:
		for _, e := range v {
			errs = append(errs, refs(e, where, schemas)...)
		}
	}
	return errs
}
