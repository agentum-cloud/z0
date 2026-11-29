// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// The apps of ?expand=: customers and orders of a team, whose rules read a customer and a list of customers differently.

func teamOf(actor string) string {
	switch actor {
	case "alice", "carol", "dave":
		return "a"
	case "bob":
		return "b"
	}
	return ""
}

// expandApp: an order names a customer and optionally a billing customer (two edges onto one resource); a customer's get
// scope is its team's records, its list scope every record (so a target read with the list scope is embedded wrongly); carol's
// rule errors on a get of a customer and dave's panics; an employee names its manager (an edge onto itself, optional).
func expandApp(withBio bool) []model.Resource {
	customerFields := []model.Field{{Name: "name", Type: model.String, MaxLength: 50, Optional: true}, {Name: "team", Type: model.String, Enum: []string{"a", "b"}, Filter: true}}
	if withBio {
		customerFields = append(customerFields, model.Field{Name: "bio", Type: model.Text, Optional: true})
	}
	customer := model.Resource{Name: "customer", Plural: "customers", Fields: customerFields,
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			switch {
			case req.Actor == "admin" || req.Op == model.ActionList:
				return model.Allow(), nil
			case req.Actor == "carol":
				return model.Decision{}, errors.New("the rule of customer is broken")
			case req.Actor == "dave":
				panic("the rule of customer panics")
			case teamOf(req.Actor) == "":
				return model.Deny(), nil
			}
			return model.Allow(model.CondEq("team", teamOf(req.Actor))), nil
		}}
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 20, Optional: true},
		{Name: "team", Type: model.String, Enum: []string{"a", "b"}, Filter: true},
		{Name: "customer_id", Type: model.Ref, Target: "customer"},
		{Name: "billing_id", Type: model.Ref, Target: "customer", Optional: true, Inverse: "billed"},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Actor == "admin" {
			return model.Allow(), nil
		}
		if teamOf(req.Actor) == "" {
			return model.Deny(), nil
		}
		return model.Allow(model.CondEq("team", teamOf(req.Actor))), nil
	}}
	employee := model.Resource{Name: "employee", Plural: "employees", Fields: []model.Field{
		{Name: "name", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "manager_id", Type: model.Ref, Target: "employee", Optional: true},
	}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	return model.Link([]model.Resource{customer, order, employee})
}

const hyperType = "application/vnd.z0+json"

// runExpandAPI: the targets that ?expand= embeds are exactly the ones a GET of each target answers to the same actor.
func runExpandAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	t.Run("Targets", func(t *testing.T) { expandTargets(t, mk) })
	t.Run("PageCut", func(t *testing.T) { expandPageCut(t, mk) })
}

func idOf(r reply) string { return r.rec["id"].(string) }

