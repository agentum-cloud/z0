// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A browser write from a trusted origin passes the Guard, one from another origin is a 403 invalid_origin.
func TestGuardTrustedOrigins(t *testing.T) {
	t.Parallel()
	h := Guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), nil, nil, "https://app.example.com")
	for origin, want := range map[string]int{"https://app.example.com": 204, "https://evil.example.com": 403, "http://app.example.com": 403} {
		req := httptest.NewRequest("POST", "http://localhost/x", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("Origin %s: %d, want %d", origin, w.Code, want)
		}
	}
}
