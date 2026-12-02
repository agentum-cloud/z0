// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runGrantConditionAPI: a rule that binds a condition written as data, {"field": "region", "eq": {"ref": "$actor.region"}}, for the
// region of the actor, scopes the list, the get and the writes of the API over the Store as a scope written in Go does: a manager of
// region x lists and reads the orders of region x only, and an order of region y is a 404 for them.
func runGrantConditionAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	node, err := condition.ParseNode([]byte(`{"field": "region", "eq": {"ref": "$actor.region"}}`))
	if err != nil {
		t.Fatal(err)
	}
	decl := []condition.Field{{Name: "region", Kind: "string"}}
	regions := map[string]string{"mgr-x": "x", "mgr-y": "y"}
	grant := model.Resource{Name: "gorder", Plural: "gorders", Fields: []model.Field{
		{Name: "region", Type: model.String, MaxLength: 10, Filter: true},
		{Name: "number", Type: model.Int, Optional: true},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		region, ok := regions[req.Actor]
		switch {
		case req.Actor == "admin":
			return model.Allow(), nil
		case !ok || req.Op != model.OpGet && req.Op != model.OpList:
			return model.Deny(), nil
		}
		c, err := node.Bind(condition.Env{At: time.Now(), Mode: condition.ModeScope, Slots: map[string]condition.Slot{
			condition.Subject: {Fields: decl}, "actor": {Fields: decl, Rec: map[string]any{"region": region}},
		}})
		if err != nil {
			return model.Deny(), err
		}
		return model.Allow(c), nil
	}}
	rs := model.Link([]model.Resource{grant})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	ids := map[string]string{}
	for _, region := range []string{"x", "x", "y", "x", "y"} {
		r := call(admin, "POST", "/gorders", `{"region":"`+region+`"}`)
		if r.code != 201 {
			t.Fatalf("POST /gorders: %d %s", r.code, r.body)
		}
		ids[region], _ = r.rec["id"].(string)
	}
	for _, who := range []struct {
		h      http.Handler
		region string
	}{{as(h, "mgr-x"), "x"}, {as(h, "mgr-y"), "y"}} {
		region := who.region
		r := call(who.h, "GET", "/gorders?limit=10", "")
		items := anyItems(r.rec)
		want := map[string]int{"x": 3, "y": 2}[region]
		if r.code != 200 || len(items) != want {
			t.Fatalf("the list of region %s: %d, %d items, want %d: %s", region, r.code, len(items), want, r.body)
		}
		for _, it := range items {
			if it["region"] != region {
				t.Errorf("an order of region %v listed for a manager of %s", it["region"], region)
			}
		}
		other := map[string]string{"x": "y", "y": "x"}[region]
		if r := call(who.h, "GET", "/gorders/"+ids[other], ""); r.code != 404 {
			t.Errorf("a manager of %s reads an order of %s: %d, want 404", region, other, r.code)
		}
		if r := call(who.h, "GET", "/gorders/"+ids[region], ""); r.code != 200 {
			t.Errorf("a manager of %s reads an order of their own region: %d", region, r.code)
		}
		if r := call(who.h, "POST", "/gorders", `{"region":"`+region+`"}`); r.code != 403 {
			t.Errorf("a manager creates: %d, want 403", r.code)
		}
	}
}
