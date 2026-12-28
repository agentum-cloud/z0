// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"

	"github.com/agentum-cloud/z0/internal/engine"
)

// byRequest is the authority of the writes of one request of p from outside, for a test that writes a rule or a flow as its owner does and reads the error
// in Go: each write of its Do is an outermost one, as those of a /batch are. No application has it: z0.As is the code of the program, which writes none.
func byRequest(p Principal) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		ctx, ok := asPrincipal(ctx, p)
		if !ok {
			return nil, false
		}
		ctx, _ = engine.FromOutside(ctx)
		return ctx, true
	}}
}
