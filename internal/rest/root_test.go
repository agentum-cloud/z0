// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http/httptest"
	"testing"
)

// Root is the base and what was taken off the path in this program, and only a path: what a browser reads as another host counts for nothing, nor does
// a request line that does not end in the path (a rewrite), which says nothing of a prefix.
func TestRootIsNeverAnotherHost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ base, sent, path, want string }{
		{"", "/app/x?y=1", "/app/x", ""},
		{"/base", "/app/x", "/app/x", "/base"},
		{"", "/in/app/x?y=1", "/app/x", "/in"},
		{"/base", "/in/app/x", "/app/x", "/base/in"},
		{"", "/in%2Fside/app/x", "/app/x", "/in%2Fside"},
		{"/base", "/old/7", "/app/x", "/base"}, // rewritten: not a prefix
		{"", "/app", "/app/x", ""},
		{"/base", "//evil.example/app/x", "/app/x", "/base"},
		{"", `/\evil.example/app/x`, "/app/x", ""},
		{"", "//app/x", "/app/x", ""},
		{"/base", "https://evil.example/app/x", "/app/x", "/base"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RequestURI, r.URL.Path = c.sent, c.path
		if got := Root(c.base, r); got != c.want {
			t.Errorf("Root(%q) of %q served at %q: %q, want %q", c.base, c.sent, c.path, got, c.want)
		}
	}
}
