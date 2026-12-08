// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrInvalidPassword is what [AddUser] returns for a password under 8 characters, over 1,024 bytes or among the most common ones.
var ErrInvalidPassword = errors.New("identity: " + passwordRule)

// AddUser makes a user with a verified address and a password, with no sign-up and no mail: the first person of a closed application (the
// command z0identity user add calls it). The user and the password are written in one statement, like a sign-up's. It writes through pool,
// so whoever holds the database credentials may call it: the same door as `policy force-activate`. ErrInvalidEmail, ErrInvalidPassword
// and ErrEmailTaken are its refusals.
func AddUser(ctx context.Context, pool *pgxpool.Pool, email, password string) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	if !passwordOK(password) {
		return Account{}, ErrInvalidPassword
	}
	m := &Module{pool: pool, hash: newHasher()} // the two parts a user write uses
	hash, err := m.hash.make(ctx, password)
	if err != nil {
		return Account{}, err
	}
	id, made, err := m.insertUser(ctx, email, key, hash, true) // the script's statement: no app in ctx, no engine, no event (the CLI moves with its own App)
	if err != nil {
		return Account{}, err
	}
	if !made {
		return Account{}, ErrEmailTaken
	}
	return Account{ID: id, Email: email, EmailKey: key}, nil
}
