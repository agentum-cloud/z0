// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"path"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// FuzzPublicFault: a path that routeFault accepts for a public route is a path a module may take, whatever the bytes: it starts with /, is not /, is clean,
// holds no ?, # or %, names no resource and no name of z0, and is not one z0 serves under /.well-known; and the verdict is the same twice.
func FuzzPublicFault(f *testing.F) {
	rs := []model.Resource{{Plural: "orders"}}
	f.Fuzz(func(t *testing.T, p string) {
		err := newConfig([]Option{plugPublic(http.NotFoundHandler(), p)}).routeFault(rs)
		if again := newConfig([]Option{plugPublic(http.NotFoundHandler(), p)}).routeFault(rs); (err == nil) != (again == nil) {
			t.Fatalf("%q: not deterministic", p)
		}
		if err != nil {
			return
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		switch {
		case !strings.HasPrefix(p, "/"), p == "/", path.Clean(p) != p, strings.ContainsAny(p, "?#%"):
			t.Fatalf("%q accepted, but it is not a clean path of its own", p)
		case first == "orders", first == "openapi.json", first == "mcp", first == "batch", first == "healthz", first == "_explorer", first == "catalogue.json":
			t.Fatalf("%q accepted, but it begins with a name of z0 or a resource", p)
		case p == "/.well-known", p == wellKnown, strings.HasPrefix(p, wellKnown+"/"):
			t.Fatalf("%q accepted, but z0 serves it", p)
		}
	})
}
