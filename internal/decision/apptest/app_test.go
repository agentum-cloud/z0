// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"github.com/agentum-cloud/z0"
)

// tablesOpts is what [decisions] is given. Owners and Scopes are a temporary shim of 18.45 phase 1: the owners come from Z0_OWNER, the
// scope names from the schemas; phase 2 deletes this file's helpers with their callers.
type tablesOpts struct {
	Owners []string
	Seed   [][]byte
}

// A tablesOption is an option of [decisions], as contrib/policy's CatalogueOption was.
type tablesOption func(*tablesOpts)

func withOwners(ids ...string) tablesOption {
	return func(o *tablesOpts) { o.Owners = append(o.Owners, ids...) }
}

func withSeed(data []byte) tablesOption { return func(o *tablesOpts) { o.Seed = [][]byte{data} } }

// decisions is what contrib/policy.Decisions does: the schemas as they are and [z0.WithDecisionTables] (a shim), with [z0.WithSeed].
func decisions(app []z0.Interface, opts ...tablesOption) ([]z0.Interface, []z0.Option, error) {
	var o tablesOpts
	for _, f := range opts {
		f(&o)
	}
	out := []z0.Option{z0.WithDecisionTables(o.Owners)}
	for _, d := range o.Seed {
		out = append(out, z0.WithSeed(d))
	}
	return app, out, nil
}
