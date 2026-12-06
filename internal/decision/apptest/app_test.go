// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// A tablesOption is an option of [decisions], as contrib/policy's CatalogueOption was.
type tablesOption func(*decision.Options)

func withOwners(ids ...string) tablesOption {
	return func(o *decision.Options) { o.Owners = append(o.Owners, ids...) }
}

func withSeed(data []byte) tablesOption { return func(o *decision.Options) { o.Seed = [][]byte{data} } }

// decisions is what contrib/policy.Decisions does: the schemas as they are and the option of [z0.WithDecisionTables], with [z0.WithSeed].
func decisions(app []z0.Interface, opts ...tablesOption) ([]z0.Interface, []z0.Option, error) {
	var o decision.Options
	for _, f := range opts {
		f(&o)
	}
	out := []z0.Option{z0.WithDecisionTables(o.Owners, o.Scopes...)}
	for _, d := range o.Seed {
		out = append(out, z0.WithSeed(d))
	}
	return app, out, nil
}
