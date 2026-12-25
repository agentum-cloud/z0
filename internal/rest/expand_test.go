// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// listCounter counts the lists of each resource that a store is asked in a transaction: an expand reads one per edge.
type listCounter struct {
	model.Store
	lists map[string]*atomic.Int64
}

type countedTx struct {
	model.Tx
	lists map[string]*atomic.Int64
}

func (c *listCounter) View(ctx context.Context, fn func(model.Tx) error) error {
	return c.Store.View(ctx, func(tx model.Tx) error { return fn(countedTx{tx, c.lists}) })
}

func (c countedTx) List(resource string, q model.Query) ([]model.Record, error) {
	if n := c.lists[resource]; n != nil {
		n.Add(1)
	}
	return c.Tx.List(resource, q)
}

// expandApp is customers (rule: the team of the actor on a get, every team on a list) and orders (rule: everything, so that the
// scope of the source differs from the target's), each order naming a customer and optionally a billing customer; the rule of
// the customers counts its asks by operation.
type expandApp struct {
	h         http.Handler
	store     *listCounter
	getAsked  atomic.Int64
	listAsked atomic.Int64
	admin     http.Handler
}

func newExpandApp(t *testing.T, customerRule func(req model.Request) (model.Decision, error)) *expandApp {
	t.Helper()
	a := &expandApp{}
	rule := func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		switch req.Op {
		case model.OpGet:
			a.getAsked.Add(1)
		case model.OpList:
			a.listAsked.Add(1)
		}
		if req.Actor == "admin" || req.Op == model.OpList {
			return model.Allow(), nil
		}
		if customerRule != nil {
			return customerRule(req)
		}
		return model.Allow(model.CondEq("team", "a")), nil
	}
	customerR := model.Resource{Name: "customer", Plural: "customers", Policy: rule, Fields: []model.Field{
		{Name: "name", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "team", Type: model.String, MaxLength: 10, Filter: true},
	}}
	orderR := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 20, Optional: true},
		{Name: "customer_id", Type: model.Ref, Target: "customer"},
		{Name: "billing_id", Type: model.Ref, Target: "customer", Optional: true, Inverse: "billed"},
	}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	rs := []model.Resource{customerR, orderR}
	a.store = &listCounter{Store: testdb.NewStore(t, rs...), lists: map[string]*atomic.Int64{"customer": {}, "order": {}}}
	h, err := Handler(rs, a.store)
	if err != nil {
		t.Fatal(err)
	}
	a.h, a.admin = versioned(asActor(h, "alice")), versioned(asActor(h, "admin"))
	return a
}

func (a *expandApp) create(t *testing.T, resource, body string) string {
	t.Helper()
	w := do(a.admin, "POST", "/"+resource, body)
	if w.Code != 201 {
		t.Fatalf("create %s: %d %s", body, w.Code, w.Body)
	}
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	return rec["id"].(string)
}

func (a *expandApp) get(path string) *httptest.ResponseRecorder {
	return call(a.h, "GET", path, "", asHyper)
}

// seed makes a visible customer, a hidden one (team b), and orders naming them: o1 both edges visible, o2 a hidden customer.
func (a *expandApp) seed(t *testing.T) (c1, c2, o1, o2 string) {
	c1 = a.create(t, "customers", `{"name":"visible","team":"a"}`)
	c2 = a.create(t, "customers", `{"name":"hidden","team":"b"}`)
	o1 = a.create(t, "orders", fmt.Sprintf(`{"number":"o1","customer_id":%q,"billing_id":%q}`, c1, c1))
	o2 = a.create(t, "orders", fmt.Sprintf(`{"number":"o2","customer_id":%q}`, c2))
	return
}

// The rule of the target is asked once for each edge, as a get, never as a list: the scope of the target's get, not the source's
// (the rule of the orders allows all) and not the list scope (which allows every team), decides what is embedded.
func TestExpandAsksTheTargetsGetScopeOncePerEdge(t *testing.T) {
	t.Parallel()
	a := newExpandApp(t, nil)
	c1, c2, o1, o2 := a.seed(t)
	a.getAsked.Store(0)
	a.listAsked.Store(0)

	d := doc(t, a.get("/orders?expand=customer,billing"))
	if g, l := a.getAsked.Load(), a.listAsked.Load(); g != 2 || l != 0 {
		t.Errorf("the customer rule was asked %d gets and %d lists for two edges, want 2 and 0", g, l)
	}
	for _, it := range d["_items"].([]any) {
		item := it.(map[string]any)
		emb, _ := item["_embedded"].(map[string]any)
		switch item["id"] {
		case o1:
			cust, _ := emb["customer"].(map[string]any)
			if cust["id"] != c1 || emb["billing"] == nil || cust["_links"] == nil || cust["_embedded"] != nil {
				t.Errorf("o1: %v", emb)
			}
		case o2:
			if emb != nil || item["customer_id"] != c2 || hrefOf(item, "customer") != "/customers/"+c2 {
				t.Errorf("an order whose customer is another team's: _embedded %v, link %q (the link stays, nothing is embedded)", emb, hrefOf(item, "customer"))
			}
		}
	}

	a.getAsked.Store(0)
	if w := a.get("/orders/" + o1 + "?expand=customer"); w.Code != 200 || a.getAsked.Load() != 1 {
		t.Errorf("one order: %d, the rule asked %d times, want 200 and 1", w.Code, a.getAsked.Load())
	}
	w := a.get("/orders/" + o2 + "?expand=customer")
	if d := doc(t, w); w.Code != 200 || d["_embedded"] != nil || hrefOf(d, "customer") != "/customers/"+c2 {
		t.Errorf("one order of a hidden customer: %d %s", w.Code, w.Body)
	}
}

