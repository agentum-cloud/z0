// Command oidc-keycloak is a z0 app whose tokens come from Keycloak: the orders of a tenant, read and written by the users of that
// tenant, each operation needing its scope.
package main

import (
	"context"
	"log"
	"os"
	"slices"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// Order is an order of one organisation. The token says which (the claim org_id) and what its holder may do (the scopes).
type Order struct{ z0.Schema }

// Fields lists the fields of an order.
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100),
		z0.String("org").MaxLen(100).Immutable().Filter(),
	}
}

// Policy is the rule of Order: no token, no org_id claim, no access; orders:read for a get and a list, orders:write for the rest
// (a token short of it is a 403 that names the scope, so the client asks the IdP for it); every operation is scoped to the org of the
// token, so a create of another org's order is refused like a read of one.
func (Order) Policy() z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		p, ok := z0.PrincipalFrom(ctx) // none on stdio: deny
		org, _ := p.Claims["org_id"].(string)
		if !ok || org == "" {
			return z0.Deny(), nil
		}
		need := "orders:write"
		if req.Op == z0.OpGet || req.Op == z0.OpList {
			need = "orders:read"
		}
		if !slices.Contains(p.Scopes, need) {
			return z0.Decision{}, z0.InsufficientScope(need)
		}
		return z0.Allow(z0.Eq("org", org)), nil
	}
}

func main() {
	issuer := env("Z0_ISSUER", "http://localhost:8180/realms/z0")
	resource := env("Z0_RESOURCE", "http://localhost:8181") // the audience of the tokens (realm.json), and the address of the app
	if os.Getenv("Z0_LISTEN") == "" && os.Getenv("PORT") == "" {
		_ = os.Setenv("Z0_LISTEN", "127.0.0.1:8181") // not 8080: another program often holds it
	}
	if os.Getenv("DATABASE_URL") == "" && os.Getenv("Z0_STORE") == "" {
		_ = os.Setenv("Z0_STORE", "memory")
	}
	verify, err := oidc.New(context.Background(), issuer) // reads <issuer>/.well-known/openid-configuration: Keycloak must be up
	if err != nil {
		log.Fatal(err)
	}
	z0.Run([]z0.Interface{Order{}}, z0.WithAuth(resource, verify, issuer))
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
