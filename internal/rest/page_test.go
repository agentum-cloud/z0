// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// TestAPageStopsAtItsByteBudget: ten records of 1 MiB asked for in one page of 200 come in pages of fewer
// than 8 MiB, and following next gives every record once.
func TestAPageStopsAtItsByteBudget(t *testing.T) {
	t.Parallel()
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "body", Type: model.Text}}}
	h, err := Handler([]model.Resource{note}, testdb.NewStore(t, note))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	body := `{"body":"` + strings.Repeat("x", 1<<20-1) + `"}`
	for range 10 {
		if w := do(h, "POST", "/notes", body); w.Code != 201 {
			t.Fatalf("create: %d %.200s", w.Code, w.Body)
		}
	}
	seen, path, pages := map[string]bool{}, "/notes?limit=200", 0
	for path != "" {
		w := do(h, "GET", path, "")
		var page struct {
			Items []model.Record
			Next  string
		}
		unmarshal(t, w.Body.Bytes(), &page)
		if w.Body.Len() > model.PageBytes+1<<20 || len(page.Items) == 0 || len(page.Items) > 7 {
			t.Fatalf("page %d: %d bytes, %d records", pages, w.Body.Len(), len(page.Items))
		}
		for _, rec := range page.Items {
			if id := rec["id"].(string); seen[id] {
				t.Errorf("record %s twice", id)
			} else {
				seen[id] = true
			}
		}
		pages++
		path = ""
		if page.Next != "" {
			path = "/notes?limit=200&cursor=" + url.QueryEscape(page.Next)
		}
	}
	if len(seen) != 10 || pages != 2 {
		t.Errorf("%d records in %d pages, want 10 in 2", len(seen), pages)
	}
}

// A record over the budget is a page of its own.
func TestPageLenKeepsOneRecord(t *testing.T) {
	t.Parallel()
	big := model.Record{"b": strings.Repeat("x", model.PageBytes+1)}
	if n := model.PageLen([]model.Record{big, big}); n != 1 {
		t.Errorf("PageLen = %d, want 1", n)
	}
	if n := model.PageLen([]model.Record{{"b": "x"}, big}); n != 1 {
		t.Errorf("PageLen = %d, want 1", n)
	}
}
