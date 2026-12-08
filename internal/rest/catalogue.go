// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// Node is what a drag-and-drop designer needs of an operation besides its catalogue row: the form of its input, and the JSON Schemas
// of its body and of its success answer. Each is made by the builders OpenAPI and the hypermedia forms call, with every $ref inlined,
// so a node stands alone.
type Node struct {
	Fields []map[string]any // the _fields entries of the operation's form, "" ref options with the href from the root of the service
	Query  []map[string]any // of an operation that answers a page: the fields of the search control, for a person who may list every target
	Input  json.RawMessage  // the JSON Schema of the body; nil when it takes none
	Output json.RawMessage  // the JSON Schema of the success answer; nil when it answers with nothing
}

// Nodes makes the Node of every operation of rs, the batch included, by operation id. rs is linked (model.Link).
func Nodes(rs []model.Resource) (map[string]Node, error) {
	plurals, comps := map[string]string{}, map[string]any{}
	for _, r := range rs {
		plurals[r.Name] = r.Plural
		comps[r.Name], comps[r.Name+"_replace"] = model.Schema(r), model.ReplaceSchema(r)
		comps[r.Name+"_patch"], comps[r.Name+"_create"] = model.PatchSchema(r), model.CreateSchema(r)
		for _, q := range r.Reads {
			maps.Copy(comps, q.Schemas)
		}
	}
	out := map[string]Node{}
	for _, r := range rs {
		docs := model.FieldDocs(r, plurals)
		for _, op := range model.Catalogue(r) {
			var n Node
			var in, res any
			switch op.Body {
			case model.BodyRecord:
				in, n.Fields = comps[r.Name+"_replace"], docs
			case model.BodyCreate:
				in, n.Fields = comps[r.Name+"_create"], docs
			case model.BodyPatch:
				in, n.Fields = comps[r.Name+"_patch"], docs
			case model.BodyMove:
				in, n.Fields = model.MoveSchema(r, *op.Move), model.MoveForm(docs, *op.Move)
			case model.BodyRead:
				in = op.Read.Body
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
			if n.Input, err = marshal(in, comps); err != nil {
				return nil, err
			}
			if n.Output, err = marshal(res, comps); err != nil {
				return nil, err
			}
			out[op.ID] = n
		}
	}
	b := model.BatchOperation(rs)
	in := batchRequestBody(rs)["content"].(obj)["application/json"].(obj)["schema"]
	var n Node
	var err error
	if n.Input, err = marshal(in, comps); err != nil {
		return nil, err
	}
	if n.Output, err = marshal(batchResult(rs), comps); err != nil {
		return nil, err
	}
	out[b.ID] = n
	return out, nil
}

// marshal is the JSON of v with its references inlined; nil for no schema.
func marshal(v any, comps map[string]any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(model.Inline(v, comps))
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
// member is read from the code that checks it ([model.Resource.Actions], Vocabulary).
type resourceDoc struct {
	Name    string             `json:"name"`
	Actions []string           `json:"actions"` // the names a policy row uses: every operation, and "read" for a get and a list together
	Fields  []model.FieldVocab `json:"fields"`  // the fields a Where accepts, with the comparisons each takes
}

// partitioning says once what every partitioned resource has: Root is the resource that is the root of the partitions and Edge the name
// of the edge each of them has to it, the column <edge>_id. The root has no link and no list of its own for that column, so this is
// the only place that names it.
type partitioning struct {
	Root string `json:"root"`
	Edge string `json:"edge"`
}

// partitioningOf is the member of the catalogue for rs: nil when no resource is partitioned. The column is the same edge in every
// partitioned resource (Partition of the declaration), so the first one says it.
func partitioningOf(rs []model.Resource) *partitioning {
	for _, r := range rs {
		if f, ok := r.Field(r.PartitionColumn()); ok && f.Type == model.Ref {
			return &partitioning{Root: f.Target, Edge: model.EdgeName(f)}
		}
	}
	return nil
}

// CataloguePage serves GET /catalogue.json: ops, the operations of rs in the order given (resourceOf names the resource of one, "" for
// the batch), the problem codes, and the vocabulary of every resource. ?resource=<name> keeps one resource's rows and vocabulary; an
// unknown name, a repeated parameter or another parameter is 400 invalid_query. It is served as /openapi.json is, beside the routes,
// so the same access rule meets it; no entry links to it.
func CataloguePage[T any](rs []model.Resource, ops []T, resourceOf func(T) string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		name := q.Get("resource")
		if len(q) > 1 || len(q["resource"]) != len(q) || len(q["resource"]) > 1 {
			problem(w, http.StatusBadRequest, codeInvalidQuery, "the only parameter of the catalogue is resource, once")
			return
		}
		doc := struct {
			Operations   []T           `json:"operations"`
			Problems     []Problem     `json:"problems"`
			Resources    []resourceDoc `json:"resources"`
			Partitioning *partitioning `json:"partitioning,omitempty"`
		}{Operations: []T{}, Problems: problemTable, Resources: []resourceDoc{}, Partitioning: partitioningOf(rs)}
		if _, ok := q["resource"]; ok && !slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Name == name }) {
			problem(w, http.StatusBadRequest, codeInvalidQuery, "resource "+name+" is not a resource of the service")
			return
		}
		for _, op := range ops {
			if _, ok := q["resource"]; !ok || resourceOf(op) == name {
				doc.Operations = append(doc.Operations, op)
			}
		}
		for _, r := range rs {
			if _, ok := q["resource"]; !ok || r.Name == name {
				doc.Resources = append(doc.Resources, resourceDoc{r.Name, r.Actions(), r.Vocabulary()})
			}
		}
		b, err := json.Marshal(doc)
		if err != nil {
			problem(w, http.StatusInternalServerError, codeInternal, "the catalogue could not be written")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}
