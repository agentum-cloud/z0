// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Node is what a drag-and-drop designer needs of an operation besides its catalogue row: the form of its input, and the JSON Schemas
// of its body and of its success answer. Each is made by the builders OpenAPI and the hypermedia forms call, with every $ref inlined,
// so a node stands alone. Of an action a route serves the form and the body are the route's.
type Node struct {
	Fields []map[string]any // the _fields entries of the operation's form, "" ref options with the href from the root of the service
	Query  []map[string]any // of an operation that answers a page: the fields of the search control, for a person who may list every target
	Input  json.RawMessage  // the JSON Schema of the body; nil when it takes none
	Output json.RawMessage  // the JSON Schema of the success answer; nil when it answers with nothing
}

// Nodes makes the Node of every operation of rs, the batch included, by operation id. rs is linked (model.Link). opts are those of the
// document (WithOverride, WithOutside): the batch node holds what the document's batch body holds.
func Nodes(rs []model.Resource, opts ...Option) (map[string]Node, error) {
	cfg, err := newOptions(opts)
	if err != nil {
		return nil, err
	}
	plurals, comps, grammars := map[string]string{}, map[string]any{}, map[string]any{}
	for _, r := range rs {
		plurals[r.Name] = r.Plural
		maps.Copy(grammars, model.Grammars(r))
		comps[r.Name], comps[r.Name+"_replace"] = model.Schema(r), model.ReplaceSchema(r)
		comps[r.Name+"_patch"], comps[r.Name+"_create"] = model.PatchSchema(r), model.CreateSchema(r)
		for _, q := range r.Reads {
			maps.Copy(comps, q.Schemas)
		}
	}
	out := map[string]Node{}
	for _, r := range rs {
		for _, op := range model.Catalogue(r) {
			var n Node
			var in, res any
			switch op.Body {
			case model.BodyRecord:
				in = comps[r.Name+"_replace"]
			case model.BodyCreate:
				in = comps[r.Name+"_create"]
			case model.BodyPatch:
				in = comps[r.Name+"_patch"]
			case model.BodyAction:
				in = model.ActionSchema(r, *op.Action)
			case model.BodyRead:
				in = op.Read.Body
			}
			if op.Body == model.BodyAction {
				n.Fields = model.ActionDocs(r, plurals, *op.Action)
			} else if form, ok := in.(map[string]any); ok && op.Body != model.BodyRead { // the form of a record, a create or a patch
				n.Fields = model.FieldDocs(r, plurals, form)
			}
			switch {
			case op.Read != nil: // its own answer, no record
				res = op.Read.Answer
			case op.Result == model.ResultRecord:
				res = comps[r.Name]
			case op.Result == model.ResultPage:
				res, n.Query = pageSchema(comps[r.Name]), searchDocs(r)
			}
			if op.Body == model.BodyFile {
				res = fileSchema() // the body is the raw bytes: no JSON input
			}
			var err error
			if n.Input, err = marshal(in, comps, grammars); err != nil {
				return nil, err
			}
			if n.Output, err = marshal(res, comps, grammars); err != nil {
				return nil, err
			}
			out[op.ID] = n
		}
	}
	b := model.BatchOperation(rs)
	in := batchRequestBody(rs, cfg)["content"].(obj)["application/json"].(obj)["schema"]
	var n Node
	if n.Input, err = marshal(in, comps, grammars); err != nil {
		return nil, err
	}
	if n.Output, err = marshal(batchResult(rs), comps, grammars); err != nil {
		return nil, err
	}
	out[b.ID] = n
	return out, nil
}

// marshal is the JSON of v with its references inlined and its grammars under its own $defs; nil for no schema.
func marshal(v any, comps, grammars map[string]any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(standAlone(model.Inline(v, comps), grammars))
}

// standAlone is v with the grammar entries it refers to (#/components/schemas/<name>, which Inline leaves: a grammar is recursive) copied
// under its own $defs and the references turned to #/$defs/<name>, so a row resolves alone. /openapi.json keeps them as components.
func standAlone(v any, grammars map[string]any) any {
	defs := map[string]any{}
	var walk func(any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, x := range t {
				if ref, ok := x.(string); ok && k == "$ref" {
					if name, ok := strings.CutPrefix(ref, "#/components/schemas/"); ok && grammars[name] != nil {
						if _, done := defs[name]; !done {
							defs[name] = nil // a recursive entry stops here
							defs[name] = walk(grammars[name])
						}
						x = "#/$defs/" + name
					}
				}
				out[k] = walk(x)
			}
			return out
		case []any:
			out := make([]any, len(t))
			for i, x := range t {
				out[i] = walk(x)
			}
			return out
		}
		return v
	}
	out := walk(v)
	if m, ok := out.(map[string]any); ok && len(defs) > 0 {
		m["$defs"] = defs
	}
	return out
}

