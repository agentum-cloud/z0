// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A module made with no WithScopes still gives a login the scope names of its own resources and routes (identity.New adds them, W6-IL 3b: one
// action is one scope, so a resource of the module whose names no login holds would be a gap), and never a name of the app's resources: the
// login reads its own user (the whole list is unchecked, the rows judge it), makes a key limited to the module's names, and none with a name of
// the app's Note.
func TestALoginWithNoWithScopesHoldsTheModulesOwnScopesOnly(t *testing.T) {
	t.Parallel()
	r := buildRig(t, rigSpec{bare: true})
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	var stored string
	if err := r.pool.QueryRow(context.Background(), `SELECT scopes FROM token WHERE digest = $1`, z0.DigestOf(access)).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	held := strings.Fields(stored)
	for _, name := range []string{"api_keys:read", "api_keys:list", "api_keys:create", "api_keys:update", "api_keys:patch", "api_keys:delete", "api_keys:activate",
		"passkeys:read", "passkeys:list", "passkeys:delete", "users:read", "sessions:list"} {
		if !slices.Contains(held, name) {
			t.Errorf("a login with no WithScopes does not hold %s: %q", name, stored)
		}
	}
	if s(tk, "scope") != stored {
		t.Errorf("the answer's scope %q is not the row's %q", s(tk, "scope"), stored)
	}
	for _, name := range held {
		if strings.HasPrefix(name, "notes:") || strings.HasPrefix(name, "decisions:") || strings.HasPrefix(name, "outbox_messages:") || name == "identity:keys" {
			t.Errorf("a login with no WithScopes holds %s, a name of the app or of core", name)
		}
	}
	if c, out, _ := r.do(t, "GET", "/users/"+id, access, ""); c != 200 {
		t.Errorf("a login with the module's whole list reads its own user: %d %v", c, out)
	}
	// a key is within its minter's list (the trigger api_keys_minter_check): one of the module's names is made, one of the app's is a 422
	if c, out, _ := r.do(t, "POST", "/api_keys", access, `{"name":"k","kind":"agent","scopes":"api_keys:list passkeys:read","audience":"`+resource+`"}`); c != 201 {
		t.Errorf("a key limited to the module's names: %d %v, want 201", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/api_keys", access, `{"name":"n","kind":"agent","scopes":"notes:read","audience":"`+resource+`"}`); c != 422 {
		t.Errorf("a key with a name of the app's resources: %d %v, want 422", c, out)
	}
}
