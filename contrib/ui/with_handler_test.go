// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"net/http"
	"strings"

	"github.com/agentum-cloud/z0"
)

// withHandler is the Option of z0.WithPlugin of a plugin that is h alone, for a test that has no use for the Handler it returns.
func withHandler(h z0.Handler) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: h.Name, Handler: h})
	return o
}

// withPublic is the Option of a plugin that serves h at the paths with no token, for GET and for POST: a public Route of each.
func withPublic(h http.Handler, paths ...string) z0.Option {
	var rs []z0.Route
	for _, p := range paths {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			id := strings.ToLower(method) + "_" + strings.Trim(strings.NewReplacer("/", "_", "-", "_", ".", "_").Replace(p), "_")
			rs = append(rs, z0.Route{Method: method, Path: p, ID: id, Public: true, Handler: h})
		}
	}
	_, o := z0.WithPlugin(z0.Plugin{Name: "public", Routes: rs})
	return o
}
