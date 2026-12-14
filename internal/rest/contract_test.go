// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// docs/stability.md section 3 and 4 promise these by literal. The strings are written here by hand, not taken from the constants of
// the code, so a rename of a code, a status, an operationId or a member cannot hide behind itself.

// contending is a Store whose writes lose every serialization race.
type contending struct{ model.Store }

func (contending) Do(context.Context, func(model.Tx) error) error { return model.ErrContention }

// timingOut is a Store whose reads are cancelled by the database at its statement timeout.
type timingOut struct{ model.Store }

func (timingOut) View(context.Context, func(model.Tx) error) error {
	return fmt.Errorf("%w: canceling statement due to statement timeout", model.ErrTimeout)
}

// A read the database cancelled at its timeout is 503 timeout with a Retry-After of 30 s (it would time out again at once), never the
// 500 of an unknown error.
func TestAReadThatTimedOutAnswers503Timeout(t *testing.T) {
	t.Parallel()
	h := mustHandler(t, timingOut{testdb.NewStore(t, order)})
	for _, path := range []string{"/orders", "/orders/" + someID} {
		w := do(h, "GET", path, "")
		var p struct {
			Status int
			Code   string
		}
		unmarshal(t, w.Body.Bytes(), &p)
		if w.Code != 503 || p.Status != 503 || p.Code != "timeout" || w.Header().Get("Retry-After") != "30" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/problem+json") {
			t.Errorf("GET %s: %d %s %v, want 503 timeout with Retry-After", path, w.Code, w.Body, w.Header())
		}
		if strings.Contains(w.Body.String(), "statement") {
			t.Errorf("GET %s tells the client of the statement: %s", path, w.Body)
		}
	}
}

// writeTimingOut is a Store whose write ran out the retry budget in its first try (ErrTimeout and ErrContention, as Run gives it).
type writeTimingOut struct{ model.Store }

func (writeTimingOut) Do(context.Context, func(model.Tx) error) error {
	return fmt.Errorf("%w: %w", model.ErrTimeout, model.ErrContention)
}

// W5-RC F1: a write whose first try outlasted the budget is 503 timeout with the Retry-After of a read, never a 409 or a 500, and it is logged.
func TestAWriteThatTimedOutAnswers503TimeoutWithARetryAfter(t *testing.T) {
	t.Parallel()
	h := mustHandler(t, writeTimingOut{testdb.NewStore(t, order)})
	w := do(h, "POST", "/orders", `{"number":"A"}`)
	var p struct {
		Status int
		Code   string
	}
	unmarshal(t, w.Body.Bytes(), &p)
	if w.Code != 503 || p.Code != "timeout" || w.Header().Get("Retry-After") != "30" {
		t.Errorf("POST /orders: %d %s %v, want 503 timeout with Retry-After 30", w.Code, w.Body, w.Header())
	}
}

func TestTheProblemCodesHaveTheirStatuses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{model.ErrPreconditionFailed, 412, "precondition_failed"}, {errKeyReused, 422, "key_reused"}, {errKeptLater, 503, "outcome_unknown"},
		{model.ErrContention, 409, "contention"}, {fmt.Errorf("%w: %w", model.ErrTimeout, model.ErrContention), 503, "timeout"}, {model.ErrOutcomeUnknown, 503, "outcome_unknown"}, {model.ErrForbidden, 403, "forbidden"},
		{model.ErrNotFound, 404, "not_found"}, {&engine.HookRefusal{Msg: "no"}, 422, "hook_refused"}, {&engine.Invalid{Msg: "no"}, 400, "invalid_record"},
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
	h := mustHandler(t, testdb.NewStore(t, order)) // no versioned wrapper: it would add the If-Match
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
		{"writes that kept clashing", do(mustHandler(t, contending{testdb.NewStore(t, order)}), "POST", "/orders", `{"number":"A"}`), 409, "contention"},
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
	t.Parallel()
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
	t.Parallel()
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
	const want = "delete /orders/{id} delete_order|get / entry|get /orders list_orders|get /orders/{id} get_order|patch /orders/{id} patch_order|post /batch batch|post /orders create_order|post /orders/{id}/erase erase_order|post /orders/{id}/restore restore_order|put /orders/{id} update_order"
	if got := strings.Join(ids, "|"); got != want {
		t.Errorf("the operations:\n%s\nwant\n%s", got, want)
	}
	var names []string
	for n := range d.Components.Schemas {
		names = append(names, n)
	}
	slices.Sort(names)
	if got := strings.Join(names, " "); got != "order order_create order_patch order_replace problem z0_document" || !strings.HasPrefix(d.OpenAPI, "3.1") {
		t.Errorf("OpenAPI %s, the schemas: %s", d.OpenAPI, got)
	}
}