func expandTargets(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := expandApp(false)
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	get := func(actor, path string) reply { return call(as(h, actor), "GET", path, "", "Accept", hyperType) }
	admin := as(h, "admin")
	c1 := idOf(mustCreate(t, admin, "customers", `{"name":"c1","team":"a"}`))
	c2 := idOf(mustCreate(t, admin, "customers", `{"name":"hidden","team":"b"}`))
	c4 := idOf(mustCreate(t, admin, "customers", `{"name":"c4","team":"a"}`))
	cGone := idOf(mustCreate(t, admin, "customers", `{"name":"gone","team":"a"}`))
	order := func(number, team, customer, billing string) string {
		body := fmt.Sprintf(`{"number":%q,"team":%q,"customer_id":%q`, number, team, customer)
		if billing != "" {
			body += fmt.Sprintf(`,"billing_id":%q`, billing)
		}
		return idOf(mustCreate(t, admin, "orders", body+"}"))
	}
	o1 := order("o1", "a", c1, c4) // two visible targets
	o2 := order("o2", "a", c2, "") // a customer of another team, no billing (null)
	order("o3", "a", c1, c1)       // one target named by two rows and by two edges
	o4 := order("o4", "b", c1, "") // an order of team b
	gone := order("gone", "a", cGone, "")
	if r := call(admin, "DELETE", "/orders/"+gone, "", "If-Match", `"1"`); r.code != 204 && r.code != 200 {
		t.Fatalf("delete order: %d %s", r.code, r.body)
	}
	if r := call(admin, "DELETE", "/customers/"+cGone, "", "If-Match", `"1"`); r.code != 204 && r.code != 200 {
		t.Fatalf("delete customer: %d %s", r.code, r.body)
	}

	// each embedded target is what a GET of it answers (minus _fields, which a record alone carries); a target nobody can get is left out
	check := func(actor, collection, path string, edges ...string) (items []map[string]any) {
		t.Helper()
		r := get(actor, path)
		if r.code != 200 {
			t.Fatalf("%s GET %s: %d %s", actor, path, r.code, r.body)
		}
		raw, _ := r.rec["_items"].([]any)
		for _, x := range raw {
			item := x.(map[string]any)
			items = append(items, item)
			emb, _ := item["_embedded"].(map[string]any)
			for _, e := range edges {
				var want any
				if id, _ := item[e+"_id"].(string); id != "" {
					target := get(actor, "/"+targetOf(rs, collection, e)+"/"+id)
					if target.code == 200 && target.rec["deleted_at"] == nil { // a hypermedia GET shows a deleted record (to restore it); expand never does
						delete(target.rec, "_fields")
						want = map[string]any(target.rec)
					}
				}
				if !reflect.DeepEqual(emb[e], want) {
					t.Errorf("%s %s: _embedded.%s = %v, a GET of the target answers %v", actor, path, e, emb[e], want)
				}
			}
		}
		return items
	}
	items := check("alice", "order", "/orders?expand=customer,billing", "customer", "billing")
	if len(items) != 3 {
		t.Fatalf("alice sees %d orders, want o1, o2, o3", len(items))
	}
	embeds := 0
	for _, it := range items {
		emb, _ := it["_embedded"].(map[string]any)
		embeds += len(emb)
		if it["customer_id"] == c2 && (emb != nil || it["_links"].(map[string]any)["customer"] == nil) { // the leak: a customer moved to another team
			t.Errorf("the order of a hidden customer: _embedded %v, links %v", emb, it["_links"])
		}
	}
	if embeds != 4 { // o1: customer and billing; o2: none; o3: customer and billing (the same record twice)
		t.Errorf("%d targets embedded, want 4", embeds)
	}
	if r := get("alice", "/orders/"+o2+"?expand=customer"); r.code != 200 || r.rec["_embedded"] != nil || r.rec["_links"].(map[string]any)["customer"] == nil {
		t.Errorf("one order of a hidden customer: %d %s", r.code, r.body)
	}
	if r := get("alice", "/orders/"+o1+"?expand=billing"); r.code != 200 || r.rec["_embedded"].(map[string]any)["billing"].(map[string]any)["id"] != c4 {
		t.Errorf("one order, its billing: %d %s", r.code, r.body)
	}
	if a, b := get("alice", "/orders/"+o4+"?expand=customer"), get("alice", "/orders/"+o4); a.code != 404 || b.code != 404 {
		t.Errorf("an order of team b: %d with expand, %d without, want 404", a.code, b.code)
	}

	// a deleted order read with include_deleted is expanded, and its deleted target is left out
	for _, it := range check("alice", "order", "/orders?expand=customer&include_deleted=true", "customer") {
		if it["number"] == "gone" && it["_embedded"] != nil {
			t.Errorf("a deleted target is embedded: %v", it["_embedded"])
		}
	}

	// a rule that errors or panics on the target: the read answers, the target is left out
	for _, actor := range []string{"carol", "dave"} {
		r := get(actor, "/orders?expand=customer,billing")
		if raw, _ := r.rec["_items"].([]any); r.code != 200 || len(raw) != 3 || strings.Contains(r.body, "_embedded") {
			t.Errorf("%s: %d %s", actor, r.code, r.body)
		}
	}

	// a self edge, and a null one
	boss := idOf(mustCreate(t, admin, "employees", `{"name":"boss"}`))
	mustCreate(t, admin, "employees", fmt.Sprintf(`{"name":"e1","manager_id":%q}`, boss))
	ceo := "0b0b0b0b-0b0b-4b0b-8b0b-0b0b0b0b0b0b"
	mustCreate(t, admin, "employees", fmt.Sprintf(`{"id":%q,"name":"ceo","manager_id":%q}`, ceo, ceo))
	embedded := 0
	for _, it := range check("alice", "employee", "/employees?expand=manager", "manager") {
		if it["_embedded"] != nil {
			embedded++
		}
	}
	if embedded != 2 {
		t.Errorf("%d employees embed a manager, want 2 (the boss has none)", embedded)
	}
}

