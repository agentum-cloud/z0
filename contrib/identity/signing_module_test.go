// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The module adds and rotates keys as itself, so the app must have written its rows: the start of a provider's app refuses to run without
// a row of signing_key for the create, the rotate and the retire the rotate queues, and names each that is missing (and no other).
func TestTheStartNamesTheSigningKeyRowsTheAppLacks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		actions string
		missing []string
	}{
		"none":      {"", []string{"create", "rotate", "retire", "rewrap"}},
		"no retire": {`"create","rotate","rewrap"`, []string{"retire"}},
		"no rotate": {`"create","retire","rewrap"`, []string{"rotate"}},
		"no create": {`"rotate","retire","rewrap"`, []string{"create"}},
		"no patch":  {`"create","rotate","retire"`, []string{"rewrap"}},
		"all":       {moduleKeysActions, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := newDB(t, nil)
			m := provider(t, pool, "https://id.example.com")
			verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
			app, err := z0.New(m.Resources(), append([]z0.Option{m.Plugin()}, z0.WithSeed([]byte(`[`+grantEntry+`,`+keysEntry(c.actions)+`]`)), z0.WithPool(pool),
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
			for _, op := range []string{"create", "rotate", "retire", "rewrap"} {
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
