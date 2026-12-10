// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

// WithReserved is z0.WithHandler for code that may take a name beginning with z0_: core and the contrib modules. The root package sets it
// at init. Go lets only a package whose path is rooted at github.com/agentum-cloud/z0 import this package, so an app cannot reach it:
// who registers a z0_ name is visible in the code that does, and no stack is read.
var WithReserved func(h any) (any, any)

// Reserved calls WithReserved with a z0.Handler (H) and returns its Handler and z0.Option (O).
func Reserved[H, O any](h H) (H, O) {
	r, o := WithReserved(h)
	return r.(H), o.(O)
}
