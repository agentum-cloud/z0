// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// TestASearchIsTrimmedFoldedBoundedAndOffered: ?name_contains= is compared after the trim and the fold, a text that comes to nothing is no
// filter, one over the bound is 400; and the search control leaves out the parameter of a field the rows show on no record, and that one only.
func TestASearchIsTrimmedFoldedBoundedAndOffered(t *testing.T) {
	t.Parallel()
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{
		{Name: "name", Type: model.String, MaxLength: 100, Filter: true, Search: true},
		{Name: "hint", Type: model.String, MaxLength: 100, Optional: true, Filter: true, Search: true},
	}, Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
		v := model.Allow()
		v.Mask = map[string]model.Cond{"hint": model.CondAny()} // shown on no record
		return v, nil
	}}
	inner, err := Handler([]model.Resource{note}, testdb.NewStore(t, note))
	if err != nil {
		t.Fatal(err)
	}
	h := versioned(inner)
	for _, name := range []string{"Ánh Dương", "Bình Minh"} {
		if w := do(h, "POST", "/notes", `{"name":"`+name+`"}`); w.Code != 201 {
			t.Fatalf("create %s: %d %s", name, w.Code, w.Body)
		}
	}
	for q, want := range map[string]string{"duong": "Ánh Dương", " MINH ": "Bình Minh", "nh": "Ánh Dương Bình Minh", " ": "Ánh Dương Bình Minh", "": "Ánh Dương Bình Minh", "x": "",
		strings.Repeat("a", 256): ""} {
		w := do(h, "GET", "/notes?name_contains="+url.QueryEscape(q), "")
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 || names(p) != want {
			t.Errorf("%q: %d %s, want %q", q, w.Code, w.Body, want)
		}
	}
	if w := do(h, "GET", "/notes?name_contains="+strings.Repeat("a", 257), ""); w.Code != 400 {
		t.Errorf("257 bytes: %d %s, want 400", w.Code, w.Body)
	}

	req := httptest.NewRequest("GET", "/notes", nil)
	req.Header.Set("Accept", mediaHyper)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var offered []string
	fields, _ := doc(t, w)["_controls"].(map[string]any)["search"].(map[string]any)["fields"].([]any)
	for _, f := range fields {
		offered = append(offered, f.(map[string]any)["name"].(string))
	}
	for name, want := range map[string]bool{"name": true, "name_contains": true, "hint": true, "hint_ne": true, "hint_contains": false} {
		if slices.Contains(offered, name) != want {
			t.Errorf("%s is offered: %t, want %t, in %v", name, !want, want, offered)
		}
	}
}
