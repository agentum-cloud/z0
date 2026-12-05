// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

// Package apptest holds the tests of the decision tables that need an assembled app (z0.New, httptest) besides the engine's names: a
// test package above the root, so that internal/decision's own tests never import it.
package apptest

import (
	_ "unsafe" // for go:linkname

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// resources is the root's own: the resources of schemas and core's three decision resources, linked, as z0.New makes them. It is
// reached by name so that the root exports nothing for a test.
//
//go:linkname resources github.com/agentum-cloud/z0.resources
func resources(schemas []z0.Interface) ([]model.Resource, error)

// appOf is the app a table of schemas is checked against, with the scopes a module declares.
func appOf(schemas []z0.Interface, scopes ...string) (decision.App, error) {
	rs, err := resources(schemas)
	if err != nil {
		return decision.App{}, err
	}
	return decision.AppOf(rs, scopes...), nil
}

// A tablesOption is an option of [decisions], as contrib/policy's CatalogueOption was.
type tablesOption func(*decision.Options)

func withOwners(ids ...string) tablesOption {
	return func(o *decision.Options) { o.Owners = append(o.Owners, ids...) }
}

func withSeedFile(path string) tablesOption { return func(o *decision.Options) { o.SeedFile = path } }

func withScopes(names ...string) tablesOption {
	return func(o *decision.Options) { o.Scopes = append(o.Scopes, names...) }
}

// decisions is what contrib/policy.Decisions does: the schemas as they are and the option of [z0.WithDecisionTables].
func decisions(app []z0.Interface, opts ...tablesOption) ([]z0.Interface, []z0.Option, error) {
	var o decision.Options
	for _, f := range opts {
		f(&o)
	}
	return app, []z0.Option{z0.WithDecisionTables(o.Owners, o.SeedFile, o.Scopes...)}, nil
}
