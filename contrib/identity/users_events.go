// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The module writes the resource user through the engine (z0.Do of its handler for the person the write is for), so each write leaves the outbox
// rows of the handlers that match it, in the transaction of the write: a sign-up and a CreateUser (a create), an address verified or changed, a
// credential change and a second factor confirmed or removed (the actions proof, change and factor). A write of a script with no app (AddUser,
// ResetSecondFactor, `init --owner`) leaves none.

// markFactor sets mfa_confirmed_at of a user to the instant of the Do (on) or clears it, in the module's Do for the person userID (the action
// factor): the write of the user that goes with the row of identity.mfa confirmed or deleted in the same transaction. It writes nothing when the field is
// already so.
func (m *Module) markFactor(ctx context.Context, dtx z0.Tx, userID string, on bool) error {
	var have *time.Time
	err := dtx.SQL().QueryRow(ctx, `SELECT mfa_confirmed_at FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&have)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var at any // nil clears it
	if on {    // the instant the factor was confirmed at (the row of identity.mfa the same transaction just wrote)
		var c time.Time
		if err := dtx.SQL().QueryRow(ctx, `SELECT confirmed_at FROM identity.mfa WHERE user_id = $1`, userID).Scan(&c); err != nil {
			return err
		}
		if have != nil && have.Equal(c) { // a mark an earlier factor left (a reset not yet collected) is replaced
			return nil
		}
		at = c.UTC().Format(time.RFC3339Nano)
	} else if have == nil {
		return nil
	}
	return actUser(dtx, userID, "factor", map[string]any{"mfa_confirmed_at": at})
}
