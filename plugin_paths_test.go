// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"strings"
	"testing"
)

// W5-S S8, in the Route world (G3): the flags of a route (Public, Authorization, CrossOrigin) belong to the route that declares them, and no plugin
// can take the path of another. A (Method, Path) or an ID given by two plugins, and a bearer route on the public path of another plugin, are
// refused at the start (exit 2), the text naming both plugins; each plugin's own routes, public and bearer, still start.
func TestAPluginRoutesAreItsOwn(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	token := Route{Method: "POST", Path: "/a/token", ID: "a_token", Public: true, Authorization: true, CrossOrigin: true, Handler: h}
	plug := func(name string, rs ...Route) Option {
		_, o := WithPlugin(Plugin{Name: name, Routes: rs})
		return o
	}
	for name, c := range map[string]struct {
		b    Route
		want string // "" starts
	}{
		"own route":           {Route{Method: "POST", Path: "/b/token", ID: "b_token", Public: true, Authorization: true, CrossOrigin: true, Handler: h}, ""},
		"own bearer route":    {Route{Method: "GET", Path: "/b/me", ID: "b_me", Handler: h}, ""},
		"path of the other":   {Route{Method: "POST", Path: "/a/token", ID: "b_token", Public: true, Authorization: true, CrossOrigin: true, Handler: h}, "route POST /a/token is given twice (by a, b)"},
		"ID of the other":     {Route{Method: "POST", Path: "/b/token", ID: "a_token", Public: true, Handler: h}, `route ID "a_token" is given twice (by a, b)`},
		"bearer on the other": {Route{Method: "GET", Path: "/a/token", ID: "b_token", Handler: h}, "public or behind the token, never both"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, _, e := ddlOf([]Interface{Scrap{}}, plug("a", token), plug("b", c.b))
			if (code == 0) != (c.want == "") || !strings.Contains(e, c.want) {
				t.Errorf("ddl exits %d: %q, want %q", code, e, c.want)
			}
		})
	}
}
