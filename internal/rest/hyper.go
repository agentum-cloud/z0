// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// root is where the service is, for the hrefs of a document: the path that
// http.StripPrefix took off (the request as sent has it) and the one a proxy took
// off (WithBasePath says it). It is a path, never a host.
func (h resourceHandler) root(req *http.Request) string { return Root(h.base, req) }

// collection is the URL of the resource's collection.
func (h resourceHandler) collection(req *http.Request) string {
	return h.root(req) + "/" + h.r.Plural
}

// Root is the path the service is reached under: base, which a proxy took off (WithBasePath), then what a handler on this machine took off (the
// request line holds it still). It reads no header. What was taken off counts only when it is a path as a base path is: a browser reads //name
// and /\name as another host, and a page is sent to an address that starts with this.
func Root(base string, req *http.Request) string {
	uri, _, _ := strings.Cut(req.RequestURI, "?")
	prefix, cut := strings.CutSuffix(uri, req.URL.EscapedPath())
	if !cut || !basePathForm.MatchString(prefix) {
		return base
	}
	return base + prefix
}

func link(href string) map[string]any { return map[string]any{"href": href} }

// bodyType is the media type of the body an operation takes, "" for none.
func bodyType(b model.BodyKind) string {
	switch b {
	case model.BodyRecord, model.BodyCreate, model.BodyAction, model.BodyRead:
		return "application/json"
	case model.BodyPatch:
		return "application/merge-patch+json"
	}
	return ""
}

// fields is docs for the request: the same list, except that the href of an edge's options has the root in it. It is never nil, which would be
// written as null where the document says a list.
func (h resourceHandler) fields(req *http.Request, docs []map[string]any) []map[string]any {
	out := append([]map[string]any{}, docs...)
	for i, d := range out {
		if o, ok := d["options"].(map[string]any); ok {
			d, o = maps.Clone(d), maps.Clone(o)
			o["href"] = h.root(req) + o["href"].(string)
			d["options"] = o
			out[i] = d
		}
	}
	return out
}

// recordDoc is the document of a record: its members, its links, its fields and the
// controls its state offers: a deleted record offers only the controls that need one, and none the rule denies now (denied is
// what the probe of the read found: see engine.Offers).
func (h resourceHandler) recordDoc(req *http.Request, rec model.Record, withFields bool, denied engine.Denied) map[string]any {
	doc := make(map[string]any, len(rec)+3)
	maps.Copy(doc, rec)
	id, _ := rec["id"].(string)
	collection := h.collection(req)
	live := model.IsLive(rec)
	links := map[string]any{"self": link(collection + "/" + id), "collection": link(collection)}
	for _, f := range h.r.Fields { // an edge links to its target, a target to the records that name it
		if t, _ := rec[f.Name].(string); f.Type == model.Ref && t != "" {
			links[model.EdgeName(f)] = link(h.root(req) + "/" + h.plurals[f.Target] + "/" + t)
		}
	}
	for _, in := range h.r.Inbound {
		if h.r.Peers[in.From].Private { // its records have no route to link to
			continue
		}
		links[in.Name] = link(h.root(req) + "/" + in.Plural + "?" + url.QueryEscape(in.Field) + "=" + id)
	}
	controls, waits, refused := map[string]any{}, []map[string]any{}, []map[string]any{}
	for _, op := range h.ops {
		if op.On != model.OnRecord || !op.Writes && op.Read == nil && !fileOffered(op, rec) || op.Needs == model.StateLive && !live || op.Needs == model.StateDeleted && live || op.Action != nil && op.Action.Field != "" && !op.Action.Offered(rec) {
			continue
		}
		if !h.shows(req, op, denied, id) {
			if denied.Waits(h.r.Name, id, model.Op(op.Name)) {
				waits = append(waits, h.approvable(req, op))
			} else if step, ok := denied.Refused(h.r.Name, id, model.Op(op.Name)); ok {
				refused = append(refused, refusedDoc(op, step))
			}
			continue
		}
		c := control(op, collection+strings.ReplaceAll(op.Path, "{id}", id))
		// Only the individual decision's offered read carries the editor contract.
		// It describes the grammar, never the inputs of a potentially masked version.
		if withFields && h.r.Name == model.ResDecision && op.Read != nil && op.Name == "evaluate" && (rec["resource"] == nil || rec["resource"] == "") {
			c["expression"] = map[string]any{
				"contract": "expression.v1", "context": "decision.first.number", "revision": "1",
				"operators": []string{string(model.ExprAdd), string(model.ExprSub), string(model.ExprMul), string(model.ExprDiv), string(model.FnMin), string(model.FnMax), string(model.FnRound)},
				"scale":     model.MaxRoundScale, "maxLength": model.MaxDecimalText,
			}
		}
		if op.Read != nil && !withFields { // how a read is asked is said once, by the record's own document, and not on each of a list
			delete(c, "description")
		}
		if op.Action != nil && op.Body == model.BodyAction {
			c["fields"] = h.fields(req, h.actionDocs[op.Action.Name])
		}
		if op.Action != nil && op.Action.Field != "" { // the field the action changes: the one _fields marks strict
			c["sets"] = op.Action.Field
		}
		if op.Version {
			c["headers"] = map[string]any{"If-Match": etagOf(model.Version(rec), true)}
		}
		if model.Op(op.Name) == model.OpPatch { // the fields this person may change: a hint for a form, the write is judged anew
			if w, ok := denied.Writable(h.r.Name, id); ok {
				c["writable"] = w
			}
		}
		if op.Effect == model.EffectHighImpact { // the catalogue row is the one source; the member is information, no permission
			c["high_impact"] = true
		}
		cite(req, op, c)
		controls[op.Name] = c
	}
	doc["_links"], doc["_controls"] = links, controls
	if len(waits) > 0 {
		doc["_approvable"] = waits
	}
	if len(refused) > 0 {
		doc["_refused"] = refused
	}
	if withFields {
		doc["_fields"] = h.fields(req, h.replaceDocs)
	}
	return doc
}

