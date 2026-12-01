// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// expandEdges reads ?expand= of a list or a get: the to-one edges it names, in order, nil when there is none. It is
// refused (the error is the text of a 400) unless the request asks for z0 Hypermedia, which alone has _embedded; and
// for a name that is no edge of the resource, a name given twice, and more than model.MaxExpand names. Nothing is read yet.
func (h resourceHandler) expandEdges(req *http.Request) ([]model.Field, error) {
	vals, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil && strings.Contains(req.URL.RawQuery, "expand") { // the pair that failed may be the one
		return nil, fmt.Errorf("the query string is malformed: %v", err)
	}
	vs, ok := vals["expand"]
	switch {
	case !ok:
		return nil, nil
	case len(vs) != 1:
		return nil, fmt.Errorf("query parameter \"expand\" is given %d times", len(vs))
	case !wantsHyper(req):
		return nil, fmt.Errorf("expand needs %s", mediaHyper)
	}
	names := strings.Split(vs[0], ",")
	if vs[0] == "" || len(names) > model.MaxExpand {
		return nil, fmt.Errorf("expand names one to %d edges, separated by commas", model.MaxExpand)
	}
	var edges []model.Field
	for i, name := range names {
		at := slices.IndexFunc(h.r.Fields, func(f model.Field) bool { return f.Type == model.Ref && model.EdgeName(f) == name })
		switch {
		case at < 0:
			return nil, fmt.Errorf("expand: %q is not a to-one edge of %s (they are: %s)", name, h.r.Name, strings.Join(model.ExpandNames(h.r), ", "))
		case slices.Contains(names[:i], name):
			return nil, fmt.Errorf("expand names %q twice", name)
		}
		edges = append(edges, h.r.Fields[at])
	}
	return edges, nil
}

// embedded is the _embedded member of the document of rec: for each edge whose target the read returned, the target as its
// own resource draws an item of a list. nil when there is none (the link of the edge stays, it is part of rec).
func (h resourceHandler) embedded(req *http.Request, rec model.Record, edges []model.Field, emb engine.Embedded) map[string]any {
	var out map[string]any
	for _, f := range edges {
		id, _ := rec[f.Name].(string)
		if t, ok := emb.Targets[model.EdgeName(f)][id]; ok {
			if out == nil {
				out = map[string]any{}
			}
			out[model.EdgeName(f)] = h.handlers[f.Target].recordDoc(req, t, false, emb.Denied)
		}
	}
	return out
}

// embeddedSize is what the targets embedded in rec weigh in the cut of a page.
func (h resourceHandler) embeddedSize(rec model.Record, edges []model.Field, emb engine.Embedded) (n int) {
	for _, f := range edges {
		id, _ := rec[f.Name].(string)
		if t, ok := emb.Targets[model.EdgeName(f)][id]; ok {
			n += model.RecordSize(t)
		}
	}
	return n
}
