// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// policyRanges: a scope with a range (a ceiling on an amount) and one on created_by hold the same on a list, a get and a
// write, on every Store.
func policyRanges(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "amount", Type: model.Int, Filter: true},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		switch req.Actor {
		case "alice": // up to 100
			return model.Allow(model.CondCmp("amount", model.Lte, 100)), nil
		case "boss": // from 20 up to 1000
			return model.Allow(model.CondCmp("amount", model.Lte, 1000), model.CondCmp("amount", model.Gte, 20)), nil
		case "carol": // her own
			return model.Allow(model.CondEq("created_by", "carol")), nil
		}
		return model.Deny(), nil
	}}
	rs := model.Link([]model.Resource{order})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	alice, boss, carol := as(h, "alice"), as(h, "boss"), as(h, "carol")
	big := mustCreate(t, boss, "orders", `{"amount":500}`)
	mustCreate(t, boss, "orders", `{"amount":50}`)
	if r := call(boss, "POST", "/orders", `{"amount":5}`); r.code != 403 {
		t.Errorf("an amount under the floor: %d %s, want 403", r.code, r.body)
	}
	if r := call(alice, "POST", "/orders", `{"amount":500}`); r.code != 403 {
		t.Errorf("an amount over the ceiling: %d %s, want 403", r.code, r.body)
	}
	small := mustCreate(t, alice, "orders", `{"amount":70}`)
	if got := len(anyItems(call(alice, "GET", "/orders", "").rec)); got != 2 {
		t.Errorf("alice lists %d orders, want 2 (50 and 70)", got)
	}
	if got := len(anyItems(call(boss, "GET", "/orders", "").rec)); got != 3 {
		t.Errorf("boss lists %d orders, want 3", got)
	}
	bigPath := "/orders/" + big.rec["id"].(string)
	if r := call(alice, "GET", bigPath, ""); r.code != 404 {
		t.Errorf("alice gets the 500: %d, want 404", r.code)
	}
	mp := func(r reply) []string {
		return []string{"Content-Type", "application/merge-patch+json", "If-Match", r.hdr.Get("ETag")}
	}
	if r := call(alice, "PATCH", bigPath, `{"amount":10}`, mp(big)...); r.code != 404 {
		t.Errorf("alice patches the 500: %d %s, want 404", r.code, r.body)
	}
	if r := call(alice, "PATCH", "/orders/"+small.rec["id"].(string), `{"amount":900}`, mp(small)...); r.code != 403 {
		t.Errorf("alice raises her 70 to 900: %d %s, want 403", r.code, r.body)
	}
	mustCreate(t, carol, "orders", `{"amount":9000}`)
	mine := anyItems(call(carol, "GET", "/orders", "").rec)
	if len(mine) != 1 || mine[0]["created_by"] != "carol" {
		t.Errorf("carol lists %v, want her own order", mine)
	}
	if r := call(carol, "GET", bigPath, ""); r.code != 404 {
		t.Errorf("carol gets the order of boss: %d, want 404", r.code)
	}
}
