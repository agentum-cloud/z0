// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runAnonymousAPI: a visitor (no token) reads what Public lists and what the rule allows, on both stores: the published articles, not
// a draft (a 404, as an absent id), and nothing of a resource with no Public even when its rule allows everyone; a write is a 401.
func runAnonymousAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	article := model.Resource{Name: "article", Plural: "articles", Public: []model.Action{model.ActionGet, model.ActionList}, Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "status", Type: model.String, MaxLength: 20, Filter: true, Optional: true},
		{Name: "author", Type: model.String, MaxLength: 20, Filter: true, Optional: true},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		switch {
		case req.Anonymous:
			return model.Allow(model.CondEq("status", "published")), nil
		case req.Op == model.ActionGet || req.Op == model.ActionList:
			return model.Allow(model.CondAny(model.CondEq("status", "published"), model.CondEq("author", req.Actor))), nil
		}
		return model.Allow(), nil
	}}
	memo := model.Resource{Name: "memo", Plural: "memos", Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 50, Optional: true}},
		Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	rs := model.Link([]model.Resource{article, memo})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	visitor := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(rest.WithMetadata(model.WithActor(r.Context(), model.Actor{Anonymous: true}), scopeMeta)))
	})
	ann := as(h, "ann")
	draft := mustCreate(t, ann, "articles", `{"title":"t-draft","status":"draft","author":"ann"}`).rec["id"].(string)
	pub := mustCreate(t, ann, "articles", `{"title":"t-pub","status":"published","author":"ann"}`).rec["id"].(string)
	mustCreate(t, ann, "memos", `{"text":"x"}`)

	if r := call(visitor, "GET", "/articles", ""); r.code != 200 || !strings.Contains(r.body, "t-pub") || strings.Contains(r.body, "t-draft") {
		t.Errorf("visitor list: %d %s", r.code, r.body)
	}
	if r := call(visitor, "GET", "/articles?status=draft", ""); r.code != 200 || strings.Contains(r.body, "t-draft") {
		t.Errorf("visitor filters for the drafts: %d %s", r.code, r.body)
	}
	if r := call(visitor, "GET", "/articles/"+pub, ""); r.code != 200 {
		t.Errorf("visitor get published: %d", r.code)
	} else if strings.Contains(r.body, `"delete"`) || strings.Contains(r.body, "DELETE") {
		t.Errorf("a visitor is offered a delete: %s", r.body)
	}
	absent := call(visitor, "GET", "/articles/0b7b2c3a-0000-4000-8000-000000000001", "")
	if r := call(visitor, "GET", "/articles/"+draft, ""); r.code != 404 || r.code != absent.code || r.body != strings.ReplaceAll(absent.body, "0b7b2c3a-0000-4000-8000-000000000001", draft) && r.rec["code"] != absent.rec["code"] {
		t.Errorf("visitor get draft: %d %s, absent id: %d %s", r.code, r.body, absent.code, absent.body)
	}
	if r := call(ann, "GET", "/articles/"+draft, ""); r.code != 200 {
		t.Errorf("author get own draft: %d", r.code)
	}
	for _, c := range [][3]string{
		{"GET", "/memos", ""}, {"POST", "/articles", `{"title":"x"}`}, {"PATCH", "/articles/" + pub, `{"title":"x"}`},
		{"DELETE", "/articles/" + pub, ""}, {"POST", "/batch", `{"operations":[]}`}, {"GET", "/articles?include_deleted=true", ""},
	} {
		r := call(visitor, c[0], c[1], c[2])
		want := 401
		if strings.Contains(c[1], "include_deleted") {
			want = 400
		}
		if r.code != want {
			t.Errorf("visitor %s %s: %d, want %d: %s", c[0], c[1], r.code, want, r.body)
		}
		if want == 401 && r.hdr.Get("WWW-Authenticate") != `Bearer resource_metadata="`+scopeMeta+`"` {
			t.Errorf("visitor %s %s: challenge %q", c[0], c[1], r.hdr.Get("WWW-Authenticate"))
		}
	}
	if r := call(ann, "GET", "/articles", ""); !strings.Contains(r.body, "t-draft") {
		t.Errorf("author list lacks their draft: %s", r.body)
	}
}
