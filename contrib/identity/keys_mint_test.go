// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A mint outside a Hook has no transaction to read the database's clock in: it is refused and stamps no end, never one from the zero time.
func TestAMintOutsideAHookIsRefused(t *testing.T) {
	t.Parallel()
	rec := map[string]any{}
	if err := (APIKey{}).mint(context.Background(), z0.Principal{Actor: "u"}, rec, string(z0.KindAgent)); err == nil || rec["expires_at"] != nil {
		t.Errorf("a mint outside a Hook: %v, expires_at %v; want an error and no end", err, rec["expires_at"])
	}
}

// The words of a refused scope are for a login whose scopes are known: of a Principal that another verifier made nothing is said, for what it lacks is not known, and of a
// login that may make no key neither, whom core refuses for that. The trigger and core refuse them.
func TestWhatALoginLacksIsSaidOfAKnownLoginAlone(t *testing.T) {
	t.Parallel()
	rec := map[string]any{"scopes": "notes:read", "audience": "https://api.example"}
	at := []string{"https://api.example"}
	for name, c := range map[string]struct {
		p    z0.Principal
		says int
	}{
		"a login of the module":          {z0.Principal{Audience: at, Claims: map[string]any{claimKeyScopes: "notes:list"}}, 1},
		"one with no scope to give":      {z0.Principal{Audience: at, Claims: map[string]any{claimKeyScopes: ""}}, 1},
		"one that has it":                {z0.Principal{Audience: at, Claims: map[string]any{claimKeyScopes: "notes:read"}}, 0},
		"of another verifier":            {z0.Principal{Audience: at, Claims: map[string]any{}}, 0},
		"one held to its scopes":         {z0.Principal{Audience: at, CheckScopes: true, Scopes: []string{"api_keys:create"}}, 1},
		"one of these with no key to it": {z0.Principal{Audience: at, CheckScopes: true, Scopes: []string{"notes:list"}}, 0},
	} {
		if errs := beyondLogin(c.p, rec); len(errs) != c.says {
			t.Errorf("%s: %v, want %d", name, errs, c.says)
		}
	}
}