// approvable is what the document says of a write that only waits for the approval of others, which has no control: its name, what an approval_request
// calls it, and what its body takes, as its control would say them.
func (h resourceHandler) approvable(req *http.Request, op operation) map[string]any {
	w := map[string]any{"name": op.Name, "operation": op.ID}
	if op.Action != nil && op.Body == model.BodyAction {
		w["fields"] = h.fields(req, h.actionDocs[op.Action.Name])
	}
	return w
}

// refusedDoc is what the document says of a step of the record that the rows refuse this caller, which has no control: its name, the field it moves, and the
// table and the row of the 403.
func refusedDoc(op operation, step engine.Step) map[string]any {
	return titled(map[string]any{"name": op.Name, "sets": op.Action.Field, "decision": step.Table, "row": step.Row}, step.RowTitle)
}

// titled is m, which names a row by its key, with the title of that row beside it when it has one.
func titled(m map[string]any, title string) map[string]any {
	if title != "" {
		m["row_title"] = title
	}
	return m
}

// cite gives the control c of op the header that runs it with the approval_request this read cites, when that request is for op: a client sends
// every header of a control, so it runs it with no rule of its own.
func cite(req *http.Request, op operation, c map[string]any) {
	cited := model.VerifiedFrom(req.Context())
	if cited.Operation == "" || cited.Operation != op.ID {
		return
	}
	headers, _ := c["headers"].(map[string]any)
	if headers == nil {
		headers = map[string]any{}
		c["headers"] = headers
	}
	headers[headerApproval] = cited.ID
}

// fileOffered says op is the download or the open of a File field the record has a file in (the open only for a raster stored type):
// the two reads are controls although they write nothing. The record is readable by the one who sees this document, and so is its file.
func fileOffered(op operation, rec model.Record) bool {
	meta, _ := rec[op.Field].(map[string]any)
	ct, _ := meta["content_type"].(string)
	return op.Result == model.ResultFile && meta != nil && (!op.Inline || slices.Contains(raster, ct))
}

// control is the members every control has: how it is sent, and that its route takes no Idempotency-Key when the row says so (the one source of the
// catalogue too), so that no client takes a second try for a safe one. A read says nothing of it, one by POST neither: sent again, nothing is done twice.
// An action with a Comment has it as its description: what will happen, for the person who is asked. So has a read of a record with a body: how it is asked (recordDoc leaves it out of a list).
func control(op operation, href string) map[string]any {
	c := map[string]any{"method": op.Method, "href": href}
	if t := bodyType(op.Body); t != "" {
		c["type"] = t
	}
	if op.Effect != model.EffectRead && !op.Idempotent {
		c["idempotent"] = false
	}
	if op.Action != nil && op.Action.Comment != "" {
		c["description"] = op.Action.Comment
	}
	if op.Read != nil && op.Read.Comment != "" {
		c["description"] = op.Read.Comment
	}
	return c
}

