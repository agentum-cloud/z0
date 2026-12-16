// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The module adds and rotates keys as itself and reads their private keys through core, so the app must have written its rows: the start of a
// provider's app refuses to run without a row of signing_key for the create, the rotate, the retire the rotate queues and the get, and names each
// that is missing (and no other).
func TestTheStartNamesTheSigningKeyRowsTheAppLacks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		actions string
		missing []string
	}{
		"none":      {"", []string{"create", "rotate", "retire", "get"}},
		"no retire": {`"create","rotate","get"`, []string{"retire"}},
		"no rotate": {`"create","retire","get"`, []string{"rotate"}},
		"no create": {`"rotate","retire","get"`, []string{"create"}},
		"no get":    {`"create","rotate","retire"`, []string{"get"}},
		"all":       {moduleKeysActions, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := newDB(t, nil)
			m := provider(t, pool, "https://id.example.com")
			verify := noTokens
			app, err := NewApp(m.Resources(), append([]z0.Option{m.Plugin()}, z0.WithSeed([]byte(ShippedSeed(nil, nil, moduleSigns(c.actions)))), z0.WithPool(pool),
				z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
			if app != nil {
				app.Close()
			}
			if c.missing == nil {
				if err != nil {
					t.Fatalf("the start with every row: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("the start with a row missing was not refused")
			}
			for _, op := range []string{"create", "rotate", "retire", "get"} {
				named := strings.Contains(err.Error(), "table of signing_key admits it to "+op)
				want := false
				for _, m := range c.missing {
					want = want || m == op
				}
				if named != want {
					t.Errorf("%s named: %v, want %v: %v", op, named, want, err)
				}
			}
		})
	}
}
