// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// call sends one request with the given headers.
func call(h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	h.ServeHTTP(w, req)
	return w
}

var asHyper = map[string]string{"Accept": mediaHyper}

func doc(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if w.Header().Get("Content-Type") != mediaHyper {
		t.Fatalf("Content-Type %q, want %s: %d %s", w.Header().Get("Content-Type"), mediaHyper, w.Code, w.Body)
	}
	var d map[string]any
	unmarshal(t, w.Body.Bytes(), &d)
	return d
}

func controlsOf(d map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	c, _ := d["_controls"].(map[string]any)
	for k, v := range c {
		out[k] = v.(map[string]any)
	}
	return out
}

func controlNames(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestAcceptDecidesTheRepresentation(t *testing.T) {
	t.Parallel()
	for accept, want := range map[string]bool{
		"":                                false,
		"*/*":                             false,
		"application/json":                false,
		"text/html":                       false,
		mediaHyper:                        true,
		"APPLICATION/VND.Z0+JSON":         true,
		mediaHyper + ", application/json": true,
		"application/json, " + mediaHyper + ";q=0.5": false,
		mediaHyper + ";q=0.5, */*":                   false,
		mediaHyper + ";q=0":                          false,
		mediaHyper + ", */*;q=0.1":                   true,
		"application/*, " + mediaHyper + ";q=0.9":    false,
		"garbage;;, " + mediaHyper:                   true,
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Accept", accept)
		if got := wantsHyper(req); got != want {
			t.Errorf("Accept %q: %v, want %v", accept, got, want)
		}
	}
}

func TestEveryAnswerVariesOnAccept(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/tickets", ""}, {"GET", "/tickets/" + someID, ""}, {"GET", "/nope", ""},
		{"POST", "/tickets", `{"title":"ab"}`}, {"PUT", "/tickets", `{}`}, {"POST", "/tickets", `{"title":"fine"}`},
	} {
		if v := call(h, c.method, c.path, c.body, nil).Header().Values("Vary"); !slices.Contains(v, "Accept") {
			t.Errorf("%s %s: Vary %v", c.method, c.path, v)
		}
	}
}

func createTicket(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	w := call(h, "POST", "/tickets", body, nil)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return rec["id"].(string)
}

