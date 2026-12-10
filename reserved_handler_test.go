// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestTheZ0PrefixIsCoresAndItsModules (RT83 A4): an app (this package is one) registers no handler named z0_..., so rows copied from a
// module's seed never pass to a handler of the app's that takes the module's name: z0_identity and z0_flow are refused with the tables wired
// and without them; another name is the app's to take. Identity's own z0_identity is accepted: every app test of contrib/identity starts it.
func TestTheZ0PrefixIsCoresAndItsModules(t *testing.T) {
	t.Parallel()
	schemas := []z0.Interface{dslThing{}, dslOwner{}}
	seed := z0.WithSeed([]byte(dslSeed))
	store, drop := z0.PoolFor(schemas, seed)
	t.Cleanup(drop)
	for _, name := range []string{"z0_identity", "z0_flow"} {
		for tables, opts := range map[string][]z0.Option{"with tables": {store, seed}, "without tables": {store}} {
			_, h := z0.WithHandler(z0.Handler{Name: name})
			if _, err := z0.New(schemas, append(opts, h)...); err == nil || !strings.Contains(err.Error(), "begins with z0_") {
				t.Errorf("%s, %s: New answered %v, want the reserved prefix", name, tables, err)
			}
		}
	}
	_, h := z0.WithHandler(z0.Handler{Name: "app_identity"})
	app, err := z0.New(schemas, store, seed, h)
	if err != nil {
		t.Fatalf("an app's own name: %v", err)
	}
	app.Close()
}
