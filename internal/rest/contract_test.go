// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// docs/stability.md section 3 and 4 promise these by literal. The strings are written here by hand, not taken from the constants of
// the code, so a rename of a code, a status, an operationId or a member cannot hide behind itself.

// contending is a Store whose writes lose every serialization race.
type contending struct{ model.Store }

func (contending) Do(context.Context, func(model.Tx) error) error { return model.ErrContention }

func TestTheProblemCodesHaveTheirStatuses(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{model.ErrPreconditionFailed, 412, "precondition_failed"}, {errKeyReused, 422, "key_reused"}, {errKeptLater, 503, "outcome_unknown"},
		{model.ErrContention, 409, "contention"}, {model.ErrOutcomeUnknown, 503, "outcome_unknown"}, {model.ErrForbidden, 403, "forbidden"},
		{model.ErrNotFound, 404, "not_found"}, {&engine.Refused{Msg: "no"}, 422, "hook_refused"}, {&engine.Invalid{Msg: "no"}, 400, "invalid_record"},
	} {
		if status, code, _, known := problemFor(c.err); !known || status != c.status || code != c.code {
			t.Errorf("%v: %d %q, want %d %q", c.err, status, code, c.status, c.code)
		}
	}
	for status, code := range map[int]string{401: "unauthorized", 400: "invalid_header", 405: "method_not_allowed", 500: "internal_error"} {
		w := httptest.NewRecorder()
		Authentication(w, status, "x")
		if got := codeOf(t, w); w.Code != status || got != code {
			t.Errorf("the authentication answers %d with %q, want %q", w.Code, got, code)
		}
	}
	h := mustHandler(t, memstore.New(order)) // no versioned wrapper: it would add the If-Match
	id := create(t, h, `{"number":"A"}`)
	for _, c := range []struct {
		what   string
		w      *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"a write with no If-Match", do(h, "PUT", "/orders/"+id, `{"number":"B"}`), 428, "precondition_required"},
		{"a method the path does not take", do(h, "PUT", "/orders", `{}`), 405, "method_not_allowed"},
		{"a refusal of a rule", do(policyServer(t, noDelete), "GET", "/tags", ""), 403, "forbidden"},
		{"writes that kept clashing", do(mustHandler(t, contending{memstore.New(order)}), "POST", "/orders", `{"number":"A"}`), 409, "contention"},
	} {
		var p struct {
			Status int
			Code   string
		}
		unmarshal(t, c.w.Body.Bytes(), &p)
		if c.w.Code != c.status || p.Status != c.status || p.Code != c.code {
			t.Errorf("%s: %d %s, want %d %q", c.what, c.w.Code, c.w.Body, c.status, c.code)
		}
	}
}

func mustHandler(t *testing.T, s model.Store) http.Handler {
	t.Helper()
	h, err := Handler([]model.Resource{order}, s)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// the wire of one resource: the Allow set of each path, the Location of a created record, and the plain tag.
func TestTheHeadersOfTheResourceRoutes(t *testing.T) {
	h := newServer(t)
	for path, want := range map[string]string{"/orders": "GET, HEAD, POST", "/orders/" + someID: "DELETE, GET, HEAD, PATCH, PUT", "/orders/" + someID + "/restore": "POST"} {
		w := do(h, "OPTIONS", path, "")
		got := strings.Split(w.Header().Get("Allow"), ", ")
		slices.Sort(got)
		if w.Code != 405 || strings.Join(got, ", ") != want {
			t.Errorf("OPTIONS %s: %d Allow %q, want the set %q", path, w.Code, w.Header().Get("Allow"), want)
		}
	}
	w := do(h, "POST", "/orders", `{"number":"A"}`)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	if w.Code != 201 || w.Header().Get("Location") != "/orders/"+rec["id"].(string) || w.Header().Get("ETag") != `"1"` {
		t.Errorf("create: %d Location %q ETag %q", w.Code, w.Header().Get("Location"), w.Header().Get("ETag"))
	}
}

// OpenAPI: the operationIds and the schema names of one resource, as a generator reads them.
func TestTheOpenAPINamesOfOneResource(t *testing.T) {
	raw, err := OpenAPI([]model.Resource{order})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		OpenAPI    string
		Paths      map[string]map[string]json.RawMessage
		Components struct{ Schemas map[string]json.RawMessage }
	}
	unmarshal(t, raw, &d)
	var ids []string
	for path, ops := range d.Paths {
		for method, raw := range ops {
			var o struct {
				OperationID string `json:"operationId"`
			}
			if json.Unmarshal(raw, &o) == nil && o.OperationID != "" { // "parameters" is a list
				ids = append(ids, method+" "+path+" "+o.OperationID)
			}
		}
	}
	slices.Sort(ids)
	const want = "delete /orders/{id} delete_order|get / entry|get /orders list_orders|get /orders/{id} get_order|patch /orders/{id} patch_order|post /batch batch|post /orders create_order|post /orders/{id}/restore restore_order|put /orders/{id} update_order"
	if got := strings.Join(ids, "|"); got != want {
		t.Errorf("the operations:\n%s\nwant\n%s", got, want)
	}
	var names []string
	for n := range d.Components.Schemas {
		names = append(names, n)
	}
	slices.Sort(names)
	if got := strings.Join(names, " "); got != "order order_create order_patch problem z0_document" || !strings.HasPrefix(d.OpenAPI, "3.1") {
		t.Errorf("OpenAPI %s, the schemas: %s", d.OpenAPI, got)
	}
}

