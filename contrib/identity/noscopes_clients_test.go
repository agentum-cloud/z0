// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
)

// New adds no scope of its own: before an application binds the module, and with a WithScopes of no name after it too, it has no scope to give. A client that
// makes itself known and asks for no scope, by a dynamic registration or by a client metadata document (both read by checkMeta, the one function),
// gets every scope the module may give: here the OpenID ones alone, and none of the names of the module's own resources and routes (api_keys:create,
// passkeys:delete, users:delete...), which would let a third party with a person's consent mint keys or delete passkeys.
func TestWithNoScopesAClientThatAsksNoScopeHoldsNoneOfTheModulesNames(t *testing.T) {
	t.Parallel()
	m := provider(t, newDB(t, nil), "https://id.example.com")
	own, err := z0.Scopes(m.Resources())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(own, "api_keys:create") || !slices.Contains(own, "passkeys:delete") {
		t.Fatalf("the names of the module's resources are not derived: %v", own)
	}
	doc := map[string]any{"client_name": "Notes", "redirect_uris": []any{cb}, "token_endpoint_auth_method": "none", "grant_types": []any{"authorization_code", "refresh_token"}}
	for _, cimd := range []bool{false, true} {
		rm, merr := m.checkMeta(doc, cimd)
		if merr != nil {
			t.Fatalf("document %v: %v", cimd, merr)
		}
		if len(rm.scopes) == 0 {
			t.Errorf("document %v: no scope at all, want the OpenID ones", cimd)
		}
		for _, s := range rm.scopes {
			if slices.Contains(own, s) || !slices.Contains(oidcScopes, s) {
				t.Errorf("document %v: the client may hold %s, which is no OpenID scope (%v)", cimd, s, rm.scopes)
			}
		}
	}
}
