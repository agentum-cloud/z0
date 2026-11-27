package z0

import (
	"net/http"
	"strings"
)

// root is where the service is, for the hrefs of a document: the path that
// http.StripPrefix took off (the request as sent has it) and the one a proxy took
// off (WithBasePath says it). It is a path, never a host.
func (h resourceHandler) root(req *http.Request) string {
	uri, _, _ := strings.Cut(req.RequestURI, "?")
	prefix := ""
	if p := req.URL.EscapedPath(); strings.HasPrefix(uri, "/") && strings.HasSuffix(uri, p) {
		prefix = strings.TrimSuffix(uri, p)
	}
	return h.base + prefix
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
func fieldDocs(r Resource) []map[string]any {
	out := make([]map[string]any, 0, len(r.Fields))
	for _, f := range r.Fields {
		s := f.jsonSchema(false)
		d := map[string]any{"name": f.Name, "type": f.Type.String()}
		if f.Required {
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
// controls its state offers. A deleted record has no self, since its address
// answers 404, and only the controls that need a deleted record.
func (h resourceHandler) recordDoc(req *http.Request, rec Record) map[string]any {
	doc := make(map[string]any, len(rec)+3)
	for k, v := range rec {
		doc[k] = v
	}
	id, _ := rec["id"].(string)
	collection := h.root(req) + "/" + h.r.Plural
	live := isLive(rec)
	links := map[string]any{"collection": link(collection)}
	if live {
		links["self"] = link(collection + "/" + id)
	}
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
			c["headers"] = map[string]any{"If-Match": etagOf(version(rec), true)}
		}
		controls[op.Name] = c
	}
	doc["_links"], doc["_fields"], doc["_controls"] = links, h.fieldDocs, controls
	return doc
}
