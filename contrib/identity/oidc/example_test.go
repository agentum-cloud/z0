// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc_test

import (
	"context"
	"log"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// A Keycloak realm: the roles of the realm become the scopes a rule reads.
func Example() {
	const issuer = "https://idp.example.com/realms/acme"
	verify, err := oidc.New(context.Background(), issuer, oidc.WithClaims(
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
