// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// ErrInvalidPassword is what [AddUser] returns for a password under 8 characters, over 1,024 bytes or among the most common ones.
var ErrInvalidPassword = errors.New("identity: " + passwordRule)

// AddUser makes a user with a verified address and a password, with no sign-up and no mail: the first person of a closed application (the
// command z0identity user add calls it). It writes through the engine as the operator ([z0.Do] with the principal of the command line, a
// person named cli): the rows of the application judge the create (a person's row for a create of a user admits it), the Hook of User admits it
// under the module's key, and the create leaves its outbox rows, which name the operator. The password row is written in the same transaction.
// The Do is an app's: the module's resources over pool, judged by the rows in force in the database, so whoever holds the database credentials
// may call it only as far as the rows of the application let the operator; a user the rows refuse is [z0.ErrForbidden], never a user made
// round them. ErrInvalidEmail, ErrInvalidPassword and ErrEmailTaken are its refusals.
func AddUser(ctx context.Context, pool *pgxpool.Pool, email, password string) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	if !passwordOK(password) {
		return Account{}, ErrInvalidPassword
	}
	hash, err := newHasher().make(ctx, password) // before the Do: it can run many times
	if err != nil {
		return Account{}, err
	}
	newID := newUUID()
	var id string
	var made bool
	err = operate(ctx, pool, writeCreate, func(tx z0.Tx) error {
		id, made = "", false
		var e error
		id, made, e = tx.CreateIfAbsentOn("user", "email_key", map[string]any{"id": newID, "email": email, "email_key": key, "email_verified_at": instant(tx)})
		if e != nil || !made {
			return e
		}
		_, e = tx.SQL().Exec(tx.Context(), `INSERT INTO identity.password (user_id, hash, changed_at) VALUES ($1, $2, now())`, id, hash)
		return e
	})
	if err != nil {
		return Account{}, err
	}
	if !made {
		return Account{}, ErrEmailTaken
	}
	return Account{ID: id, Email: email, EmailKey: key}, nil
}
