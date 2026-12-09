// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// WithCrossOrigin: only its exact paths leave a browser of another origin to what serves them; they keep the Host check and the token.
func TestWithCrossOriginLeavesItsExactPathsToTheirHandler(t *testing.T) {
	t.Parallel()
	seen := make(chan string, 16)
	mw := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/me" {
				next.ServeHTTP(w, r)
				return
			}
			_, principal := PrincipalFrom(r.Context())
			if principal != (r.Method != http.MethodOptions) || r.Method == http.MethodOptions && r.Header.Get("Authorization") != "" {
				seen <- "principal or token on " + r.Method
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	public := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	verify := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
	}
	_, ts := memoryApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), WithPublic(public, "/in", "/closed"),
		WithMiddleware(mw), WithCrossOrigin("/in"), WithCrossOrigin("/me"))
	cross := []string{"Origin", "https://spa.example.com", "Sec-Fetch-Site", "cross-site"}
	pre := append([]string{"Access-Control-Request-Method", "POST"}, cross...)
	for _, c := range []struct {
		method, path string
		hdr          []string
		want         int
	}{
		{"POST", "/in", cross, 204},
		{"POST", "/closed", cross, 403},
		{"POST", "/in/", cross, 403},
		{"POST", "/orders", cross, 403},
		{"POST", "/me", cross, 401}, // the token is still needed
		{"POST", "/me", append([]string{"Authorization", "Bearer t"}, cross...), 204},
		{"OPTIONS", "/me", pre, 204},
		{"OPTIONS", "/me", append([]string{"Authorization", "Bearer t"}, pre...), 204},
		{"OPTIONS", "/me", cross, 401}, // no preflight
		{"OPTIONS", "/orders", pre, 401},
	} {
		if code, body := send(t, c.method, ts.URL+c.path, `{}`, "", c.hdr...); code != c.want {
			t.Errorf("%s %s %v: %d, want %d: %s", c.method, c.path, c.hdr, code, c.want, body)
		}
	}
	for len(seen) > 0 {
		t.Error(<-seen)
	}
	for _, path := range []string{"/orders", "/mcp", "/", "x", "/a/../b"} {
		if _, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), InMemory(), WithCrossOrigin(path))...); err == nil || !strings.Contains(err.Error(), "WithCrossOrigin") {
			t.Errorf("%q: %v", path, err)
		}
	}
}
