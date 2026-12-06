// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ownerLookup is what `<app> init --owner ARG` asks ([z0.WithOwnerLookup]): the id of the user ARG names. An address (it holds an "@") is
// matched by its key ([EmailKey]): the live user is the owner when the address is verified and the account is not disabled, and an address
// no user has makes the user, with a verified address, no password and no way in but the email code. Anything else is the id of a user.
// An unverified or disabled user is refused: the owner of the decision tables must be someone who can prove the address.
func (m *Module) ownerLookup(ctx context.Context, arg string) (id string, created bool, err error) {
	var verified, disabled *time.Time
	if strings.Contains(arg, "@") {
		key, err := EmailKey(arg)
		if err != nil {
			return "", false, err
		}
		a, _, ok, err := m.account(ctx, key)
		if err != nil {
			return "", false, err
		}
		if !ok {
			u, err := m.createUser(ctx, arg, true, false) // no event: the first owner is made before any handler can match, and ctx is no app's
			return u.ID, err == nil, err
		}
		id, verified, disabled = a.ID, a.EmailVerifiedAt, a.DisabledAt
	} else {
		found := false
		err = m.serializable(ctx, true, func(tx pgx.Tx) error {
			id, verified, disabled, found = "", nil, nil, false
			e := tx.QueryRow(ctx, `SELECT id::text, email_verified_at, disabled_at FROM users WHERE id::text = $1 AND deleted_at IS NULL`, arg).
				Scan(&id, &verified, &disabled)
			if errors.Is(e, pgx.ErrNoRows) {
				return nil
			}
			found = e == nil
			return e
		})
		if err != nil {
			return "", false, err
		}
		if !found {
			return "", false, fmt.Errorf("no user has the id %q", arg)
		}
	}
	switch {
	case verified == nil:
		return "", false, fmt.Errorf("the address of user %s is not verified: verify it, or name a user whose address is", id)
	case disabled != nil:
		return "", false, fmt.Errorf("user %s is disabled", id)
	}
	return id, false, nil
}