// One read per edge for the page, however many orders it has and however many name one customer.
func TestExpandReadsOnePerEdge(t *testing.T) {
	t.Parallel()
	a := newExpandApp(t, nil)
	shared := a.create(t, "customers", `{"name":"shared","team":"a"}`)
	for i := range 30 { // thirty customers, and one that every order bills
		c := a.create(t, "customers", fmt.Sprintf(`{"name":"c%d","team":"a"}`, i))
		a.create(t, "orders", fmt.Sprintf(`{"number":"o%d","customer_id":%q,"billing_id":%q}`, i, c, shared))
	}
	for _, n := range a.store.lists {
		n.Store(0)
	}
	w := a.get("/orders?expand=customer,billing&limit=30")
	if emb := strings.Count(w.Body.String(), `"_embedded"`); w.Code != 200 || emb != 30 {
		t.Fatalf("%d, %d records embed a target, want 30", w.Code, emb)
	}
	if o, c := a.store.lists["order"].Load(), a.store.lists["customer"].Load(); o != 1 || c != 2 {
		t.Errorf("the page took %d lists of orders and %d of customers, want 1 and 2 (one for each edge)", o, c)
	}
}

func TestExpandIsRefusedBeforeAnyRead(t *testing.T) {
	t.Parallel()
	a := newExpandApp(t, nil)
	_, _, o1, _ := a.seed(t)
	a.getAsked.Store(0)
	for query, want := range map[string]string{
		"expand=nope":              "not a to-one edge",
		"expand=customer_id":       "not a to-one edge",
		"expand=orders":            "not a to-one edge", // the link back is no edge of this resource
		"expand=customer.team":     "not a to-one edge", // one hop only
		"expand=customer,customer": "twice",
		"expand=":                  "one to 4 edges",
		"expand=customer,billing,customer,billing,a": "one to 4 edges",
		"expand=customer&expand=billing":             "2 times",
	} {
		for _, path := range []string{"/orders?" + query, "/orders/" + o1 + "?" + query} {
			w := a.get(path)
			if w.Code != 400 || code(t, w.Body.Bytes()) != codeInvalidQuery || !strings.Contains(w.Body.String(), want) {
				t.Errorf("GET %s: %d %s, want 400 invalid_query naming %q", path, w.Code, w.Body, want)
			}
		}
	}
	// the plain JSON has no _embedded: it is refused, never ignored
	for _, accept := range []map[string]string{nil, {"Accept": "application/json"}, {"Accept": "*/*"}} {
		for _, path := range []string{"/orders?expand=customer", "/orders/" + o1 + "?expand=customer"} {
			w := call(a.h, "GET", path, "", accept)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "expand needs application/vnd.z0+json") {
				t.Errorf("GET %s with %v: %d %s", path, accept, w.Code, w.Body)
			}
		}
	}
	if n := a.getAsked.Load(); n != 0 {
		t.Errorf("a refused request asked the target's rule %d times", n)
	}
}

// A source record the actor cannot get is answered as without expand, and no rule of a target is asked.
func TestExpandOfASourceTheActorCannotGet(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }},
		{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer"}}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Actor == "admin" {
				return model.Allow(), nil
			}
			return model.Deny(), nil
		}},
	}
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	admin := versioned(asActor(h, "admin"))
	w := do(admin, "POST", "/customers", `{"name":"x"}`)
	var c model.Record
	unmarshal(t, w.Body.Bytes(), &c)
	w = do(admin, "POST", "/orders", fmt.Sprintf(`{"customer_id":%q}`, c["id"]))
	var o model.Record
	unmarshal(t, w.Body.Bytes(), &o)
	alice := asActor(h, "alice")
	with, without := call(alice, "GET", "/orders/"+o["id"].(string)+"?expand=customer", "", asHyper), call(alice, "GET", "/orders/"+o["id"].(string), "", asHyper)
	if with.Code != 403 || without.Code != 403 || with.Body.String() != without.Body.String() {
		t.Errorf("with expand %d %s, without %d %s", with.Code, with.Body, without.Code, without.Body)
	}
}

