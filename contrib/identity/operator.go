// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// operatorKey is the context key of the operator's writes (a command of z0identity, [AddUser], [AddClient], [SetClient], [RotateClientSecret],
// [ResetSecondFactor]): its value is the actor the writes are made as. Only [operate] sets it, so a request of the API never carries it, whatever
// rows the application wrote for the operator; the Hook of OAuthClient admits the three values only the operator gives (trusted, no PKCE, a
// person ceiling), the secret and the resource server only under it.
type operatorKey struct{}

// operator is who an operator's command acts as: the principal of the command line, a person (a human who holds the database credentials) named
// [operatorActor]. The application writes the rows that let it (docs/identity.md "The rows the module needs"): they are data, a row on
// $request.kind person and $actor.id cli.
func operator() z0.Principal { return z0.Principal{Actor: operatorActor, Kind: z0.KindPerson} }

// operate runs fn in one [z0.Do] of the module's handler for the operator, with the key the Hook of the client admits the operator's writes
// under. The Do is an app's: the module's resources over pool, which no one serves and which starts no module (the command line has no
// application of its own, and holds the database credentials). The rows in force in the database judge every write, as for any request
// (a write of a user by the module's rows, $request.handler), and a refusal is the error of the command, never a write that went round it.
// What the application's own code adds (a Hook on its own User) does not run here: the app holds the module's resources only.
// ponytail: the operator carries the module's mark until 18.2d-2, which gives the operator's writes their own actions and rows.
func operate(ctx context.Context, pool *pgxpool.Pool, fn func(tx z0.Tx) error) error {
	h, opt := reservedHandler(z0.Handler{Name: moduleName})
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), opt)
	if err != nil {
		return err
	}
	defer app.Close()
	return z0.Do(context.WithValue(app.Context(ctx), operatorKey{}, operatorActor), z0.AsHandlerFor(h, operator()), fn)
}

// errNotTheOperator is the refusal of a write by an actor named like the operator that does not carry the operator's key.
var errNotTheOperator = errors.New("the actor " + operatorActor + " is the operator's: only a command of the module writes as it")

// notTheOperator is the first line of the Hook of every resource the operator writes (the user, the client, the grant): the rows that name the
// actor cli are not the guard (they let a request reach the engine), so a write whose actor is named cli and that does not carry the operator's
// key is refused here, whatever the rows say and whoever minted the principal.
func notTheOperator(ctx context.Context, req z0.Request) error {
	if req.Actor == operatorActor && !operating(ctx, req) {
		return errNotTheOperator
	}
	return nil
}

// operating says the write the Hook is judging is the operator's: the key is in ctx and the request is the operator's own.
func operating(ctx context.Context, req z0.Request) bool {
	a, ok := ctx.Value(operatorKey{}).(string)
	return ok && a != "" && req.Actor == a
}
