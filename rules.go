// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// spied is rs with c.spy told of each request the rule of a resource is asked, before the rule answers; rs when there is no spy (an app).
func (c config) spied(rs []model.Resource) []model.Resource {
	if c.spy == nil {
		return rs
	}
	out := slices.Clone(rs)
	for i := range out {
		base := out[i].Policy
		out[i].Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			c.spy(ctx, req)
			return base(ctx, rd, req)
		}
	}
	return out
}
