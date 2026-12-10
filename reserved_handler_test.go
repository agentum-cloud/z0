// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestTheZ0PrefixIsCores (RT83 A4, RT85 Q7): z0_ is core's alone. No WithHandler takes a name z0_..., in an app or a module (the name that
// identity had, z0_identity, included): z0_flow is refused with the tables wired and without them; another name is the app's to take.
func TestTheZ0PrefixIsCores(t *testing.T) {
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
