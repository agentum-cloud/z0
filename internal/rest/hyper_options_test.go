// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The choices of a Ref filter are the target's list for its =, _ne and _in, and for no other parameter: not _null (a bool), not a
// parameter of another field or of the id, and not one of a resource that is not linked (its target is unknown).
func TestTheOptionsOfARefFilterAreOnItsEqNeAndIn(t *testing.T) {
	t.Parallel()
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "customer_id", Type: model.Ref, Target: "customer", Optional: true, Filter: true},
		{Name: "n", Type: model.Int, Filter: true},
	}}
	linked := model.Link([]model.Resource{order, {Name: "customer", Plural: "customers"}})[0]
	want := map[string]bool{"customer_id": true, "customer_id_ne": true, "customer_id_in": true}
	seen := 0
	for _, p := range model.FilterParams(linked) {
		o := refOptions(linked, p)
		if got := o != nil; got != want[p.Name] {
			t.Errorf("%s: options %v, want %v", p.Name, o, want[p.Name])
		}
		if o != nil {
			seen++
			if o["href"] != "/customers" || o["value"] != "id" {
				t.Errorf("%s: %v", p.Name, o)
			}
		}
		if refOptions(order, p) != nil {
			t.Errorf("%s of a resource that is not linked has options", p.Name)
		}
	}
	if seen != len(want) {
		t.Errorf("%d parameters with options, want %d", seen, len(want))
	}
}
