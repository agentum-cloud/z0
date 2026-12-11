// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"net/http"

	"github.com/agentum-cloud/z0"
)

// withHandler is the Option of z0.WithPlugin of a plugin that is h alone, for a test that has no use for the Handler it returns.
func withHandler(h z0.Handler) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: h.Name, Handler: h})
	return o
}

// withSettings is the Option of the plugin "shop", whose settings (every key begins with "shop.") are s.
func withSettings(s ...z0.AnySetting) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "shop", Settings: s})
	return o
}

// withPublic is the Option of a plugin that serves h at the paths with no token.
func withPublic(h http.Handler, paths ...string) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "public", Public: h, PublicPaths: paths})
	return o
}