// A rule of the target that errors leaves the target out, the read answers 200, and the error is logged, never shown.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestExpandARuleThatFailsLeavesTheTargetOut(t *testing.T) {
	for name, rule := range map[string]func(model.Request) (model.Decision, error){
		"error": func(model.Request) (model.Decision, error) { return model.Decision{}, errors.New("secret reason") },
		"deny":  func(model.Request) (model.Decision, error) { return model.Deny(), nil },
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			defer slog.SetDefault(old)
			a := newExpandApp(t, rule)
			_, _, o1, _ := a.seed(t)
			for _, path := range []string{"/orders?expand=customer", "/orders/" + o1 + "?expand=customer"} {
				w := a.get(path)
				if w.Code != 200 || strings.Contains(w.Body.String(), "_embedded") || strings.Contains(w.Body.String(), "secret") {
					t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
				}
			}
			if logged := strings.Contains(buf.String(), "level=ERROR"); logged != (name != "deny") || strings.Contains(buf.String(), "level=ERROR") && !strings.Contains(buf.String(), "secret") {
				t.Errorf("name %s: logged %v: %q", name, logged, buf.String())
			}
		})
	}
}

// A target resource with no rule while a policy exists is closed; with no policy anywhere a live target is embedded.
func TestExpandAClosedTargetAndNoPolicy(t *testing.T) {
	t.Parallel()
	allow := func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	for _, policy := range []bool{true, false} {
		customerR := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}}
		orderR := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer"}}}
		store := testdb.NewStore(t, customerR, orderR)
		seed := []model.Resource{customerR, orderR}
		seed[0].Policy, seed[1].Policy = allow, allow // the records are made with a rule that allows, then read by the app being tested
		hs, err := Handler(seed, store)
		if err != nil {
			t.Fatal(err)
		}
		var c model.Record
		unmarshal(t, do(hs, "POST", "/customers", `{"name":"x"}`).Body.Bytes(), &c)
		if w := do(hs, "POST", "/orders", fmt.Sprintf(`{"customer_id":%q}`, c["id"])); w.Code != 201 {
			t.Fatal(w.Body)
		}
		app := []model.Resource{customerR, orderR}
		if policy {
			app[1].Policy, app[0].Policy = allow, model.Closed // the orders have a rule, the customers none: closed
		}
		h, err := Handler(app, store)
		if err != nil {
			t.Fatal(err)
		}
		w := call(h, "GET", "/orders?expand=customer", "", asHyper)
		embedded := strings.Contains(w.Body.String(), `"_embedded"`)
		if w.Code != 200 || embedded == policy {
			t.Errorf("policy %v: %d embedded %v: %s", policy, w.Code, embedded, w.Body)
		}
	}
}

// A request names at most 4 edges.
func TestExpandNamesAtMostFourEdges(t *testing.T) {
	t.Parallel()
	var fields []model.Field
	var names []string
	for i := range 5 {
		fields = append(fields, model.Field{Name: fmt.Sprintf("e%d_id", i), Type: model.Ref, Target: "customer", Optional: true, Inverse: fmt.Sprintf("back%d", i)})
		names = append(names, fmt.Sprintf("e%d", i))
	}
	rs := []model.Resource{customer, {Name: "wide", Plural: "wides", Fields: fields}}
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 5; n++ {
		w := call(h, "GET", "/wides?expand="+strings.Join(names[:n], ","), "", asHyper)
		if want := map[bool]int{true: 400, false: 200}[n > model.MaxExpand]; w.Code != want {
			t.Errorf("%d edges: %d %s, want %d", n, w.Code, w.Body, want)
		}
	}
}

// The search control lists expand with the names of the edges of the resource, and a resource with no edge has none.
func TestExpandIsAdvertised(t *testing.T) {
	t.Parallel()
	h := edgeServer(t)
	fields := func(path string) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, f := range controlsOf(doc(t, call(h, "GET", path, "", asHyper)))["search"]["fields"].([]any) {
			out[f.(map[string]any)["name"].(string)] = f.(map[string]any)
		}
		return out
	}
	e := fields("/purchases")["expand"]
	if e == nil || !slices.Equal(anyStrings(e["options"]), []string{"customer"}) || e["list"] != true || e["maxItems"] != float64(model.MaxExpand) {
		t.Errorf("the search control of purchases: %v", e)
	}
	if fields("/customers")["expand"] != nil {
		t.Errorf("customers have no edge, yet the search control offers expand")
	}
	// a record that has an edge answers a GET with expand as a list does
	c := newCustomer(t, h)
	var p model.Record
	unmarshal(t, call(h, "POST", "/purchases", `{"customer_id":"`+c+`"}`, nil).Body.Bytes(), &p)
	d := doc(t, call(h, "GET", "/purchases/"+p["id"].(string)+"?expand=customer", "", asHyper))
	if emb, _ := d["_embedded"].(map[string]any)["customer"].(map[string]any); emb["id"] != c || hrefOf(emb, "self") != "/customers/"+c {
		t.Errorf("the embedded customer: %v", d["_embedded"])
	}
	if w := call(h, "GET", "/customers/"+c+"?expand=customer", "", asHyper); w.Code != 400 {
		t.Errorf("a resource with no edge takes no expand: %d", w.Code)
	}
}

