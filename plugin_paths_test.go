// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"strings"
	"testing"
)

// W5-S S8: the ties of PublicAuthorization and CrossOrigin are to the plugin's own paths. A plugin that names the public path of another in
// either is refused (exit 2); its own paths, and a CrossOrigin path nobody serves publicly, still start.
func TestAPluginTiesOnlyItsOwnPublicPaths(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	a := func() Option {
		_, o := WithPlugin(Plugin{Name: "a", Public: h, PublicPaths: []string{"/a/token"}})
		return o
	}
	for name, c := range map[string]struct {
		b    Plugin
		want string // "" starts
	}{
		"own authorization": {Plugin{Name: "b", Public: h, PublicPaths: []string{"/b/token"}, PublicAuthorization: []string{"/b/token"}}, ""},
		"own cross":         {Plugin{Name: "b", Public: h, PublicPaths: []string{"/b/token"}, CrossOrigin: []string{"/b/token"}}, ""},
		"cross of nobody":   {Plugin{Name: "b", CrossOrigin: []string{"/me"}}, ""},
		"authorization of the other": {Plugin{Name: "b", Public: h, PublicPaths: []string{"/b/token"}, PublicAuthorization: []string{"/a/token"}},
			`the PublicAuthorization "/a/token" is a PublicPaths of "a"`},
		"cross of the other": {Plugin{Name: "b", CrossOrigin: []string{"/a/token"}}, `the CrossOrigin "/a/token" is a PublicPaths of "a"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, b := WithPlugin(c.b)
			code, _, e := ddlOf([]Interface{Scrap{}}, a(), b)
			if (code == 0) != (c.want == "") || !strings.Contains(e, c.want) {
				t.Errorf("ddl exits %d: %q, want %q", code, e, c.want)
			}
		})
	}
}
