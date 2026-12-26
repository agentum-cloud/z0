// Package frontend is the app behind server.ts, the front end of docs/frontend.md: one resource, and contrib/identity as the provider that signs
// people in. The test beside it runs the two together.
package frontend

import (
	"context"
	_ "embed"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// Note belongs to whoever wrote it: the row `own` of seed.json.
type Note struct{ z0.Schema }

// Fields lists the fields of a note.
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(1000)} }

// Seed is the first data of the app: who may do what with a note, the client that server.ts is, and the one person (by id) who makes its secret: the two
// rows that person needs are added to the tables that come with the module, which let nobody do it.
//
//go:embed seed.json
var Seed []byte

// Options is the app at address, the one people and the front end's server use: the API and the issuer of the tokens. It needs a key encryption key too
// (z0.WithKeyEncryptionKey): the module keeps signing keys.
func Options(ctx context.Context, address string, more ...identity.Option) ([]z0.Interface, []z0.Option, *identity.Identity, error) {
	id, err := identity.New(ctx, nil, identity.Config{Prefix: "/auth", Resource: address, Issuer: address}, more...)
	if err != nil {
		return nil, nil, nil, err
	}
	return []z0.Interface{Note{}}, []z0.Option{id.Plugin(), z0.WithAuth(address, id.Verify, id.Issuer())}, id, nil
}