func anyStrings(v any) (out []string) {
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// cutTx is a Tx whose lists stop at the record that takes the sum over model.PageBytes, as PostgreSQL's do, and add up the bytes of
// the records of each resource it gave.
type cutTx struct {
	model.Tx
	bytes map[string]*atomic.Int64
}

func (c cutTx) List(resource string, q model.Query) ([]model.Record, error) {
	recs, err := c.Tx.List(resource, q)
	size := 0
	for i, rec := range recs {
		if size += model.RecordSize(rec); size > model.PageBytes && i > 0 {
			recs = recs[:i+1]
			break
		}
	}
	for _, rec := range recs {
		c.bytes[resource].Add(int64(model.RecordSize(rec)))
	}
	return recs, err
}

type cutStore struct {
	model.Store
	bytes map[string]*atomic.Int64
}

func (s cutStore) View(ctx context.Context, fn func(model.Tx) error) error {
	return s.Store.View(ctx, func(tx model.Tx) error { return fn(cutTx{tx, s.bytes}) })
}

// A page of large targets reads about one page of them, not all: the store cuts the read of the targets at 8 MiB, the page ends
// before the first record whose target was not read, and the walk of the pages still returns every record once, in order.
func TestExpandReadsAtMostAboutTwoPagesOfTargets(t *testing.T) {
	t.Parallel()
	big := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "bio", Type: model.Text, Optional: true}}}
	rs := []model.Resource{big, purchase}
	rs[1].Fields = []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer"}, {Name: "note", Type: model.String, MaxLength: 10, Optional: true}}
	mem := testdb.NewStore(t, rs...)
	const n = 24
	for _, sort := range []string{"created_at", "-created_at"} {
		bytes := map[string]*atomic.Int64{"customer": {}, "purchase": {}}
		h, err := Handler(rs, cutStore{mem, bytes})
		if err != nil {
			t.Fatal(err)
		}
		if sort == "created_at" {
			for i := range n {
				w := do(h, "POST", "/customers", fmt.Sprintf(`{"bio":%q}`, strings.Repeat("x", 900_000)))
				var c model.Record
				unmarshal(t, w.Body.Bytes(), &c)
				if w := do(h, "POST", "/purchases", fmt.Sprintf(`{"customer_id":%q,"note":"p%d"}`, c["id"], i)); w.Code != 201 {
					t.Fatal(w.Body)
				}
			}
		}
		ids := func(path string) (out []string, next string, sent int) {
			w := call(h, "GET", path, "", asHyper)
			d := doc(t, w)
			for _, it := range d["_items"].([]any) {
				item := it.(map[string]any)
				out = append(out, item["id"].(string))
				if item["_embedded"] == nil {
					t.Errorf("a record of %s has no target", path)
				}
			}
			return out, hrefOf(d, "next"), w.Body.Len()
		}
		want, _, _ := func() (a []string, b string, c int) {
			w := call(h, "GET", "/purchases?limit=200&sort="+sort, "", asHyper)
			for _, it := range doc(t, w)["_items"].([]any) {
				a = append(a, it.(map[string]any)["id"].(string))
			}
			return
		}()
		var walked []string
		path := "/purchases?limit=200&expand=customer&sort=" + sort
		for pages := 0; path != ""; pages++ {
			bytes["customer"].Store(0)
			page, next, _ := ids(path)
			if got := bytes["customer"].Load(); got > 2*model.PageBytes+2_000_000 {
				t.Errorf("sort %s: a page read %d bytes of targets, want about %d at most", sort, got, 2*model.PageBytes)
			}
			if len(page) == 0 || pages > n {
				t.Fatalf("sort %s: a page of %d records after %d pages", sort, len(page), pages)
			}
			walked = append(walked, page...)
			path = next
		}
		if !slices.Equal(walked, want) {
			t.Errorf("sort %s: the walk returns %d records, want the %d of the list without expand, in order", sort, len(walked), len(want))
		}
	}
}
