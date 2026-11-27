// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"

	"github.com/agentum-cloud/z0/internal/engine"
)

// root is where the service is, for the hrefs of a document: the path that
// http.StripPrefix took off (the request as sent has it) and the one a proxy took
// off (WithBasePath says it). It is a path, never a host.
func (h resourceHandler) root(req *http.Request) string { return rootOf(h.base, req) }

func rootOf(base string, req *http.Request) string {
	uri, _, _ := strings.Cut(req.RequestURI, "?")
	prefix := ""
	if p := req.URL.EscapedPath(); strings.HasPrefix(uri, "/") && strings.HasSuffix(uri, p) {
		prefix = strings.TrimSuffix(uri, p)
	}
	return base + prefix
}

func link(href string) map[string]any { return map[string]any{"href": href} }

// bodyType is the media type of the body an operation takes, "" for none.
func bodyType(b Body) string {
	switch b {
	case BodyRecord:
		return "application/json"
	case BodyPatch:
		return "application/merge-patch+json"
	}
	return ""
}

// fieldDocs is the _fields of a resource, in the order they were declared. What
// each says is read from the schema of the field, so OpenAPI and this have one source.
func fieldDocs(r model.Resource) []map[string]any {
	out := make([]map[string]any, 0, len(r.Fields))
	for _, f := range r.Fields {
		s := model.JSONSchema(f, false)
		d := map[string]any{"name": f.Name, "type": f.Type.String()}
		if !f.Optional {
			d["required"] = true
		}
		for from, to := range map[string]string{"default": "default", "enum": "options", "minLength": "minLength",
			"maxLength": "maxLength", "minimum": "minimum", "maximum": "maximum"} {
			if v, ok := s[from]; ok {
				d[to] = v
			}
		}
		out = append(out, d)
	}
	return out
}

// recordDoc is the document of a record: its members, its links, its fields and the
// controls its state offers: a deleted record offers only the controls that need one.
func (h resourceHandler) recordDoc(req *http.Request, rec model.Record, withFields bool) map[string]any {
	doc := make(map[string]any, len(rec)+3)
	maps.Copy(doc, rec)
	id, _ := rec["id"].(string)
	collection := h.root(req) + "/" + h.r.Plural
	live := engine.IsLive(rec)
	links := map[string]any{"self": link(collection + "/" + id), "collection": link(collection)}
	controls := map[string]any{}
	for _, op := range operations(h.r) {
		if op.On != OnRecord || !op.Writes || op.Needs == StateLive && !live || op.Needs == StateDeleted && live {
			continue
		}
		c := map[string]any{"method": op.Method, "href": collection + strings.ReplaceAll(op.Path, "{id}", id)}
		if t := bodyType(op.Body); t != "" {
			c["type"] = t
		}
		if op.Version {
			c["headers"] = map[string]any{"If-Match": etagOf(model.Version(rec), true)}
		}
		controls[op.Name] = c
	}
	doc["_links"], doc["_controls"] = links, controls
	if withFields {
		doc["_fields"] = h.fieldDocs
	}
	return doc
}

// controlName is the name of an operation's control: the row's own, but the list is a search.
func controlName(op Operation) string {
	if op.Name == "list" {
		return "search"
	}
	return op.Name
}

// searchDocs is the fields of the search control of r: one for each query parameter of
// the list, read from the same lists the handler and OpenAPI read.
func searchDocs(r model.Resource) []map[string]any {
	var out []map[string]any
	for _, p := range model.FilterParams(r) {
		d := map[string]any{"name": p.Name, "type": p.Type.String()}
		for _, f := range r.Fields {
			if f.Name == p.Field && p.Op == "eq" && f.Enum != nil {
				d["options"] = f.Enum
			}
		}
		out = append(out, d)
	}
	var sorts []string
	for _, k := range model.SortKeys(r) {
		sorts = append(sorts, k.Name, "-"+k.Name)
	}
	return append(out,
		map[string]any{"name": "sort", "type": "string", "options": sorts, "default": "created_at"},
		map[string]any{"name": "limit", "type": "int", "minimum": 1, "maximum": maxLimit, "default": defaultLimit},
		map[string]any{"name": "include_deleted", "type": "bool", "default": false})
}

