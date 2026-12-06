// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "context"

// withSpy tells f of each request the rule of resource is asked, before the rule answers: a test double that records, as identity's Spy;
// the rows alone answer. Spies of several resources add up.
func withSpy(resource string, f func(context.Context, Request)) Option {
	return func(c *config) {
		was := c.spy
		c.spy = func(ctx context.Context, req Request) {
			if was != nil {
				was(ctx, req)
			}
			if req.Resource == resource {
				f(ctx, req)
			}
		}
	}
}
