// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "github.com/agentum-cloud/z0"

// withHandler is the Option of z0.WithHandler, for a test that has no use for the Handler it returns.
func withHandler(h z0.Handler) z0.Option {
	_, o := z0.WithHandler(h)
	return o
}