// targetOf is the plural of the resource the edge e of the resource named from names.
func targetOf(rs []model.Resource, from, e string) string {
	for _, r := range rs {
		if r.Name == from {
			for _, f := range r.Fields {
				if f.Type == model.Ref && model.EdgeName(f) == e {
					return r.Peers[f.Target].Plural
				}
			}
		}
	}
	return ""
}

// expandPageCut: the embedded targets count in the byte cut of a page, so a page with expand is a prefix of the page without it,
// its cursor continues from its last order, and the walk returns every order once.
func expandPageCut(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := expandApp(true)
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	bio := strings.Repeat("x", 900_000)
	const n = 12
	for i := range n {
		c := idOf(mustCreate(t, admin, "customers", fmt.Sprintf(`{"name":"c%d","team":"a","bio":%q}`, i, bio)))
		mustCreate(t, admin, "orders", fmt.Sprintf(`{"number":"o%d","team":"a","customer_id":%q}`, i, c))
	}
	ids := func(r reply) (out []string) {
		items, _ := r.rec["_items"].([]any)
		for _, it := range items {
			out = append(out, it.(map[string]any)["id"].(string))
		}
		return out
	}
	get := func(path string) reply { return call(admin, "GET", path, "", "Accept", hyperType) }
	for _, sort := range []string{"created_at", "-created_at"} { // the targets are read oldest first: the newest orders come first when descending
		plain := ids(get("/orders?limit=12&sort=" + sort))
		if len(plain) != n {
			t.Fatalf("the page without expand has %d orders, want %d", len(plain), n)
		}
		var walked []string
		path, pages := "/orders?limit=12&sort="+sort+"&expand=customer", 0
		for path != "" {
			r := get(path)
			if r.code != 200 {
				t.Fatalf("GET %s: %d %.200s", path, r.code, r.body)
			}
			page := ids(r)
			if pages == 0 && (len(page) == 0 || len(page) >= n || !reflect.DeepEqual(page, plain[:len(page)])) {
				t.Errorf("the first page with expand has %d orders, want a proper prefix of the %d without it", len(page), n)
			}
			for _, x := range r.rec["_items"].([]any) {
				if x.(map[string]any)["_embedded"] == nil {
					t.Errorf("an order of the page has no target")
				}
			}
			walked = append(walked, page...)
			path = ""
			if next, _ := r.rec["_links"].(map[string]any)["next"].(map[string]any); next != nil {
				path = next["href"].(string)
				if q, _ := url.Parse(path); q.Query().Get("expand") != "customer" {
					t.Errorf("the next link lost expand: %s", path)
				}
			}
			if pages++; pages > n {
				t.Fatal("the pages do not end")
			}
		}
		if !reflect.DeepEqual(walked, plain) {
			t.Errorf("the walk returns %d orders, not the %d of the page without expand, in the same order", len(walked), n)
		}
		if pages < 2 {
			t.Errorf("the walk took %d page, the targets were to cut it", pages)
		}
	}
}
