package z0

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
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
	var rec Record
	unmarshal(t, w.Body.Bytes(), &rec)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return rec["id"].(string)
}

func TestARecordInHypermedia(t *testing.T) {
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
	if links := d["_links"].(map[string]any); links["self"] != nil || links["collection"] == nil {
		t.Errorf("a deleted record has no self: %v", links)
	}
	if !reflect.DeepEqual(controlNames(restore), []string{"restore"}) || d["_fields"] == nil {
		t.Fatalf("a deleted record offers restore only, and keeps its fields: %s", w.Body)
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
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	body := `{"title":"abcd"}`
	for tag, want := range map[string]int{`"1.z0"`: 200, `"2"`: 200, `"2.z0"`: 412, `"1"`: 412, `"1.zz"`: 412, `"x.z0"`: 412} {
		if w := call(h, "PUT", "/tickets/"+id, body, map[string]string{"If-Match": tag}); w.Code != want {
			t.Errorf("If-Match %s: %d, want %d: %s", tag, w.Code, want, w.Body)
		}
	}
}

func TestAReplayIsMadeInTheRepresentationAsked(t *testing.T) {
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
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func TestTheHrefsFollowWhereTheServiceIs(t *testing.T) {
	mk := func(opts ...Option) http.Handler {
		h, err := Handler([]Resource{ticket}, NewMemoryStore(ticket), opts...)
		if err != nil {
			t.Fatal(err)
		}
		return h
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
		var rec Record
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
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	for state, d := range map[State]map[string]any{
		StateLive:    doc(t, call(h, "GET", "/tickets/"+id, "", asHyper)),
		StateDeleted: doc(t, call(h, "DELETE", "/tickets/"+id, "", asHyper)),
	} {
		got := controlsOf(d)
		var want []string
		for _, op := range operations(ticket) {
			if op.On == OnRecord && op.Writes && (op.Needs == state || op.Needs == StateAny) {
				want = append(want, op.Name)
				c := got[op.Name]
				if c["method"] != op.Method || c["href"] != "/tickets/"+id+strings.TrimPrefix(op.Path, "/{id}") ||
					(c["headers"] != nil) != op.Version || (c["type"] != nil) != (op.Body != BodyNone) {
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
	h := ticketServer(t)
	w := call(h, "POST", "/tickets/batch", `{"operations":[{"op":"create","body":{"title":"abc"}}]}`, asHyper)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || len(w.Header().Values("ETag")) != 0 || !strings.Contains(w.Body.String(), `"results"`) {
		t.Errorf("%d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
}