// z0 Hypermedia: the members of a document and of a control, and the link relations, spelt by hand (hypermedia.md section 2 and 3).
func TestTheDocumentGrammarOfZ0Hypermedia(t *testing.T) {
	t.Parallel()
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
	// high_impact is the one member a control may add, only as true, only for a high-impact row (hypermedia.md section 6).
	hi := highTicketServer(t)
	hiRecord := doc(t, call(hi, "GET", "/tickets/"+createTicket(t, hi, `{"title":"abc"}`), "", map[string]string{"Accept": mediaHyper}))
	for name, c := range hiRecord["_controls"].(map[string]any) {
		v, has := c.(map[string]any)["high_impact"]
		if has != (name == "delete") || has && v != true {
			t.Errorf("the control %s: high_impact %v (present %v), want true on delete only", name, v, has)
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
	t.Parallel()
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
	t.Parallel()
	var since time.Time
	h := mustHandler(t, sinceSpy{testdb.NewStore(t, order), &since})
	keyed(h, "POST", "/orders", `{"number":"A"}`, "k-day")
	if age := time.Since(since); age < 24*time.Hour {
		t.Errorf("a key is looked up %v back, want at least a day", age)
	}
}

// The defaults of a list, which a client relies on without writing them: 50 records a page, at most 200 (more is refused, not cut), and
// created_at then id ascending.
func TestTheDefaultsOfAList(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for i := range 51 {
		create(t, h, fmt.Sprintf(`{"number":"N%d"}`, i))
	}
	var page struct {
		Items []model.Record
		Next  string
	}
	unmarshal(t, do(h, "GET", "/orders", "").Body.Bytes(), &page)
	if len(page.Items) != 50 || page.Next == "" {
		t.Fatalf("a list with no limit has %d records and next %q, want 50 and a next", len(page.Items), page.Next)
	}
	var prev time.Time
	prevID := ""
	for _, it := range page.Items {
		at, err := time.Parse(time.RFC3339Nano, it["created_at"].(string))
		id := it["id"].(string)
		if err != nil || at.Before(prev) || at.Equal(prev) && id < prevID {
			t.Fatalf("the order is not created_at then id ascending at %v %s after %v %s: %v", at, id, prev, prevID, err)
		}
		prev, prevID = at, id
	}
	if w := do(h, "GET", "/orders?limit=200", ""); w.Code != 200 {
		t.Errorf("limit=200: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/orders?limit=201", ""); w.Code != 400 || codeOf(t, w) != "invalid_query" {
		t.Errorf("limit=201: %d %s", w.Code, w.Body)
	}
}

// What a write means on the wire, spelt by hand (docs/stability.md section 3): PATCH is RFC 7396 (null clears), PUT replaces (an optional
// field left out is cleared, a Default is applied again), an id is a lower-case UUID v4 that a client may choose on create, a time is
// RFC 3339 in UTC with 0 to 6 fraction digits, and a batch answers 200 with results of op, status and record.
func TestTheMeaningOfAWriteOnTheWire(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	id4 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	rfc := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,6})?Z$`)
	mine := "0f4db817-0715-4036-b7a8-f5335d0a73f4"
	w := call(h, "POST", "/tickets", `{"id":"`+mine+`","title":"abc","status":"closed","priority":5,"reporter":"a@example.com","points":2}`, nil)
	var rec map[string]any
	unmarshal(t, w.Body.Bytes(), &rec)
	if w.Code != 201 || rec["id"] != mine || !id4.MatchString(rec["id"].(string)) || !rfc.MatchString(rec["created_at"].(string)) || !rfc.MatchString(rec["updated_at"].(string)) {
		t.Fatalf("a create with the id of the client: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/tickets", `{"title":"abc"}`, nil); w.Code != 201 || !id4.MatchString(strings.Trim(strings.Split(w.Header().Get("Location"), "/")[2], " ")) {
		t.Errorf("a create with no id: %d %s %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	path := "/tickets/" + mine
	w = call(h, "PATCH", path, `{"reporter":null,"points":3}`, map[string]string{"If-Match": `"1"`})
	rec = nil
	unmarshal(t, w.Body.Bytes(), &rec)
	if w.Code != 200 || rec["reporter"] != nil || rec["points"] != 3.0 || rec["title"] != "abc" || rec["status"] != "closed" || rec["priority"] != 5.0 {
		t.Errorf("a patch clears with null and keeps the rest: %d %s", w.Code, w.Body)
	}
	w = call(h, "PUT", path, `{"title":"abcd"}`, map[string]string{"If-Match": `"2"`})
	rec = nil
	unmarshal(t, w.Body.Bytes(), &rec)
	if w.Code != 200 || rec["title"] != "abcd" || rec["status"] != "open" || rec["priority"] != 3.0 || rec["points"] != nil || rec["reporter"] != nil {
		t.Errorf("a put replaces: the Defaults come back and the optional fields are cleared: %d %s", w.Code, w.Body)
	}
	w = call(h, "POST", "/batch", `{"operations":[{"resource":"tickets","op":"create","body":{"title":"abc"}}]}`, nil)
	var b struct {
		Results []struct {
			Op     string
			Status int
			Record model.Record
		}
	}
	unmarshal(t, w.Body.Bytes(), &b)
	if w.Code != 200 || len(b.Results) != 1 || b.Results[0].Op != "create" || b.Results[0].Status != 201 || b.Results[0].Record["title"] != "abc" {
		t.Errorf("a batch: %d %s", w.Code, w.Body)
	}
}
