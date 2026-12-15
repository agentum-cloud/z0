// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The module writes the resource user through the engine (z0.Do of its handler for the person the write is for), so each write leaves the outbox
// rows of the handlers that match it, in the transaction of the write: a sign-up and a CreateUser (a create), an address verified or changed, a
// credential change and a second factor confirmed or removed (the actions proof, change, confirm_factor and remove_factor). A write of a script
// with no app (AddUser, ResetSecondFactor, `init --owner`) leaves none.

// markFactor makes the action confirm_factor (on) or remove_factor of a user, in the module's Do for the person userID: the write of the user that
// goes with the row of identity.mfa confirmed or deleted in the same transaction (the Hook of the user stamps or clears mfa_confirmed_at, the one copy
// of "a factor is on"). A removal writes nothing when no factor is on (identity.factor_on).
func (m *Module) markFactor(ctx context.Context, dtx z0.Tx, userID string, on bool) error {
	var have bool
	err := dtx.SQL().QueryRow(ctx, `SELECT identity.factor_on(id) FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&have)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if on {
		return actUser(dtx, userID, "confirm_factor", nil)
	}
	if !have {
		return nil
	}
	return actUser(dtx, userID, "remove_factor", nil)
}
