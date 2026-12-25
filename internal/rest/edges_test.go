// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var (
	customer = model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}}
	purchase = model.Resource{Name: "purchase", Plural: "purchases", Fields: []model.Field{
		{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true},
		{Name: "note", Type: model.String, Optional: true},
	}}
	edgeSet = []model.Resource{customer, purchase}
)

func edgeServer(t *testing.T, opts ...Option) http.Handler {
	t.Helper()
	h, err := Handler(edgeSet, testdb.NewStore(t, edgeSet...), opts...)
	if err != nil {
		t.Fatal(err)
	}
	return versioned(h)
}

func newCustomer(t *testing.T, h http.Handler) string {
	t.Helper()
	w := call(h, "POST", "/customers", `{"name":"Ada"}`, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create customer: %d %s", w.Code, w.Body)
	}
	var rec map[string]any
	unmarshal(t, w.Body.Bytes(), &rec)
	return rec["id"].(string)
}

func hrefOf(d map[string]any, rel string) string {
	l, _ := d["_links"].(map[string]any)[rel].(map[string]any)
	s, _ := l["href"].(string)
	return s
}

func TestAnEdgeIsALinkBothWays(t *testing.T) {
	t.Parallel()
	h := edgeServer(t, WithBasePath("/api"))
	c := newCustomer(t, h)
	w := call(h, "POST", "/purchases", `{"customer_id":"`+c+`"}`, asHyper)
	d := doc(t, w)
	if got := hrefOf(d, "customer"); got != "/api/customers/"+c {
		t.Errorf("_links.customer = %q", got)
	}
	var ref map[string]any
	for _, f := range d["_fields"].([]any) {
		if f := f.(map[string]any); f["name"] == "customer_id" {
			ref = f
		}
	}
	opts, _ := ref["options"].(map[string]any)
	if ref["type"] != "ref" || ref["required"] != true || opts["href"] != "/api/customers" || opts["value"] != "id" {
		t.Errorf("_fields customer_id = %v", ref)
	}
	back := hrefOf(doc(t, call(h, "GET", "/customers/"+c, "", asHyper)), "purchases")
	if back != "/api/purchases?customer_id="+c {
		t.Errorf("_links.purchases = %q", back)
	}
	w = call(h, "GET", "/purchases?customer_id="+c, "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), c) {
		t.Errorf("filter by the edge: %d %s", w.Code, w.Body)
	}
	w = call(h, "GET", "/purchases?customer_id="+strings.Replace(c, c[:4], "ffff", 1), "", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), c) {
		t.Errorf("filter by another customer: %d %s", w.Code, w.Body)
	}
}

func TestTheReferenceRulesAnswerAsTheyShould(t *testing.T) {
	t.Parallel()
	h := edgeServer(t)
	ghost := "7b1f6d52-0c1e-4c3a-9e0b-2f6f4f3a9d11"
	w := call(h, "POST", "/purchases", `{"customer_id":"`+ghost+`"}`, nil)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"unknown_reference"`) {
		t.Errorf("ghost target: %d %s", w.Code, w.Body)
	}
	w = call(h, "POST", "/batch", `{"operations":[{"resource":"purchases","op":"create","body":{"customer_id":"`+ghost+`"}}]}`, nil)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"unknown_reference"`) || !strings.Contains(w.Body.String(), `"index":0`) {
		t.Errorf("a batch with a ghost target: %d %s", w.Code, w.Body)
	}
	c := newCustomer(t, h)
	call(h, "POST", "/purchases", `{"customer_id":"`+c+`"}`, nil)
	w = call(h, "DELETE", "/customers/"+c, "", nil)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"referenced"`) {
		t.Errorf("delete of a referenced customer: %d %s", w.Code, w.Body)
	}
}

// The document of a service with an edge names the edge's codes and answers, and one without names none.
func TestTheSpecOfAnEdge(t *testing.T) {
	t.Parallel()
	got, err := OpenAPI(edgeSet)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/edges.openapi.json"
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, '\n'), want) {
		t.Fatalf("OpenAPI output differs from %s; rerun with -update and review the diff", golden)
	}
	for _, s := range []string{`"unknown_reference"`, `"referenced"`, `"operationId": "get_customer"`, `"$response.body#/customer_id"`, `"operationId": "list_purchases"`} {
		if !strings.Contains(string(got), s) {
			t.Errorf("the document lacks %s", s)
		}
	}
	plain, _ := OpenAPI([]model.Resource{customer})
	if strings.Contains(string(plain), "referenced") || strings.Contains(string(plain), "unknown_reference") {
		t.Error("a service without an edge names the codes of one")
	}
}

// A batch writes across resources: a customer with an id of its own and the purchase that names it, both
// or neither. The purchase's reference is checked against what the batch has done so far.
func TestABatchWritesAcrossResources(t *testing.T) {
	t.Parallel()
	h := edgeServer(t)
	const c1, c2 = "5f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b", "6a2d3b4c-5e6f-4071-9b8c-0d1e2f3a4b5c"
	cust := func(id string) string {
		return `{"resource":"customers","op":"create","body":{"name":"Ada","id":"` + id + `"}}`
	}
	purchase := `{"resource":"purchases","op":"create","body":{"customer_id":"` + c1 + `"}}`
	batch := func(ops ...string) *httptest.ResponseRecorder {
		return call(h, "POST", "/batch", `{"operations":[`+strings.Join(ops, ",")+`]}`, nil)
	}

	// the purchase first: it names a customer that is not there yet, so nothing is done
	w := batch(purchase, cust(c1))
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"unknown_reference"`) || !strings.Contains(w.Body.String(), `"index":0`) {
		t.Errorf("the purchase before its customer: %d %s", w.Code, w.Body)
	}
	if g := call(h, "GET", "/customers/"+c1, "", nil); g.Code != 404 {
		t.Errorf("the customer of a failed batch: %d", g.Code)
	}

	// the customer first: both are made
	w = batch(cust(c1), purchase)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"`+c1+`"`) || strings.Count(w.Body.String(), `"status":201`) != 2 {
		t.Fatalf("customer then purchase: %d %s", w.Code, w.Body)
	}
	if g := call(h, "GET", "/purchases?customer_id="+c1, "", nil); g.Code != 200 || !strings.Contains(g.Body.String(), c1) {
		t.Errorf("the purchase of the new customer: %d %s", g.Code, g.Body)
	}

	// a taken id is a 409 at the operation that took it
	if w := batch(cust(c2), cust(c1)); w.Code != 409 || !strings.Contains(w.Body.String(), `"index":1`) {
		t.Errorf("a taken id: %d %s", w.Code, w.Body)
	}
	// a v7 id and a resource that is not there: nothing is done
	for name, ops := range map[string][]string{
		"a v7 id":     {cust("018f3b9e-7c1a-7a2b-8c3d-4e5f6a7b8c9d")},
		"no resource": {`{"resource":"ghosts","op":"create","body":{}}`},
		"none named":  {`{"op":"create","body":{"name":"x"}}`},
	} {
		if w := batch(ops...); w.Code < 400 || w.Code > 409 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if g := call(h, "GET", "/customers/"+c2, "", nil); g.Code != 404 {
		t.Errorf("a customer of a batch that failed after it: %d", g.Code)
	}
	// the batch of a resource is gone
	if w := call(h, "POST", "/purchases/batch", `{"operations":[]}`, nil); w.Code != 405 {
		t.Errorf("POST /purchases/batch: %d", w.Code)
	}
}