func TestARecordInHypermedia(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"Printer jam","reporter":"ana@example.com"}`)
	plain := call(h, "GET", "/tickets/"+id, "", nil)
	w := call(h, "GET", "/tickets/"+id, "", asHyper)
	d := doc(t, w)
	if w.Code != 200 || w.Header().Get("ETag") != `"1.z0"` || plain.Header().Get("ETag") != `"1"` || w.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("%d, ETag %q (plain %q), Cache-Control %q", w.Code, w.Header().Get("ETag"), plain.Header().Get("ETag"), w.Header().Get("Cache-Control"))
	}
	var rec map[string]any
	unmarshal(t, plain.Body.Bytes(), &rec)
	for k, v := range rec { // the members of the record are the plain ones
		if !reflect.DeepEqual(d[k], v) {
			t.Errorf("member %s: %v, plain %v", k, d[k], v)
		}
	}
	for k := range d {
		if _, plainHas := rec[k]; !plainHas && !strings.HasPrefix(k, "_") {
			t.Errorf("member %s is neither the plain record's nor reserved", k)
		}
	}
	self := "/tickets/" + id
	if !reflect.DeepEqual(d["_links"], map[string]any{"self": map[string]any{"href": self}, "collection": map[string]any{"href": "/tickets"}}) {
		t.Errorf("_links %v", d["_links"])
	}
	if !reflect.DeepEqual(controlsOf(d), map[string]map[string]any{
		"update": {"method": "PUT", "href": self, "type": "application/json", "headers": map[string]any{"If-Match": `"1.z0"`}},
		"patch":  {"method": "PATCH", "href": self, "type": "application/merge-patch+json", "headers": map[string]any{"If-Match": `"1.z0"`}},
		"delete": {"method": "DELETE", "href": self, "headers": map[string]any{"If-Match": `"1.z0"`}},
	}) {
		t.Errorf("_controls %v", d["_controls"])
	}
	wantFields := []any{
		map[string]any{"name": "title", "type": "string", "required": true, "minLength": 3.0, "maxLength": 20.0},
		map[string]any{"name": "status", "type": "string", "options": []any{"open", "closed"}, "default": "open"},
		map[string]any{"name": "priority", "type": "int", "minimum": 1.0, "maximum": 5.0, "default": 3.0},
		map[string]any{"name": "reporter", "type": "email", "maxLength": 30.0},
		map[string]any{"name": "done", "type": "bool", "default": false},
		map[string]any{"name": "points", "type": "int", "minimum": 0.0, "maximum": 9007199254740991.0},
	}
	if !reflect.DeepEqual(d["_fields"], wantFields) {
		t.Errorf("_fields %v", d["_fields"])
	}
	if _, has := rec["_links"]; has {
		t.Error("the plain record has hypermedia members")
	}
}

func TestDeleteAndRestoreInHypermedia(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"one"}`)
	other := createTicket(t, h, `{"title":"two"}`)
	if w := call(h, "DELETE", "/tickets/"+other, "", nil); w.Code != 204 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" {
		t.Errorf("plain delete: %d %q", w.Code, w.Body)
	}
	w := call(h, "DELETE", "/tickets/"+id, "", map[string]string{"Accept": mediaHyper, "If-Match": `"1.z0"`})
	d := doc(t, w)
	restore := controlsOf(d)
	if w.Code != 200 || d["deleted_at"] == nil || d["version"] != 2.0 || w.Header().Get("ETag") != `"2.z0"` {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if links := d["_links"].(map[string]any); links["self"] == nil || links["collection"] == nil {
		t.Errorf("a deleted record has its self and collection: %v", links)
	}
	if !reflect.DeepEqual(controlNames(restore), []string{"erase", "restore"}) || d["_fields"] == nil {
		t.Fatalf("a deleted record offers restore and erase only, and keeps its fields: %s", w.Body)
	}
	c := restore["restore"]
	if c["method"] != "POST" || c["href"] != "/tickets/"+id+"/restore" || c["type"] != nil {
		t.Errorf("restore: %v", c)
	}
	// run it from the document, with the headers it gives
	hdr := map[string]string{"Accept": mediaHyper}
	for k, v := range c["headers"].(map[string]any) {
		hdr[k] = v.(string)
	}
	back := doc(t, call(h, c["method"].(string), c["href"].(string), "", hdr))
	if back["deleted_at"] != nil || back["version"] != 3.0 || !reflect.DeepEqual(controlNames(controlsOf(back)), []string{"delete", "patch", "update"}) {
		t.Errorf("restored: %v", back)
	}
}

func TestIfMatchTakesEitherTag(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	body := `{"title":"abcd"}`
	for _, c := range []struct {
		tag  string
		want int
	}{{`"1.z0"`, 200}, {`"2"`, 200}, {`"2.z0"`, 412}, {`"1"`, 412}, {`"1.zz"`, 412}, {`"x.z0"`, 412}} { // in this order: each 200 makes a version
		tag, want := c.tag, c.want
		if w := call(h, "PUT", "/tickets/"+id, body, map[string]string{"If-Match": tag}); w.Code != want {
			t.Errorf("If-Match %s: %d, want %d: %s", tag, w.Code, want, w.Body)
		}
	}
}

func TestAReplayIsMadeInTheRepresentationAsked(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	for _, c := range []struct{ first, again string }{{"", mediaHyper}, {mediaHyper, ""}} {
		key := map[string]string{"Idempotency-Key": "key-" + c.first + c.again}
		first := call(h, "POST", "/tickets", `{"title":"once"}`, mergeHdr(key, map[string]string{"Accept": c.first}))
		again := call(h, "POST", "/tickets", `{"title":"once"}`, mergeHdr(key, map[string]string{"Accept": c.again}))
		if first.Code != 201 || again.Code != 201 || again.Header().Get("Idempotent-Replayed") != "true" || first.Header().Get("Location") != again.Header().Get("Location") {
			t.Fatalf("%q then %q: %d %d replayed %q", c.first, c.again, first.Code, again.Code, again.Header().Get("Idempotent-Replayed"))
		}
		wantType, wantTag := "application/json", `"1"`
		if c.again != "" {
			wantType, wantTag = mediaHyper, `"1.z0"`
		}
		if again.Header().Get("Content-Type") != wantType || again.Header().Get("ETag") != wantTag {
			t.Errorf("the replay of %q asked as %q: %q %q", c.first, c.again, again.Header().Get("Content-Type"), again.Header().Get("ETag"))
		}
		if c.again != "" {
			if d := doc(t, again); d["_links"] == nil || d["version"] != 1.0 {
				t.Errorf("the replay is a document: %s", again.Body)
			}
		}
	}
}

