// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc_test

import (
	"context"
	"log"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// A Keycloak realm: a token of the app's own login client (azp "web") is the person's login, judged by the rows alone, and every other token is held
// to its scopes; the roles of the realm become names a rule reads, under a prefix outside the catalogue (a role is never a scope name).
func Example() {
	const issuer = "https://idp.example.com/realms/acme"
	verify, err := oidc.New(context.Background(), issuer, oidc.WithLoginClient("web"), oidc.WithClaims(
		func(claims map[string]any, p z0.Principal) (z0.Principal, error) {
			access, _ := claims["realm_access"].(map[string]any)
			roles, _ := access["roles"].([]any)
			for _, r := range roles {
				if s, ok := r.(string); ok {
					p.Scopes = append(p.Scopes, "role:"+s)
				}
			}
			return p, nil
		}))
	if err != nil {
		log.Fatal(err)
	}
	_ = z0.WithAuth("https://api.example.com", verify, issuer) // the option of z0.New or z0.Run
}
