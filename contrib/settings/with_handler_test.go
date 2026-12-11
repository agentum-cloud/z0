// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "github.com/agentum-cloud/z0"

// withHandler is the Option of z0.WithPlugin of a plugin that is h alone, for a test that has no use for the Handler it returns.
func withHandler(h z0.Handler) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: h.Name, Handler: h})
	return o
}
