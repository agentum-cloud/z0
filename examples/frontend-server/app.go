// Package frontend is the app behind server.ts, the front end of docs/frontend.md: one resource, and contrib/identity as the provider that signs
// people in. The test beside it runs the two together.
package frontend

import (
	"context"
	_ "embed"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// Note belongs to whoever wrote it: the row `own` of seed.json.
type Note struct{ z0.Schema }

// Fields lists the fields of a note.
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(1000)} }

// Seed is the first data of the app: who may do what with a note, the client that server.ts is, and the one person (by id) who makes its secret. The
// other resources of the module need tables too: contrib/identity/testdata/tables.json is a set to begin with.
//
//go:embed seed.json
var Seed []byte

// Options is the app at address, the one people and the front end's server use: the API and the issuer of the tokens. It needs a key encryption key too
// (z0.WithKeyEncryptionKey): the module keeps signing keys.
func Options(ctx context.Context, pool *pgxpool.Pool, address string, more ...identity.Option) ([]z0.Interface, []z0.Option, *identity.Identity, error) {
	schemas := []z0.Interface{Note{}}
	scopes, err := z0.Scopes(schemas)
	if err != nil {
		return nil, nil, nil, err
	}
	id, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: address, Issuer: address}, append(more, identity.WithScopes(scopes...))...)
	if err != nil {
		return nil, nil, nil, err
	}
	return schemas, []z0.Option{id.Plugin(), z0.WithPool(pool), z0.WithAuth(address, id.Verify, id.Issuer())}, id, nil
}