func mergeHdr(a, b map[string]string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, a)
	for k, v := range b {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func TestTheHrefsFollowWhereTheServiceIs(t *testing.T) {
	t.Parallel()
	mk := func(opts ...Option) http.Handler {
		h, err := Handler([]model.Resource{ticket}, testdb.NewStore(t, ticket), opts...)
		if err != nil {
			t.Fatal(err)
		}
		return versioned(h)
	}
	id := ""
	for name, c := range map[string]struct {
		h            http.Handler
		prefix, want string
	}{
		"at the root":       {mk(), "", ""},
		"under StripPrefix": {http.StripPrefix("/api", mk()), "/api", "/api"},
		"behind a proxy":    {mk(WithBasePath("/shop")), "", "/shop"},
		"both":              {http.StripPrefix("/api", mk(WithBasePath("/shop"))), "/api", "/shop/api"},
	} {
		w := call(c.h, "POST", c.prefix+"/tickets", `{"title":"abc"}`, asHyper)
		var rec model.Record
		unmarshal(t, w.Body.Bytes(), &rec)
		id = rec["id"].(string)
		d := doc(t, call(c.h, "GET", c.prefix+"/tickets/"+id, "", asHyper))
		self := d["_links"].(map[string]any)["self"].(map[string]any)["href"]
		if self != c.want+"/tickets/"+id || d["_links"].(map[string]any)["collection"].(map[string]any)["href"] != c.want+"/tickets" {
			t.Errorf("%s: %v", name, d["_links"])
		}
		for n, ctl := range controlsOf(d) {
			if !strings.HasPrefix(ctl["href"].(string), c.want+"/tickets/"+id) {
				t.Errorf("%s: %s href %v", name, n, ctl["href"])
			}
		}
		if loc := w.Header().Get("Location"); loc != c.want+"/tickets/"+id {
			t.Errorf("%s: Location %q", name, loc)
		}
	}
}

// TestTheControlsAreTheTable: what a record offers is the operations table read by state,
// so the document and the routes cannot disagree.
func TestTheControlsAreTheTable(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	for state, d := range map[model.RecState]map[string]any{
		model.StateLive:    doc(t, call(h, "GET", "/tickets/"+id, "", asHyper)),
		model.StateDeleted: doc(t, call(h, "DELETE", "/tickets/"+id, "", asHyper)),
	} {
		got := controlsOf(d)
		var want []string
		for _, op := range operations(ticket) {
			if op.On == model.OnRecord && op.Writes && (op.Needs == state || op.Needs == model.StateAny) {
				want = append(want, op.Name)
				c := got[op.Name]
				if c["method"] != op.Method || c["href"] != "/tickets/"+id+strings.TrimPrefix(op.Path, "/{id}") ||
					(c["headers"] != nil) != op.Version || (c["type"] != nil) != (op.Body != model.BodyNone) {
					t.Errorf("%v %s: %v does not follow its row %+v", state, op.Name, c, op)
				}
			}
		}
		slices.Sort(want)
		if !reflect.DeepEqual(controlNames(got), want) {
			t.Errorf("state %v offers %v, the table says %v", state, controlNames(got), want)
		}
	}
}

func TestABatchStaysPlain(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	w := call(h, "POST", "/batch", `{"operations":[{"resource":"tickets","op":"create","body":{"title":"abc"}}]}`, asHyper)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || len(w.Header().Values("ETag")) != 0 || !strings.Contains(w.Body.String(), `"results"`) {
		t.Errorf("%d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
}

func twoResources(t *testing.T, opts ...Option) http.Handler {
	t.Helper()
	h, err := Handler([]model.Resource{ticket, order}, testdb.NewStore(t, ticket, order), opts...)
	if err != nil {
		t.Fatal(err)
	}
	return versioned(h)
}

func TestTheEntry(t *testing.T) {
	t.Parallel()
	h := twoResources(t)
	for _, accept := range []string{"", "*/*", mediaHyper, "application/*", "application/json, " + mediaHyper + ";q=0.1", mediaHyper + ";q=nan, */*", "*/*;q=bad"} {
		hdr := map[string]string{}
		if accept != "" {
			hdr["Accept"] = accept
		}
		w := call(h, "GET", "/", "", hdr)
		d := doc(t, w)
		want := map[string]any{"self": map[string]any{"href": "/"}, "item": []any{
			map[string]any{"name": "ticket", "href": "/tickets"}, map[string]any{"name": "order", "href": "/orders"}}}
		batch := map[string]any{"batch": map[string]any{"method": "POST", "href": "/batch", "type": "application/json"}}
		if w.Code != 200 || !reflect.DeepEqual(d["_links"], want) || !reflect.DeepEqual(d["_controls"], batch) || len(d) != 2 || !slices.Contains(w.Header().Values("Vary"), "Accept") {
			t.Errorf("Accept %q: %d %s", accept, w.Code, w.Body)
		}
	}
	for _, accept := range []string{"application/json", "text/html", mediaHyper + ";q=0", "application/json, text/plain"} {
		if w := call(h, "GET", "/", "", map[string]string{"Accept": accept}); w.Code != 406 || codeOf(t, w) != model.CodeNotAcceptable {
			t.Errorf("Accept %q: %d %s", accept, w.Code, w.Body)
		}
	}
	// under a prefix the entry says so, and what it links to answers
	p := http.StripPrefix("/api", twoResources(t, WithBasePath("/shop")))
	d := doc(t, call(p, "GET", "/api/", "", asHyper))
	items := d["_links"].(map[string]any)["item"].([]any)
	if d["_links"].(map[string]any)["self"].(map[string]any)["href"] != "/shop/api/" || items[0].(map[string]any)["href"] != "/shop/api/tickets" {
		t.Errorf("%v", d["_links"])
	}
	if w := call(h, "GET", items[1].(map[string]any)["href"].(string)[len("/shop/api"):], "", asHyper); w.Code != 200 {
		t.Errorf("an item of the entry: %d", w.Code)
	}
}

func TestACollectionInHypermedia(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	var ids []string
	for _, title := range []string{"one", "two", "three"} {
		ids = append(ids, createTicket(t, h, `{"title":"`+title+`"}`))
	}
	w := call(h, "GET", "/tickets?limit=2&status=open", "", asHyper)
	d := doc(t, w)
	links := d["_links"].(map[string]any)
	href := func(rel string, m map[string]any) string {
		l, _ := m[rel].(map[string]any)
		s, _ := l["href"].(string)
		return s
	}
	if w.Code != 200 || href("self", links) != "/tickets?limit=2&status=open" || href("first", links) != "/tickets?limit=2&status=open" ||
		!strings.HasPrefix(href("next", links), "/tickets?cursor=") || !strings.HasSuffix(href("next", links), "&limit=2&status=open") {
		t.Fatalf("%d %v", w.Code, links)
	}
	items := d["_items"].([]any)
	if len(items) != 2 {
		t.Fatalf("%d items", len(items))
	}
	for i, it := range items {
		m := it.(map[string]any)
		if m["id"] != ids[i] || m["_fields"] != nil || href("self", m["_links"].(map[string]any)) != "/tickets/"+ids[i] || len(m["_controls"].(map[string]any)) != 3 {
			t.Errorf("item %d: %v", i, m)
		}
	}
	if !reflect.DeepEqual(d["_fields"], doc(t, call(h, "GET", "/tickets/"+ids[0], "", asHyper))["_fields"]) {
		t.Error("_fields of a collection and of a record differ")
	}
	// the next page: its self has the cursor, and it is the last
	d2 := doc(t, call(h, "GET", href("next", links), "", asHyper))
	l2 := d2["_links"].(map[string]any)
	if href("self", l2) != href("next", links) || href("first", l2) != "/tickets?limit=2&status=open" || l2["next"] != nil || len(d2["_items"].([]any)) != 1 {
		t.Errorf("page 2: %v", d2)
	}
	// no query at all
	if l := doc(t, call(h, "GET", "/tickets", "", asHyper))["_links"].(map[string]any); href("self", l) != "/tickets" || href("first", l) != "/tickets" {
		t.Errorf("no query: %v", l)
	}
	// the plain list is what it was
	var plain map[string]any
	unmarshal(t, call(h, "GET", "/tickets?limit=2", "", nil).Body.Bytes(), &plain)
	if plain["items"] == nil || plain["_items"] != nil {
		t.Errorf("plain: %v", plain)
	}
	// the deleted ones show with restore only
	call(h, "DELETE", "/tickets/"+ids[1], "", nil)
	var gone map[string]any
	for _, it := range doc(t, call(h, "GET", "/tickets?include_deleted=true", "", asHyper))["_items"].([]any) {
		if it.(map[string]any)["id"] == ids[1] {
			gone = it.(map[string]any)
		}
	}
	if gone == nil || gone["_links"].(map[string]any)["self"] == nil || !reflect.DeepEqual(controlNames(controlsOf(gone)), []string{"erase", "restore"}) {
		t.Errorf("a deleted record in a list: %v", gone)
	}
}

func TestTheControlsOfACollection(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	d := doc(t, call(h, "GET", "/tickets", "", asHyper))
	c := controlsOf(d)
	if !reflect.DeepEqual(controlNames(c), []string{"create", "search"}) {
		t.Fatalf("%v", c)
	}
	if !reflect.DeepEqual(c["create"], map[string]any{"method": "POST", "href": "/tickets", "type": "application/json"}) ||
		c["search"]["method"] != "GET" || c["search"]["href"] != "/tickets" || c["search"]["type"] != nil {
		t.Errorf("%v", c)
	}
	// each field of search is a parameter of the list in OpenAPI, and each parameter but cursor is a field
	raw, err := OpenAPI([]model.Resource{ticket})
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	unmarshal(t, raw, &spec)
	var list struct{ Parameters []struct{ Name string } }
	unmarshal(t, spec.Paths["/tickets"]["get"], &list)
	var inSpec, inDoc []string
	for _, p := range list.Parameters {
		if p.Name != "cursor" {
			inSpec = append(inSpec, p.Name)
		}
	}
	for _, f := range c["search"]["fields"].([]any) {
		inDoc = append(inDoc, f.(map[string]any)["name"].(string))
	}
	slices.Sort(inSpec)
	slices.Sort(inDoc)
	if !reflect.DeepEqual(inSpec, inDoc) {
		t.Errorf("search fields %v, the list parameters %v", inDoc, inSpec)
	}
	byName := map[string]map[string]any{}
	for _, f := range c["search"]["fields"].([]any) {
		byName[f.(map[string]any)["name"].(string)] = f.(map[string]any)
	}
	if !reflect.DeepEqual(byName["status"]["options"], []any{"open", "closed"}) || byName["created_at_gte"]["type"] != "time" ||
		byName["limit"]["maximum"] != 200.0 || byName["limit"]["default"] != 50.0 || byName["include_deleted"]["default"] != false ||
		!slices.Contains(byName["sort"]["options"].([]any), any("-updated_at")) || byName["sort"]["default"] != "created_at" {
		t.Errorf("%v", byName)
	}
	// a list parameter says so, with its bounds; id_in is always there
	if in := byName["status_in"]; in["list"] != true || in["minItems"] != 1.0 || in["maxItems"] != 200.0 || !reflect.DeepEqual(in["options"], []any{"open", "closed"}) ||
		byName["id_in"]["list"] != true || byName["status"]["list"] != nil {
		t.Errorf("%v", byName)
	}
	// run it as the spec says: a value for some fields, the others left out
	d = doc(t, call(h, "GET", "/tickets?status=open&limit=1", "", asHyper))
	if len(d["_items"].([]any)) > 1 {
		t.Errorf("limit: %v", d["_items"])
	}
}

// linksOf reads a Link header (RFC 8288) into relation and target.
func linksOf(t *testing.T, w *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	out := map[string]string{}
	for part := range strings.SplitSeq(w.Header().Get("Link"), ", <") {
		part = strings.TrimPrefix(part, "<")
		target, rest, ok := strings.Cut(part, ">; rel=\"")
		if !ok || !strings.HasSuffix(rest, `"`) {
			t.Fatalf("a Link header that is not <target>; rel=\"x\": %q", w.Header().Get("Link"))
		}
		out[strings.TrimSuffix(rest, `"`)] = target
	}
	return out
}

// TestTheLinkHeaderOfAPage: a client that reads no document finds the first and the next
// page in the Link header, and it says what the document says.
func TestTheLinkHeaderOfAPage(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	for _, title := range []string{"one", "two", "three"} {
		createTicket(t, h, `{"title":"`+title+`"}`)
	}
	for name, hdr := range map[string]map[string]string{"plain": nil, "hypermedia": asHyper} {
		w := call(h, "GET", "/tickets?limit=2&status=open", "", hdr)
		l := linksOf(t, w)
		if l["first"] != "/tickets?limit=2&status=open" || !strings.HasPrefix(l["next"], "/tickets?cursor=") || len(l) != 2 {
			t.Fatalf("%s: %v", name, w.Header().Values("Link"))
		}
		if name == "hypermedia" {
			links := doc(t, w)["_links"].(map[string]any)
			if links["next"].(map[string]any)["href"] != l["next"] || links["first"].(map[string]any)["href"] != l["first"] {
				t.Errorf("the header and the document differ: %v / %v", l, links)
			}
		}
		// the next page, plain or not, from the header alone
		last := call(h, "GET", l["next"], "", hdr)
		if last.Code != 200 {
			t.Fatalf("%s: following next: %d", name, last.Code)
		}
		if ll := linksOf(t, last); ll["next"] != "" || ll["first"] != l["first"] {
			t.Errorf("%s: the last page: %v", name, ll)
		}
	}
	if w := call(h, "GET", "/tickets/"+createTicket(t, h, `{"title":"abc"}`), "", nil); w.Header().Get("Link") != "" {
		t.Errorf("a record has no page links: %q", w.Header().Get("Link"))
	}
	// the prefix of the service is in them
	p := http.StripPrefix("/api", h)
	if l := linksOf(t, call(p, "GET", "/api/tickets?limit=1", "", nil)); l["first"] != "/api/tickets?limit=1" || !strings.HasPrefix(l["next"], "/api/tickets?cursor=") {
		t.Errorf("under a prefix: %v", l)
	}
}

// TestADeletedRecordIsADocumentAtItsSelf: in z0 Hypermedia the address of a deleted record answers
// the record with restore, so a client that opens a record finds out it is deleted and what it can do;
// plain JSON still answers 404.
func TestADeletedRecordIsADocumentAtItsSelf(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	call(h, "DELETE", "/tickets/"+id, "", map[string]string{"If-Match": `"1"`})
	w := call(h, "GET", "/tickets/"+id, "", asHyper)
	d := doc(t, w)
	if w.Code != 200 || d["deleted_at"] == nil || d["version"] != 2.0 || w.Header().Get("ETag") != `"2.z0"` ||
		d["_links"].(map[string]any)["self"].(map[string]any)["href"] != "/tickets/"+id ||
		!reflect.DeepEqual(controlNames(controlsOf(d)), []string{"erase", "restore"}) || d["_fields"] == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/tickets/"+id, "", nil); w.Code != 404 {
		t.Errorf("plain JSON: %d, want 404", w.Code)
	}
	for _, path := range []string{"/tickets/" + someID, "/tickets/not-an-id"} {
		if w := call(h, "GET", path, "", asHyper); w.Code != 404 || codeOf(t, w) != model.CodeNotFound {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	// the difference is deliberate, with the parameter too: plain JSON does not find a deleted record, hypermedia shows it
	for _, q := range []string{"", "?include_deleted=true"} {
		p, hy := call(h, "GET", "/tickets/"+id+q, "", nil), call(h, "GET", "/tickets/"+id+q, "", asHyper)
		if p.Code != 404 || codeOf(t, p) != model.CodeNotFound || hy.Code != 200 || doc(t, hy)["deleted_at"] == nil {
			t.Errorf("%q: plain JSON %d, hypermedia %d, want 404 and 200", q, p.Code, hy.Code)
		}
	}
	// the control of that document brings it back, and the same address answers the live record
	hdr := map[string]string{"Accept": mediaHyper}
	c := controlsOf(d)["restore"]
	for k, v := range c["headers"].(map[string]any) {
		hdr[k] = v.(string)
	}
	if w := call(h, "POST", c["href"].(string), "", hdr); w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if back := doc(t, call(h, "GET", "/tickets/"+id, "", asHyper)); back["deleted_at"] != nil || controlsOf(back)["patch"] == nil {
		t.Errorf("after restore: %v", back)
	}
}

func TestHyperOmitsRefusedControls(t *testing.T) {
	t.Parallel()
	rs := policyApp(func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Op == model.OpGet || req.Op == model.OpList {
			return model.Allow(), nil
		}
		return model.Deny(), nil
	})
	s := testdb.NewStore(t, rs...)
	rec := model.NewRecord(model.Record{"title": "a"}, model.Stamp{})
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("note", rec) }); err != nil {
		t.Fatal(err)
	}
	h, err := Handler(rs, s)
	if err != nil {
		t.Fatal(err)
	}
	check := func(path string, want ...string) {
		t.Helper()
		w := call(h, "GET", path, "", asHyper)
		if got := controlNames(controlsOf(doc(t, w))); w.Code != 200 || !slices.Equal(got, want) {
			t.Errorf("%s: controls %v, want %v: %d %s", path, got, want, w.Code, w.Body)
		}
	}
	path := "/notes/" + rec["id"].(string)
	check("/notes", "search")
	check(path)
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Update("note", model.StampDelete(rec, model.Stamp{})) }); err != nil {
		t.Fatal(err)
	}
	check(path)
}
