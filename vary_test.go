// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// The answers that depend on Accept say so with Vary: Accept: the record and the problems of the router (rest), and /mcp, which the
// SDK refuses with 400 unless Accept lists both application/json and text/event-stream. The answers that do not look at Accept
// (the refusals of the Host and Origin check and of the authentication pipeline, the metadata documents) are the same for every
// Accept and carry no Vary: this test pins both, so a Vary on one is a decision and not a slip.
func TestVaryAcceptIsOnTheAnswersThatDependOnAccept(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	do := func(method, path, host string, hdr ...string) (vary []string, code int) {
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Host = host
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Add(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		return w.Header().Values("Vary"), w.Code
	}
	json := []string{"Content-Type", "application/json", "Authorization", "Bearer both"}
	for _, c := range []struct {
		what         string
		method, path string
		host         string
		hdr          []string
		code         int
		vary         bool
	}{
		{"the list", "GET", "/memos", "localhost", bearerOf("rest"), 200, true},
		{"the router's 404", "GET", "/nothing", "localhost", bearerOf("rest"), 404, true},
		{"/mcp without the Accept it needs", "POST", "/mcp", "localhost", json, 400, true},
		{"/mcp with it", "POST", "/mcp", "localhost", append([]string{"Accept", "application/json, text/event-stream"}, json...), 400, true}, // 400: no JSON-RPC body
		{"invalid_host", "GET", "/memos", "evil.example", nil, 403, false},
		{"invalid_origin", "POST", "/memos", "localhost", []string{"Origin", "https://evil.example"}, 403, false},
		{"401", "GET", "/memos", "localhost", nil, 401, false},
		{"400 of the Authorization header", "GET", "/memos", "localhost", []string{"Authorization", "Bearer a b"}, 400, false},
		{"503 of the verifier", "GET", "/memos", "localhost", bearerOf("down"), 503, false},
		{"500 of the verifier", "GET", "/memos", "localhost", bearerOf("panic"), 500, false},
		{"the metadata", "GET", "/.well-known/oauth-protected-resource", "localhost", nil, 200, false},
		{"the metadata of /mcp", "GET", "/.well-known/oauth-protected-resource/mcp", "localhost", nil, 200, false},
	} {
		vary, code := do(c.method, c.path, c.host, c.hdr...)
		if code != c.code || slices.Contains(vary, "Accept") != c.vary {
			t.Errorf("%s: %d (want %d), Vary %q (want Accept: %v)", c.what, code, c.code, vary, c.vary)
		}
	}
}
