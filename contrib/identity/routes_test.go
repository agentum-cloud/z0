// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// bearerRoutes is a ServeMux of method patterns with no "/" pattern (18.37): no handler of a route runs here, only the mux's own answers and
// the module's 405, so no database is needed.
func TestBearerRoutesMux(t *testing.T) {
	t.Parallel()
	m := &Module{cfg: Config{Prefix: "/auth"}}
	h := m.bearerRoutes(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(299) })) // 299: next's answer
	for _, tc := range []struct {
		name, method, path string
		code               int
		header             [2]string // a response header and its value ("" when none to see)
	}{
		// the stdlib's redirect to the clean path: a 307 for every method (the toolchain's, not the 301 of older ones)
		{"an unclean path to a route is redirected", "GET", "/auth//mfa", 307, [2]string{"Location", "/auth/mfa"}},
		{"an unclean path to a delete keeps its method", "DELETE", "/auth//sessions", 307, [2]string{"Location", "/auth/sessions"}},
		{"an unclean path to an activate is redirected too", "POST", "/api_keys//x/activate", 307, [2]string{"Location", "/api_keys/x/activate"}},
		{"a session of an id is core's route, next's here", "DELETE", "/auth/sessions/abc", 299, [2]string{}},
		{"an empty id passes to next", "DELETE", "/auth/sessions/", 299, [2]string{}},
		{"an id with a slash passes to next", "DELETE", "/auth/sessions/a/b", 299, [2]string{}},
		{"a path of no route passes to next, unclean or not", "GET", "/notes", 299, [2]string{}},
		{"an unclean path of no route passes to next", "GET", "//notes", 299, [2]string{}},
		{"an activate takes POST only: any other method is next's", "GET", "/api_keys/x/activate", 299, [2]string{}},
		{"the sessions path, other method: only the end of the others is a route here", "GET", "/auth/sessions", 405, [2]string{"Allow", "DELETE"}},
		{"the mfa path, other method", "PUT", "/auth/mfa", 405, [2]string{"Allow", "GET, DELETE"}},
		{"an mfa step, other method", "GET", "/auth/mfa/totp/confirm", 405, [2]string{"Allow", "POST"}},
		{"keys, other method", "GET", "/auth/keys", 405, [2]string{"Allow", "POST"}},
		{"an unknown path under a route's prefix is next's", "GET", "/auth/mfa/other", 299, [2]string{}},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code || tc.header[0] != "" && w.Header().Get(tc.header[0]) != tc.header[1] {
			t.Errorf("%s: %s %s: %d %v", tc.name, tc.method, tc.path, w.Code, w.Header())
		}
		if tc.code == 405 && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/problem+json") {
			t.Errorf("%s: the 405 is not problem+json: %v", tc.name, w.Header())
		}
	}
}

// A method pattern GET matches HEAD (RFC 9110 9.3.2): HEAD on GET /mfa reaches the handler and answers as GET does (here 401, no
// token), not a 405 and not next. (GET /sessions is core's list since G3, no route here.)
func TestHeadAnswersLikeGet(t *testing.T) {
	t.Parallel()
	m := &Module{cfg: Config{Prefix: "/auth"}}
	h := m.bearerRoutes(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(299) }))
	for _, path := range []string{"/auth/mfa"} {
		get, head := httptest.NewRecorder(), httptest.NewRecorder()
		h.ServeHTTP(get, httptest.NewRequest("GET", path, nil))
		h.ServeHTTP(head, httptest.NewRequest("HEAD", path, nil))
		if get.Code != 401 || head.Code != get.Code {
			t.Errorf("%s: GET %d, HEAD %d, want 401 for both", path, get.Code, head.Code)
		}
	}
}

// A { or a } in the Prefix would be read as a wildcard of a pattern: Config.check refuses it (18.37).
func TestPrefixWithBracesRefused(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"/au{th}", "/auth/{id}", "/a}"} {
		if err := (Config{Prefix: p, Resource: "https://api.example.com"}).check(); err == nil {
			t.Errorf("Prefix %q accepted", p)
		}
	}
	if err := (Config{Prefix: "/auth", Resource: "https://api.example.com"}).check(); err != nil {
		t.Errorf("/auth refused: %v", err)
	}
}
