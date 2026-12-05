// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package apptest holds the tests of the decision tables that need an assembled app (z0.New, httptest) besides the engine's names: a
// test package above the root, so that internal/decision's own tests never import it.
package apptest

import (
	"errors"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// assemble is z0.New of schemas and opts, with the judge the root built for the app (nil when it failed before).
func assemble(schemas []z0.Interface, opts ...z0.Option) (*z0.App, *decision.Judge, error) {
	var j *decision.Judge
	decision.Assembled = func(built *decision.Judge) { j = built }
	defer func() { decision.Assembled = nil }()
	app, err := z0.New(schemas, opts...)
	return app, j, err
}

// appOf is the app a table of schemas is checked against, with the scopes a module declares: the resources z0.New makes of schemas,
// core's three decision resources among them.
func appOf(schemas []z0.Interface, scopes ...string) (decision.App, error) {
	app, j, err := assemble(schemas, z0.InMemory(), z0.WithDecisionTables(nil, "", scopes...))
	if app != nil {
		app.Close()
	}
	if err == nil && j == nil {
		err = errors.New("z0.New built no judge")
	}
	if err != nil {
		return decision.App{}, err
	}
	return j.App(), nil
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
