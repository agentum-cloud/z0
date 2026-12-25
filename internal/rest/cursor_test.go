// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestACursorOfAnotherShapeIsInvalidQuery: a cursor is opaque and not promised across releases (docs/hypermedia.md), so its bytes
// are not pinned; what is, is that one this version did not make answers 400 invalid_query, never a 5xx and never a page.
func TestACursorOfAnotherShapeIsInvalidQuery(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for _, n := range []string{"A", "B", "C"} {
		do(h, "POST", "/orders", `{"number":"`+n+`","total":1}`)
	}
	var page struct{ Next string }
	unmarshal(t, do(h, "GET", "/orders?limit=1", "").Body.Bytes(), &page)
	if page.Next == "" {
		t.Fatal("no next cursor")
	}
	b64 := base64.RawURLEncoding.EncodeToString
	cursors := map[string]string{
		"not base64":          "zzz",
		"a number":            "0",
		"base64 of text":      b64([]byte("not a cursor")),
		"an empty object":     b64([]byte("{}")),
		"another version":     b64([]byte(`{"v":99}`)),
		"a different shape":   b64([]byte("1|2|3")),
		"padded base64":       base64.URLEncoding.EncodeToString([]byte("x")),
		"one very long value": strings.Repeat("A", 100000),
		"this one, cut":       page.Next[:len(page.Next)/2],
		"this one, with junk": page.Next + "!!",
	}
	for name, c := range cursors {
		w := do(h, "GET", "/orders?limit=1&cursor="+url.QueryEscape(c), "")
		var p model.Record
		unmarshal(t, w.Body.Bytes(), &p)
		if w.Code != 400 || p["code"] != "invalid_query" {
			t.Errorf("%s: %d %s, want 400 invalid_query", name, w.Code, w.Body)
		}
	}
	if w := do(h, "GET", "/orders?limit=1&total=1&cursor="+page.Next, ""); w.Code != 400 { // another filter than the list it came from
		t.Errorf("a cursor with another filter: %d %s, want 400", w.Code, w.Body)
	}
	if w := do(h, "GET", "/orders?limit=1&cursor="+page.Next, ""); w.Code != 200 {
		t.Errorf("the cursor of this version: %d", w.Code)
	}
}
