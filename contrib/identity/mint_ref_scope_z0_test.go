// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// Law: RefScope.mint_cases. A login narrowed to notes:read, api_keys:create and api_keys:activate mints a key with no users:read: the minter
// is the Hook's edge (actor_id), part of the create's own operation, so the token is asked api_keys:create and nothing of users, and the rows
// of user still judge the get of the minter's own record. A body that names actor_id stays a 422 (the module's own refusal).
func TestANarrowedLoginMintsWithNoReadOfUsers(t *testing.T) {
	t.Parallel()
	r := mintRig(t, "", "")
	ann, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET whole = NULL, scopes = 'notes:read api_keys:create api_keys:activate' WHERE kind = 'access'`); err != nil {
		t.Fatal(err)
	}
	out := r.mint(t, acc, keyBody("agent", "notes:read"), 201)
	if out["actor_id"] != ann || s(out, "key") == "" {
		t.Errorf("the key of a login narrowed to the create's own scopes: %v", out)
	}
	r.mint(t, acc, `{"name":"k","actor_id":"`+ann+`","kind":"agent","scopes":"notes:read","audience":"`+resource+`"}`, 422)
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys, want 1", n)
	}
}

// Law: RefScope.mint_cases. Rows that do not let the minter get their own user refuse the mint, whatever the token holds: the rows judge a
// Ref the Hook fills as they judge one the body names (a 400, the answer of an absent target).
func TestRowsThatHideTheMintersUserRefuseTheMint(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, tableOf("api_key", "", allowAllRow), tableOf("note", "", allowAllRow), identity.RigEntry("user", identity.Drop("own-record")))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET whole = NULL, scopes = 'notes:read api_keys:create api_keys:activate users:read' WHERE kind = 'access'`); err != nil {
		t.Fatal(err)
	}
	if out := r.mint(t, acc, keyBody("agent", "notes:read"), 400); out["code"] != "unknown_reference" {
		t.Errorf("a mint the rows of user hide: %v", out)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys, want none", n)
	}
}