// controlName is the name of an operation's control: the row's own, but the list is a search.
func controlName(op operation) string {
	if op.Result == model.ResultPage {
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
		if p.Enum != nil {
			d["options"] = p.Enum
		} else if o := refOptions(r, p); o != nil {
			d["options"] = o
		}
		if p.Op == model.In {
			// a comma list: the client sends `name=a,b,c`
			d["list"], d["minItems"], d["maxItems"] = true, 1, model.MaxIn
		}
		out = append(out, d)
	}
	for _, p := range model.ListParams {
		if p.Link || p.Edges && len(model.ExpandNames(r)) == 0 {
			continue
		}
		d := map[string]any{"name": p.Name, "type": p.Type.String(), "default": p.Default}
		if p.Edges { // a comma list of edge names, as an _in filter is of values
			d["options"], d["list"], d["minItems"], d["maxItems"] = model.ExpandNames(r), true, 1, model.MaxExpand
			delete(d, "default")
		}
		if p.Max != 0 {
			d["minimum"], d["maximum"] = p.Min, p.Max
		}
		if p.Name == "sort" {
			d["options"] = model.SortOptions(r)
		}
		out = append(out, d)
	}
	return out
}

// refOptions is where the choices of a filter on a Ref field are, as the options of the field's _fields entry say it, from the root of the
// service: the list of the target, the member of its records the filter takes (id), and search, the _contains parameter of the target's Title when
// that declares Search (the member is absent when it does not: the picker pages the list). nil for any other parameter, and for a target r
// does not know (r is not linked).
func refOptions(r model.Resource, p model.Param) map[string]any {
	f, ok := r.Field(p.Field)
	t := r.Peers[f.Target]
	if !ok || f.Type != model.Ref || t.Plural == "" || p.Op != model.Eq && p.Op != model.Ne && p.Op != model.In {
		return nil
	}
	o := map[string]any{"href": "/" + t.Plural, "value": "id"}
	if _, search := model.TitleSearch(t); search != "" {
		o["search"] = search
	}
	return o
}

// searchFields is the fields of the search control for an actor: no _contains parameter on a field their rows show on no record (the list still
// answers one, an empty page, as it does for a field that is NULL everywhere); and the options of a Ref filter with the root in the href, none
// when the actor cannot list the target and no search when the list shows its Title on no record (emb.Picks, from the same snapshot as the
// page); a Title hidden on some records keeps the search, which finds only the records that show it.
func (h resourceHandler) searchFields(req *http.Request, emb engine.Embedded) []map[string]any {
	out := make([]map[string]any, 0, len(h.searchDocs))
	for _, d := range h.searchDocs {
		name, _ := d["name"].(string)
		p := h.params[name]
		if p.Op == model.Contains && emb.Hidden[p.Field] {
			continue
		}
		if o, ok := d["options"].(map[string]any); ok { // an Enum's options are a list: the same for everyone
			f, _ := h.r.Field(p.Field)
			d = maps.Clone(d)
			if titled, can := emb.Picks[f.Target]; !can {
				delete(d, "options")
			} else {
				o = maps.Clone(o)
				o["href"] = h.root(req) + o["href"].(string)
				if !titled {
					delete(o, "search")
				}
				d["options"] = o
			}
		}
		out = append(out, d)
	}
	return out
}

