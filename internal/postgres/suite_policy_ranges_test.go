// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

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

// policyOwnerIn: In on created_by and on updated_by hold the same on a list, a get and a write, on every Store; a record made
// with no actor (NULL) is outside, even for In("created_by", "").
func policyOwnerIn(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "amount", Type: model.Int},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		switch req.Actor {
		case "mgr":
			return model.Allow(model.CondIn("created_by", "alice", "bob")), nil
		case "blank":
			return model.Allow(model.CondIn("created_by", "")), nil
		case "upd":
			return model.Allow(model.CondIn("updated_by", "bob", "zed")), nil
		case "blankupd":
			return model.Allow(model.CondIn("updated_by", "")), nil
		}
		return model.Allow(), nil // alice, bob, dave and the request with no actor
	}}
	rs := model.Link([]model.Resource{order})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	mgr, blank, upd, blankupd, bob := as(h, "mgr"), as(h, "blank"), as(h, "upd"), as(h, "blankupd"), as(h, "bob")
	a := mustCreate(t, as(h, "alice"), "orders", `{"amount":1}`)
	b := mustCreate(t, bob, "orders", `{"amount":2}`)
	d := mustCreate(t, as(h, "dave"), "orders", `{"amount":3}`)
	n := mustCreate(t, as(h, ""), "orders", `{"amount":4}`)
	if n.rec["created_by"] != nil {
		t.Fatalf("a request with no actor made created_by %v, want none", n.rec["created_by"])
	}
	path := func(r reply) string { return "/orders/" + r.rec["id"].(string) }
	if got := len(anyItems(call(mgr, "GET", "/orders", "").rec)); got != 2 {
		t.Errorf("mgr lists %d orders, want 2 (alice and bob)", got)
	}
	for name, c := range map[string]struct {
		r    reply
		want int
	}{"alice": {a, 200}, "bob": {b, 200}, "dave": {d, 404}, "no actor": {n, 404}} {
		if r := call(mgr, "GET", path(c.r), ""); r.code != c.want {
			t.Errorf("mgr gets the order of %s: %d, want %d", name, r.code, c.want)
		}
	}
	mp := func(r reply) []string {
		return []string{"Content-Type", "application/merge-patch+json", "If-Match", r.hdr.Get("ETag")}
	}
	if r := call(mgr, "PATCH", path(d), `{"amount":9}`, mp(d)...); r.code != 404 {
		t.Errorf("mgr patches the order of dave: %d %s, want 404", r.code, r.body)
	}
	if r := call(mgr, "PATCH", path(n), `{"amount":9}`, mp(n)...); r.code != 404 {
		t.Errorf("mgr patches the order of no actor: %d %s, want 404", r.code, r.body)
	}
	if r := call(mgr, "POST", "/orders", `{"amount":5}`); r.code != 403 {
		t.Errorf("mgr creates an order (created_by mgr, outside): %d %s, want 403", r.code, r.body)
	}
	if r := call(mgr, "PATCH", path(a), `{"amount":9}`, mp(a)...); r.code != 200 {
		t.Errorf("mgr patches the order of alice: %d %s, want 200", r.code, r.body)
	}
	if got := len(anyItems(call(blank, "GET", "/orders", "").rec)); got != 0 {
		t.Errorf(`In("created_by", "") lists %d orders, want 0: no actor is NULL, not ""`, got)
	}
	if r := call(blank, "GET", path(n), ""); r.code != 404 {
		t.Errorf(`In("created_by", "") gets the order of no actor: %d, want 404`, r.code)
	}
	if r := call(bob, "PATCH", path(d), `{"amount":8}`, mp(d)...); r.code != 200 {
		t.Fatalf("bob patches the order of dave: %d %s", r.code, r.body)
	}
	if got := len(anyItems(call(upd, "GET", "/orders", "").rec)); got != 2 { // b (made and updated by bob) and d (updated by bob)
		t.Errorf("upd lists %d orders, want 2 (the two bob stamped)", got)
	}
	if r := call(upd, "GET", path(a), ""); r.code != 404 { // updated by mgr
		t.Errorf("upd gets the order last updated by mgr: %d, want 404", r.code)
	}
	if r := call(upd, "GET", path(n), ""); r.code != 404 { // no actor: updated_by is NULL as well
		t.Errorf("upd gets the order of no actor: %d, want 404", r.code)
	}
	if got := len(anyItems(call(blankupd, "GET", "/orders", "").rec)); got != 0 {
		t.Errorf(`In("updated_by", "") lists %d orders, want 0: no actor is NULL, not ""`, got)
	}
	if r := call(blankupd, "GET", path(n), ""); r.code != 404 {
		t.Errorf(`In("updated_by", "") gets the order of no actor: %d, want 404`, r.code)
	}
	// each stamp is its own: an update with no actor leaves updated_by NULL on a record that has a creator, and an update by an actor
	// gives one to a record that had none
	e := mustCreate(t, as(h, "alice"), "orders", `{"amount":6}`)
	if r := call(as(h, ""), "PATCH", path(e), `{"amount":7}`, mp(e)...); r.code != 200 {
		t.Fatalf("a request with no actor patches the order of alice: %d %s", r.code, r.body)
	}
	if r := call(upd, "GET", path(e), ""); r.code != 404 {
		t.Errorf(`In("updated_by", ...) gets an order whose updated_by is NULL: %d, want 404`, r.code)
	}
	if r := call(mgr, "GET", path(e), ""); r.code != 200 {
		t.Errorf(`In("created_by", "alice", ...) gets the order of alice that no actor updated: %d, want 200`, r.code)
	}
	if r := call(bob, "PATCH", path(n), `{"amount":8}`, mp(n)...); r.code != 200 {
		t.Fatalf("bob patches the order of no actor: %d %s", r.code, r.body)
	}
	if r := call(upd, "GET", path(n), ""); r.code != 200 {
		t.Errorf(`In("updated_by", "bob", ...) gets the order of no actor that bob updated: %d, want 200`, r.code)
	}
	if r := call(mgr, "GET", path(n), ""); r.code != 404 {
		t.Errorf(`In("created_by", ...) gets the order whose created_by is NULL: %d, want 404`, r.code)
	}
}
