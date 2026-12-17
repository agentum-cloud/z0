// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A Private resource has no operation of the API (Go-must 1 of SetWrite's P1a list): no row of the operations, no route (its paths answer
// 404), no record schema or batch name in the OpenAPI document, no item of the entry and no link from the record it names, in the
// document and in OpenAPI's links. Its parent keeps all of them, and so does a routed child of the same parent.
// Law: Scopes.one_op_one_scope
func TestAPrivateResourceHasNoRouteDocumentOrLink(t *testing.T) {
	t.Parallel()
	key := model.Resource{Name: "customer_key", Plural: "customer_keys", Private: true, NoRestore: true, Fields: []model.Field{
		{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true, Cascade: true},
		{Name: "label", Type: model.String, Optional: true},
	}}
	rs := []model.Resource{customer, purchase, key}
	probe := model.Resource{Name: "probe", Plural: "probes", Unstored: true, Fields: []model.Field{{Name: "label", Type: model.String, Optional: true}}}
	for _, r := range []model.Resource{key, probe} { // neither is routed: a Private one has no catalogue, an Unstored one has no table
		if ops := operations(r); ops != nil {
			t.Errorf("the operations of %s: %v", r.Name, ops)
		}
	}
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	c := newCustomer(t, h)
	for _, r := range [][2]string{{"GET", "/customer_keys"}, {"POST", "/customer_keys"}, {"GET", "/customer_keys/" + c}} {
		if w := call(h, r[0], r[1], `{}`, nil); w.Code != 404 {
			t.Errorf("%s %s: %d %s", r[0], r[1], w.Code, w.Body)
		}
	}
	for _, path := range []string{"/", "/customers/" + c} {
		w := call(h, "GET", path, "", asHyper)
		if b := w.Body.String(); w.Code != 200 || strings.Contains(b, "customer_key") || !strings.Contains(b, "purchases") {
			t.Errorf("GET %s: %d %s", path, w.Code, b)
		}
	}
	spec, err := OpenAPI(rs)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(spec); strings.Contains(s, "customer_key") || !strings.Contains(s, "#/components/schemas/purchase") {
		t.Errorf("the OpenAPI document names the Private resource, or lost the routed one")
	}
}