// pageSchema is the JSON Schema of a page of records, each of schema item.
func pageSchema(item any) obj {
	return obj{
		"type": "object",
		"properties": obj{
			"items": obj{"type": "array", "items": item},
			"next":  obj{"type": "string", "description": "cursor of the next page; absent on the last page"},
		},
		"required": []string{"items"},
	}
}

// resourceDoc is what the catalogue says of a resource besides its operations: the names of a policy row and of a Where. Every
// member is read from the code that checks it ([model.Resource.ActionVocab], Vocabulary).
type resourceDoc struct {
	Name    string             `json:"name"`
	Actor   bool               `json:"actor,omitempty"` // a record of it acts: its id is what created_by, updated_by and the authors of a request hold
	Actions []string           `json:"actions"`         // the names a policy row uses: every operation
	Rule    string             `json:"rule"`            // the address of what a policy row may read (viewRule)
	Fields  []model.FieldVocab `json:"fields"`          // the fields a Where accepts, with the comparisons each takes
}

// compactDoc is ?view=compact: the rows of the operations with no schema, and the way to each resource's full page.
type compactDoc struct {
	Operations []map[string]any  `json:"operations"`
	Resources  []compactResource `json:"resources"`
}

type compactResource struct {
	Name  string `json:"name"`
	Actor bool   `json:"actor,omitempty"` // as in resourceDoc
	Href  string `json:"href"`
	Rule  string `json:"rule"` // as in resourceDoc
}

// viewTemplates is the view of what may be chosen as the rule of a resource, and viewRule of the names that a row of its rule may read.
const (
	viewTemplates = "templates"
	viewRule      = "rule"
)

// CataloguePage serves GET /catalogue.json: ops, the operations of rs in the order given (resourceOf names the resource of one, "" for
// the batch), the problem codes, and the vocabulary of every resource. ?resource=<name> keeps one resource's rows and vocabulary; an
// unknown name, a repeated parameter or another parameter is 400 invalid_query. ?view=compact answers instead the
// rows compact makes of ops and, of each resource, its name and the href of its full page under base (WithBasePath): the list that
// fits an MCP answer. ?view=templates and ?view=rule answer what templates and rule say of the one resource that is named with
// them. It is served as /openapi.json is, beside the routes, so the same access rule meets it; the entry links the compact view (WithLink).
func CataloguePage[T any](rs []model.Resource, ops []T, resourceOf func(T) string, compact func(T) map[string]any, templates func(resource string) any, rule func(string) any, base string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		name := q.Get("resource")
		_, byView := q["view"]
		_, byName := q["resource"]
		ofOne := map[string]func(string) any{viewTemplates: templates, viewRule: rule}[q.Get("view")]
		if len(q["resource"]) > 1 || len(q["view"]) > 1 || len(q) != len(q["resource"])+len(q["view"]) || byView && ofOne == nil && q.Get("view") != "compact" || ofOne != nil && !byName {
			problem(w, http.StatusBadRequest, model.CodeInvalidQuery, "the parameters of the catalogue are resource and view, each once: view=compact, or view=templates or view=rule with a resource")
			return
		}
		doc := struct {
			Operations []T           `json:"operations"`
			Problems   []Problem     `json:"problems"`
			Resources  []resourceDoc `json:"resources"`
		}{Operations: []T{}, Problems: problemTable, Resources: []resourceDoc{}}
		if byName && !slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Name == name }) {
			problem(w, http.StatusBadRequest, model.CodeInvalidQuery, "resource "+name+" is not a resource of the service")
			return
		}
		var out any = &doc
		page := func(query, resource string) string {
			return strings.TrimRight(Root(base, req), "/") + "/catalogue.json?" + query + "resource=" + url.QueryEscape(resource)
		}
		const ruleQuery = "view=" + viewRule + "&"
		if ofOne != nil {
			out = ofOne(name)
		} else if byView {
			cd := compactDoc{Operations: []map[string]any{}, Resources: []compactResource{}}
			for _, op := range ops {
				if !byName || resourceOf(op) == name {
					cd.Operations = append(cd.Operations, compact(op))
				}
			}
			for _, r := range rs {
				if !byName || r.Name == name {
					cd.Resources = append(cd.Resources, compactResource{r.Name, r.Actor, page("", r.Name), page(ruleQuery, r.Name)})
				}
			}
			out = cd
		} else {
			for _, op := range ops {
				if !byName || resourceOf(op) == name {
					doc.Operations = append(doc.Operations, op)
				}
			}
			for _, r := range rs {
				if !byName || r.Name == name {
					doc.Resources = append(doc.Resources, resourceDoc{Name: r.Name, Actor: r.Actor, Actions: r.ActionVocab(), Rule: page(ruleQuery, r.Name), Fields: r.Vocabulary()})
				}
			}
		}
		b, err := json.Marshal(out)
		if err != nil {
			problem(w, http.StatusInternalServerError, model.CodeInternal, "the catalogue could not be written")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}