// pageLinks are the hrefs of a page of the list: its own, the first, and the next ("" on the last
// page). The query of the request is kept, except for the cursor, which is the page's own.
func (h resourceHandler) pageLinks(req *http.Request, next string) (self, first, nextHref string) {
	collection := h.root(req) + "/" + h.r.Plural
	vals, _ := url.ParseQuery(req.URL.RawQuery) // it parsed, or the list would have refused it
	href := func(cursor string) string {
		v := vals.Clone()
		v.Del("cursor")
		if cursor != "" {
			v.Set("cursor", cursor)
		}
		if len(v) == 0 {
			return collection
		}
		return collection + "?" + v.Encode()
	}
	if next != "" {
		nextHref = href(next)
	}
	return href(vals.Get("cursor")), href(""), nextHref
}

// linkHeader is the Link header (RFC 8288) of a page: first and next, for a client that
// reads no document.
func linkHeader(first, next string) string {
	s := "<" + first + `>; rel="first"`
	if next != "" {
		s += ", <" + next + `>; rel="next"`
	}
	return s
}

// collectionDoc is the document of a page of records: the links of the page, the fields
// once, each record as a document without them, and the controls of the collection.
func (h resourceHandler) collectionDoc(req *http.Request, recs []model.Record, self, first, next string) map[string]any {
	collection := h.root(req) + "/" + h.r.Plural
	links := map[string]any{"self": link(self), "first": link(first)}
	if next != "" {
		links["next"] = link(next)
	}
	items := make([]any, len(recs))
	for i, rec := range recs {
		items[i] = h.recordDoc(req, rec, false)
	}
	controls := map[string]any{}
	for _, op := range operations(h.r) {
		if op.On != OnCollection || op.Body == BodyBatch { // the batch is plain JSON only
			continue
		}
		c := map[string]any{"method": op.Method, "href": collection + op.Path}
		if t := bodyType(op.Body); t != "" {
			c["type"] = t
		}
		if op.Name == "list" {
			c["fields"] = h.searchDocs
		}
		controls[controlName(op)] = c
	}
	return map[string]any{"_links": links, "_fields": h.fieldDocs, "_items": items, "_controls": controls}
}

// entry answers the root of the service: a link to every resource and to every page (the explorer, the OpenAPI document).
// A browser, which asks for text/html, is sent to the explorer when there is one.
func entry(rs []model.Resource, base string, pages map[string]extra) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		root := rootOf(base, req)
		links := map[string]any{"self": link(root + "/")}
		hrefs := map[string]string{}
		for pattern, p := range pages {
			_, path, _ := strings.Cut(pattern, " ")
			hrefs[p.rel] = root + path
			links[p.rel] = link(hrefs[p.rel])
		}
		if href, ok := hrefs["service-doc"]; ok && wantsHTML(req) {
			http.Redirect(w, req, href, http.StatusSeeOther)
			return
		}
		if !acceptsHyper(req) {
			problem(w, http.StatusNotAcceptable, codeNotAcceptable, "the entry of the service is only in "+mediaHyper)
			return
		}
		items := make([]any, len(rs))
		for i, r := range rs {
			items[i] = map[string]any{"name": r.Name, "href": root + "/" + r.Plural}
		}
		links["item"] = items
		replyDoc(w, http.StatusOK, map[string]any{"_links": links})
	}
}

// replyDoc answers with a z0 Hypermedia document.
func replyDoc(w http.ResponseWriter, code int, d map[string]any) {
	w.Header().Set("Content-Type", mediaHyper)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(d)
}
