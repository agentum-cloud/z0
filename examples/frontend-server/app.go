// Package frontend is the app behind server.ts, the front end of docs/frontend.md: one resource, and contrib/identity as the provider that signs
// people in. The test beside it runs the two together.
package frontend

import (
	"context"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// Note belongs to whoever wrote it, by the rule that the owner of the tests puts in force.
type Note struct{ z0.Schema }

// Fields lists the fields of a note.
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(1000)} }

// Options is the app at address, the one people and the front end's server use: the API and the issuer of the tokens. It starts closed: an owner says who may use the
// notes, and makes the client that server.ts is and its secret (README.md). It needs a key encryption key too
// (z0.WithKeyEncryptionKey): the module keeps signing keys.
func Options(ctx context.Context, address string, more ...identity.Option) ([]z0.Interface, []z0.Option, *identity.Identity, error) {
	id, err := identity.New(ctx, nil, identity.Config{Prefix: "/auth", Resource: address, Issuer: address}, more...)
	if err != nil {
		return nil, nil, nil, err
	}
	return []z0.Interface{Note{}}, []z0.Option{id.Plugin(), z0.WithAuth(address, id.Verify, id.Issuer())}, id, nil
}
