// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package policy is the old door to the decision tables, kept so that an app that calls it still builds: core declares the three
// decision resources and judges every resource by the permission table in force of it, and this package only passes its options to
// [z0.WithDecisionTables]. Experimental; it goes when core seeds and serves evaluate itself.
package policy

import (
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"
)

// A CatalogueOption changes what [Decisions] wires.
type CatalogueOption func(*options)

type options struct {
	owners, scopes []string
	seedFile       string
}

// WithSeedFile names the file of the first permission tables of the app's own resources, read at Decisions and given to [z0.WithSeed].
// ponytail: a shim until its 7 example callers read the file and call z0.WithSeed (15.7 S04 item 2, next phase).
func WithSeedFile(path string) CatalogueOption {
	return func(o *options) { o.seedFile = path }
}

// WithOwners names the actor ids the first tables let manage the decision tables (see [z0.WithDecisionTables]).
func WithOwners(ids ...string) CatalogueOption {
	return func(o *options) { o.owners = append(o.owners, ids...) }
}

// WithScopes declares scopes no operation names, which a $request.scopes cell may then test (see [z0.WithDecisionTables]).
func WithScopes(names ...string) CatalogueOption {
	return func(o *options) { o.scopes = append(o.scopes, names...) }
}

// Decisions returns the schemas of app as they are (core declares Decision, DecisionVersion and DecisionApproval for every app) and
// the option that wires the first tables, `policy force-activate` and POST /decisions/{id}/evaluate.
func Decisions(app []z0.Interface, opts ...CatalogueOption) ([]z0.Interface, []z0.Option, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	wired := []z0.Option{z0.WithDecisionTables(o.owners, o.scopes...)}
	if o.seedFile != "" {
		seed, err := os.ReadFile(o.seedFile)
		if err != nil {
			return nil, nil, fmt.Errorf("policy: the seed file: %w", err)
		}
		wired = append(wired, z0.WithSeed(seed))
	}
	return app, wired, nil
}
