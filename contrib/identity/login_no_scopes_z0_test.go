// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// A module made with no WithScopes names no scope and checks none: a person's login still reads their own user and makes a key (the rows
// admit a direct person, not a scope name).
func TestALoginWithNoWithScopesReadsItsOwnUserAndMakesAKey(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil)
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := z0.New(m.Resources(), append(append([]z0.Option{m.Plugin()}, z0.WithPool(pool), z0.WithAuth(resource, withOwner(m.Verify), m.Issuer())), seedFor(m)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	r := &tokRig{pool: pool, m: m, app: app, srv: httptest.NewServer(app)}
	t.Cleanup(r.srv.Close)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	if c, out, _ := r.do(t, "GET", "/users/"+id, access, ""); c != 200 {
		t.Errorf("a login with no scope names reads its own user: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/auth/keys", access, `{"name":"k","kind":"agent","scopes":["identity:keys"],"audience":["`+resource+`"]}`); c != 201 {
		t.Errorf("a login with no scope names makes a key: %d %v", c, out)
	}
}
