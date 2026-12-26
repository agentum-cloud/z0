// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// A module made with a WithScopes of no name has no scope to give and checks none: a person's login still reads their own user (the rows admit a direct
// person, not a scope name), and makes no key: a key's scopes are within its minter's list, which is empty.
func TestALoginWithNoScopesReadsItsOwnUserAndMakesNoKey(t *testing.T) {
	t.Parallel()
	r := buildRig(t, rigSpec{bare: true, opts: []identity.Option{identity.WithScopes()}})
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	if c, out, _ := r.do(t, "GET", "/users/"+id, access, ""); c != 200 {
		t.Errorf("a login with no scope names reads its own user: %d %v", c, out)
	}
	// the login row holds exactly the module's list, which is empty: no key can be within it (the trigger), so the create is a 422
	if c, out, _ := r.do(t, "POST", "/api_keys", access, `{"name":"k","kind":"agent","scopes":"notes:read","audience":"`+resource+`"}`); c != 422 {
		t.Errorf("a login with no scope names makes a key: %d %v, want 422", c, out)
	}
}
