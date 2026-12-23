// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A header the request repeats is refused, not read as its first line: a proxy and z0 may disagree on it.
func TestARepeatedContentTypeOrIfMatchAnswers400(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	rec := do(h, "POST", "/tickets", `{"title":"abc"}`)
	var created map[string]any
	unmarshal(t, rec.Body.Bytes(), &created)
	path := "/tickets/" + created["id"].(string)

	req := httptest.NewRequest("POST", "/tickets", strings.NewReader(`{"title":"abc"}`))
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Content-Type must not be repeated") {
		t.Errorf("two Content-Type: %d %s", w.Code, w.Body)
	}

	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"title":"abc"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Add("If-Match", `"1"`)
		req.Header.Add("If-Match", `"1"`)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "If-Match must not be repeated") {
			t.Errorf("%s with two If-Match: %d %s", method, w.Code, w.Body)
		}
	}
}

// PATCH, like PUT, asks for If-Match before it reads the body.
func TestPatchWithABadBodyAndNoIfMatchAnswers428(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	for _, method := range []string{"PUT", "PATCH"} {
		w := send(h, method, "/tickets/6f9619ff-8b86-4011-b42d-00c04fc964ff", `{"title":`, "If-Match", "")
		if w.Code != http.StatusPreconditionRequired {
			t.Errorf("%s: want 428, got %d %s", method, w.Code, w.Body)
		}
	}
}

// A PATCH sent again with its Idempotency-Key after the record has moved on answers as the first did.
func TestIdempotentPatchReplaysAtAStaleVersion(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	var created map[string]any
	unmarshal(t, do(h, "POST", "/tickets", `{"title":"abc"}`).Body.Bytes(), &created)
	path := "/tickets/" + created["id"].(string)
	patch := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("PATCH", path, strings.NewReader(`{"priority":4}`))
		req.Header.Set("Content-Type", "application/merge-patch+json")
		req.Header.Set("If-Match", `"1"`)
		req.Header.Set("Idempotency-Key", "k-patch")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	first, again := patch(), patch()
	var rec map[string]any
	_ = json.Unmarshal(first.Body.Bytes(), &rec)
	if first.Code != 200 || rec["version"] != float64(2) || again.Code != 200 || again.Body.String() != first.Body.String() {
		t.Errorf("first %d %s, replay %d %s", first.Code, first.Body, again.Code, again.Body)
	}
}
