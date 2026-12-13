// Command oidc-keycloak is a z0 app whose tokens come from Keycloak: the orders of a tenant, read and written by the members of that
// tenant, each operation needing its scope.
package main

import (
	"context"
	_ "embed"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// Order is an order of one organisation. Who may read and write it is the table of seed.json: a member of its org (a Membership)
// whose token holds orders:read for a get, orders:list for a list and the name of each write (orders:create, orders:patch, ...) for it: the
// check of the token is z0's, one name for each operation. The rows also test orders:read and orders:write, the name Scopes() declares.
type Order struct{ z0.Schema }

// Scopes declares orders:write, which no operation of the resource names, so a row of seed.json may test it.
func (Order) Scopes() []string { return []string{"orders:write"} }

// Fields lists the fields of an order.
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100),
		z0.String("org").MaxLen(100).Immutable().Filter(),
	}
}

// Membership says that the user user_id (the sub of their token) belongs to the org. The app writes it, through its API; copying a
// claim of the IdP into it is the app's job, no row reads a claim.
type Membership struct{ z0.Schema }

// Fields lists the fields of a membership.
func (Membership) Fields() []z0.Field {
	return []z0.Field{
		z0.String("user_id").MaxLen(100).Filter().NotEdge().Comment("The sub of the user's token at Keycloak. Not an edge: the id of an account in another system, which this app holds no table of."),
		z0.String("org").MaxLen(100).Filter(),
	}
}

//go:embed seed.json
var seed []byte

// schemas and options are the whole app; main adds the verifier of Keycloak.
var schemas = []z0.Interface{Order{}, Membership{}}

func options(verify z0.Verifier, resource, issuer string) []z0.Option {
	return []z0.Option{
		z0.WithAuth(resource, verify, issuer),
		z0.WithSeed(seed),
	}
}

func main() {
	issuer := env("Z0_ISSUER", "http://localhost:8180/realms/z0")
	resource := env("Z0_RESOURCE", "http://localhost:8181") // the audience of the tokens (realm.json), and the address of the app
	if os.Getenv("Z0_LISTEN") == "" && os.Getenv("PORT") == "" {
		_ = os.Setenv("Z0_LISTEN", "127.0.0.1:8181") // not 8080: another program often holds it
	}
	verify, err := oidc.New(context.Background(), issuer) // reads <issuer>/.well-known/openid-configuration: Keycloak must be up
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(schemas, options(verify, resource, issuer)...)
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
