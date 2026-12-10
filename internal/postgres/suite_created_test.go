// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// RunCreatedKindVia: created_kind and created_via are what the principal of the create was, never what a body says; every later write
// keeps them; and a where names them as it names created_by, so a record with neither (NULL) is outside.
func RunCreatedKindVia(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "amount", Type: model.Int}}}
	order.Policy = func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpList || req.Op == model.OpGet {
			switch req.Actor {
			case "persons":
				return model.Allow(model.CondIn("created_kind", "person", "service")), nil
			case "bots":
				return model.Allow(model.CondEq("created_via", "bot")), nil
			}
		}
		return model.Allow(), nil
	}
	rs := model.Link([]model.Resource{order})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	by := func(a model.Actor) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), a)))
		})
	}
	person := by(model.Actor{ID: "ann", Kind: model.KindPerson})
	agent := by(model.Actor{ID: "ann", Via: "bot", Kind: model.KindAgent})
	service := by(model.Actor{ID: "cron", Kind: model.KindService})
	writeBack := by(model.Actor{Kind: model.KindService}) // a handler's write-back: a service with no actor
	unknown := by(model.Actor{ID: "dee"})
	// what the body claims is dropped, as created_by is
	const body = `{"amount":1,"created_kind":"person","created_via":"forged"}`
	made := map[string]reply{}
	for name, c := range map[string]struct {
		h         http.Handler
		kind, via any
	}{
		"person": {person, "person", nil}, "agent": {agent, "agent", "bot"}, "service": {service, "service", nil},
		"write-back": {writeBack, "service", nil}, "unknown": {unknown, nil, nil},
	} {
		r := mustCreate(t, c.h, "orders", body)
		made[name] = r
		got := call(h, "GET", "/orders/"+r.rec["id"].(string), "")
		for _, rec := range []model.Record{r.rec, got.rec} {
			if rec["created_kind"] != c.kind || rec["created_via"] != c.via {
				t.Errorf("%s: created_kind %v created_via %v, want %v %v", name, rec["created_kind"], rec["created_via"], c.kind, c.via)
			}
		}
	}

	// another principal's later writes keep them, whatever its body says
	for name, want := range map[string][2]any{"agent": {"agent", "bot"}, "unknown": {nil, nil}} {
		path := "/orders/" + made[name].rec["id"].(string)
		keeps := func(what string, r reply) reply {
			t.Helper()
			if r.code >= 300 || r.rec != nil && (r.rec["created_kind"] != want[0] || r.rec["created_via"] != want[1]) {
				t.Errorf("%s of the %s order: %d %s, want created_kind %v created_via %v", what, name, r.code, r.body, want[0], want[1])
			}
			return r
		}
		bob := by(model.Actor{ID: "bob", Via: "other", Kind: model.KindPerson})
		match := func(r reply) []string { return []string{"If-Match", r.hdr.Get("ETag")} }
		merge := func(r reply) []string { return append(match(r), "Content-Type", "application/merge-patch+json") }
		r := keeps("patch", call(bob, "PATCH", path, `{"amount":2,"created_kind":"service","created_via":"x"}`, merge(made[name])...))
		r = keeps("put", call(bob, "PUT", path, `{"amount":3,"created_kind":"service","created_via":"x"}`, match(r)...))
		keeps("delete", call(bob, "DELETE", path, "", match(r)...))
		v, _ := r.rec["version"].(float64)
		deleted := fmt.Sprintf(`"%v"`, v+1) // a 204 names no ETag
		keeps("restore", call(bob, "POST", path+"/restore", "", "If-Match", deleted))
		keeps("get", call(h, "GET", path, ""))
	}

	for actor, want := range map[string][]string{"persons": {"person", "service", "write-back"}, "bots": {"agent"}} {
		reader := by(model.Actor{ID: actor})
		var ids, wantIDs []string
		for _, it := range anyItems(call(reader, "GET", "/orders", "").rec) {
			ids = append(ids, it["id"].(string))
		}
		for _, name := range want {
			wantIDs = append(wantIDs, made[name].rec["id"].(string))
		}
		slices.Sort(ids)
		slices.Sort(wantIDs)
		if !slices.Equal(ids, wantIDs) {
			t.Errorf("%s lists %v, want the orders of %v %v", actor, ids, want, wantIDs)
		}
		if r := call(reader, "GET", "/orders/"+made["unknown"].rec["id"].(string), ""); r.code != 404 {
			t.Errorf("%s gets the order of no known kind: %d %s, want 404", actor, r.code, r.body)
		}
	}
}
