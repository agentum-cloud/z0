// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

func TestTheOwnClientIsMadeOnce(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"first", "later", "together"} {
		t.Run(when, func(t *testing.T) {
			pool := identity.NewDB(t, nil)
			start := func(opts ...identity.Option) error {
				m, err := identity.New(t.Context(), pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: resource}, opts...)
				if err != nil {
					return err
				}
				defer m.Close()
				app, err := identity.NewApp(nil, m.Plugin(), z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()))
				if err == nil {
					app.Close()
				}
				return err
			}
			if when != "first" {
				if err := start(identity.WithOwnClient("previous"), identity.WithPagesClient("web")); err != nil {
					t.Fatal(err)
				}
				if n := clientsWhere(t, pool, "true"); n != 0 {
					t.Fatalf("WithPagesClient made %d clients", n)
				}
			}
			own := identity.WithOwnClient("web")
			ends := make(chan error, 2)
			for range 2 {
				if when == "together" {
					go func() { ends <- start(own) }()
				} else {
					ends <- start(own)
				}
			}
			for range 2 {
				if err := <-ends; err != nil {
					t.Error(err)
				}
			}
			if n := clientsWhere(t, pool, `client_id='web' AND source='static' AND version=1 AND kind_ceiling='person' AND signup_mode='invitation_only' AND allowed_scopes='openid' AND NOT trusted AND pkce_required AND token_endpoint_auth_method='none'`); n != 1 {
				t.Fatalf("got %d clients as expected, want one", n)
			}
			for _, set := range []string{"name='Renamed here'", "deleted_at=now()"} {
				if _, err := pool.Exec(t.Context(), "UPDATE oauth_clients SET "+set); err != nil {
					t.Fatal(err)
				}
				if err := start(own); err != nil {
					t.Fatal(err)
				}
			}
			if clientsWhere(t, pool, "true") != 1 || clientsWhere(t, pool, "deleted_at IS NOT NULL AND name='Renamed here'") != 1 {
				t.Error("a restart changed a client or made another")
			}
		})
	}
}