// pageLinks are the hrefs of a page of the list: its own, the first, and the next ("" on the last
// page). The query of the request is kept, except for the cursor, which is the page's own.
func (h resourceHandler) pageLinks(req *http.Request, next string) (self, first, nextHref string) {
	collection := h.collection(req)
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
func (h resourceHandler) collectionDoc(req *http.Request, recs []model.Record, edges []model.Field, emb engine.Embedded, self, first, next string) map[string]any {
	collection := h.collection(req)
	links := map[string]any{"self": link(self), "first": link(first)}
	if next != "" {
		links["next"] = link(next)
	}
	items := make([]any, len(recs))
	for i, rec := range recs {
		doc := h.recordDoc(req, rec, false, emb.Denied)
		if e := h.embedded(req, rec, edges, emb); e != nil {
			doc["_embedded"] = e
		}
		items[i] = doc
	}
	denied := emb.Denied
	controls := map[string]any{}
	for _, op := range h.ops {
		if op.On != model.OnCollection || !h.shows(req, op, denied, "") {
			continue
		}
		c := control(op, collection+op.Path)
		if op.Result == model.ResultPage {
			c["fields"] = h.searchFields(req, emb)
		}
		cite(req, op, c)
		controls[controlName(op)] = c
	}
	return map[string]any{"_links": links, "_fields": h.fields(req, h.createDocs), "_items": items, "_controls": controls}
}

// entry answers the root of the service: a link to every resource and to every page (the explorer, the OpenAPI document).
// A browser, which asks for text/html, is sent to the explorer when there is one.
func entry(rs []model.Resource, base string, pages map[string]extra, linked map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		root := Root(base, req)
		links := map[string]any{"self": link(root + "/")}
		hrefs := map[string]string{}
		for pattern, p := range pages {
			if p.rel == "" { // a page no relation names
				continue
			}
			_, path, _ := strings.Cut(pattern, " ")
			hrefs[p.rel] = root + path
			links[p.rel] = link(hrefs[p.rel])
		}
		for rel, path := range linked {
			links[rel] = link(root + path)
		}
		if href, ok := hrefs["service-doc"]; ok && wantsHTML(req) {
			http.Redirect(w, req, href, http.StatusSeeOther)
			return
		}
		if !acceptsHyper(req) {
			problem(w, http.StatusNotAcceptable, model.CodeNotAcceptable, "the entry of the service is only in "+mediaHyper)
			return
		}
		items := []any{}
		for _, r := range rs {
			if r.Routed() { // else it has no route to link to
				items = append(items, map[string]any{"name": r.Name, "href": root + "/" + r.Plural})
			}
		}
		links["item"] = items
		controls := map[string]any{"batch": map[string]any{"method": http.MethodPost, "href": root + "/batch", "type": "application/json"}}
		replyDoc(w, http.StatusOK, map[string]any{"_links": links, "_controls": controls})
	}
}

// replyDoc answers with a z0 Hypermedia document.
func replyDoc(w http.ResponseWriter, code int, d map[string]any) {
	writeBody(w, code, mediaHyper, encode(d))
}

// The write controls a document offers, by what it draws: a live record, a deleted one, the collection.
const (
	forLive = iota
	forDeleted
	forCollection
)

// offerKind is what rec is as a document: nil is the collection.
func offerKind(rec model.Record) int {
	switch {
	case rec == nil:
		return forCollection
	case model.IsLive(rec):
		return forLive
	}
	return forDeleted
}

// shows says the document of the record id ("" the collection) offers the control of op: any row by the probe (denied), and a row a module serves by its
// scope besides (offered), and never when its route is no control (a step of a page or a program: z0.Route.NoControl).
func (h resourceHandler) shows(req *http.Request, op operation, denied engine.Denied, id string) bool {
	if op.override != nil && (op.Action.Served.NoControl || !offered(req, h.r, op)) {
		return false
	}
	return !denied.Has(h.r.Name, id, model.Op(op.Name))
}

// controlOps reads the table of operations: the write operations of r that a live record, a deleted one and the collection
// offer. The probe asks the rule about exactly these, so a new row of the table is probed with no other change. A row a module serves is
// probed only when its handler asks the rows itself (z0.Route.AsksRows); of any other the scope alone decides (offered).
func controlOps(ops []operation) (out [3][]model.Op) {
	for _, op := range ops {
		if (!op.Writes && (op.Read == nil || len(op.Read.Required) == 0)) || op.override != nil && !op.Action.Served.AsksRows {
			continue
		}
		a := model.Op(op.Name)
		switch {
		case op.On == model.OnCollection:
			out[forCollection] = append(out[forCollection], a)
		case op.Needs != model.StateDeleted:
			out[forLive] = append(out[forLive], a)
		}
		if op.On == model.OnRecord && op.Needs != model.StateLive {
			out[forDeleted] = append(out[forDeleted], a)
		}
	}
	return out
}

// offersFor is the probe of a read: z0 Hypermedia draws controls, plain JSON none, so only the first asks the rule.
func (h resourceHandler) offersFor(req *http.Request) engine.Offers {
	if wantsHyper(req) {
		return h.offers
	}
	return nil
}

// deniedAfterWrite is the probe of the document of a committed write, in a View after it. The answer is a hint, not to fail
// for the rule: an error of the View leaves every control in.
func (h resourceHandler) deniedAfterWrite(req *http.Request, res response) engine.Denied {
	id, _ := res.rec["id"].(string)
	if !wantsHyper(req) || res.rec["version"] == nil || id == "" {
		return engine.Denied{}
	}
	d, err := engine.Probe(req.Context(), h.store, h.r, id, h.offers)
	if err != nil {
		return engine.Denied{}
	}
	return d
}