// z0 Hypermedia: the members of a document and of a control, and the link relations, spelt by hand (hypermedia.md section 2 and 3).
func TestTheDocumentGrammarOfZ0Hypermedia(t *testing.T) {
	h := ticketServer(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	keys := func(m map[string]any) string {
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		slices.Sort(ks)
		return strings.Join(ks, " ")
	}
	get := func(path string) map[string]any {
		return doc(t, call(h, "GET", path, "", map[string]string{"Accept": mediaHyper}))
	}
	if ct := call(h, "GET", "/", "", map[string]string{"Accept": "application/vnd.z0+json"}).Header().Get("Content-Type"); ct != "application/vnd.z0+json" {
		t.Errorf("the media type of a document: %q", ct)
	}
	entry, record, list := get("/"), get("/tickets/"+id), get("/tickets")
	if got := keys(entry); got != "_controls _links" {
		t.Errorf("the entry has the members %q", got)
	}
	if got := keys(record["_links"].(map[string]any)); got != "collection self" {
		t.Errorf("the links of a record: %q", got)
	}
	if got := keys(entry["_links"].(map[string]any)); got != "item self" {
		t.Errorf("the links of the entry: %q", got)
	}
	for _, d := range []map[string]any{record, list} {
		for _, k := range []string{"_controls", "_links"} {
			if d[k] == nil {
				t.Errorf("a document has no %s: %v", k, keys(d))
			}
		}
	}
	if record["_fields"] == nil || list["_items"] == nil {
		t.Errorf("a record has _fields, a list has _items: %s, %s", keys(record), keys(list))
	}
	for _, d := range []map[string]any{entry, record, list} {
		for name, c := range d["_controls"].(map[string]any) {
			for member := range c.(map[string]any) {
				if !slices.Contains([]string{"method", "href", "type", "headers", "fields"}, member) {
					t.Errorf("the control %s has the member %q", name, member)
				}
			}
		}
	}
	if got := keys(record["_controls"].(map[string]any)); got != "delete patch update" {
		t.Errorf("the controls of a live record: %q", got)
	}
	if got := keys(list["_controls"].(map[string]any)); got != "create search" {
		t.Errorf("the controls of a list: %q", got)
	}
	if got := keys(entry["_controls"].(map[string]any)); got != "batch" {
		t.Errorf("the controls of the entry: %q", got)
	}
}

// The codes that TestTheProblemCodesHaveTheirStatuses does not reach, each answered over HTTP: the status and the code spelt by hand.
// invalid_host and invalid_origin are pinned in the root package (TestRebinding, TestACrossOriginWriteOfABrowserIsRefusedAndAnyOtherClientIsNot),
// referenced and unknown_reference by TestTheReferenceRulesAnswerAsTheyShould.
func TestTheRemainingProblemCodesHaveTheirStatuses(t *testing.T) {
	h := productServer(t)
	const product = `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"S9"}`
	do(h, "POST", "/products", product)
	huge := strings.Repeat("x", maxBody+1)
	for _, c := range []struct {
		what   string
		w      *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"an unknown path", do(h, "GET", "/nope", ""), 404, "no_such_path"},
		{"an unknown query parameter", do(h, "GET", "/products?prise=1", ""), 400, "invalid_query"},
		{"a body that is not JSON", withType(h, "POST", "/products", `{}`, "text/plain"), 415, "unsupported_media"},
		{"a body over the limit", withType(h, "POST", "/products", `{"name":"`+huge+`"}`, "application/json"), 413, "body_too_large"},
		{"an Accept the entry cannot answer", send(h, "GET", "/", "", "Accept", "application/json"), 406, "not_acceptable"},
		{"a body that is not an object", do(h, "POST", "/products", `[1]`), 400, "invalid_body"},
		{"a record that fails its check", do(h, "POST", "/products", `{"name":"x"}`), 400, "invalid_record"},
		{"a batch that is not a batch", withType(h, "POST", "/batch", `{}`, "application/json"), 400, "invalid_batch"},
		{"a Unique value in use", do(h, "POST", "/products", product), 409, "unique_conflict"},
	} {
		var p struct {
			Status int
			Code   string
		}
		unmarshal(t, c.w.Body.Bytes(), &p)
		if c.w.Code != c.status || p.Status != c.status || p.Code != c.code {
			t.Errorf("%s: %d %.200s, want %d %q", c.what, c.w.Code, c.w.Body, c.status, c.code)
		}
	}
	w := send(h, "POST", "/batch", `{"operations":[{"resource":"products","op":"create","id":"x","body":{}}]}`, "", "")
	var p struct {
		Errors []struct{ Code string }
	}
	unmarshal(t, w.Body.Bytes(), &p)
	if w.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Code != "invalid_operation" {
		t.Errorf("an operation of a batch at fault: %d %s", w.Code, w.Body)
	}
}

// sinceSpy keeps the "since" that the handler asks LoadKey for.
type sinceSpy struct {
	model.Store
	since *time.Time
}

func (s sinceSpy) Do(ctx context.Context, fn func(model.Tx) error) error {
	return s.Store.Do(ctx, func(tx model.Tx) error { return fn(spyTx{tx, s.since}) })
}

type spyTx struct {
	model.Tx
	since *time.Time
}

func (t spyTx) LoadKey(actor, key string, since time.Time) (model.KeyRecord, bool, error) {
	*t.since = since
	return t.Tx.LoadKey(actor, key, since)
}

// docs/stability.md promises a retention of at least 24 hours: a key is looked up with a "since" a day back, so one kept 23 hours and
// 59 minutes ago replays and only an older one is forgotten.
func TestAnIdempotencyKeyIsKeptForAtLeastADay(t *testing.T) {
	var since time.Time
	h := mustHandler(t, sinceSpy{memstore.New(order), &since})
	keyed(h, "POST", "/orders", `{"number":"A"}`, "k-day")
	if age := time.Since(since); age < 24*time.Hour || age > 24*time.Hour+time.Minute {
		t.Errorf("a key is looked up %v back, want a day", age)
	}
}
