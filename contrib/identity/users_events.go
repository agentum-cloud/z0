// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"github.com/agentum-cloud/z0"
)

// The handler writes the resource user through the engine (z0.Do of the handler for the person the write is for), so each write leaves the outbox
// rows of the handlers that match it, in the transaction of the write: a sign-up and a CreateUser (a create), an address verified or changed, a
// credential change and a second factor confirmed or removed (the actions proof, change, confirm_factor and remove_factor). A write of a script
// with no app (AddUser, ResetSecondFactor, `init --owner`) leaves none.

// markFactor makes the action confirm_factor (on) or remove_factor of a user, in the handler's Do for the person userID: the write of the user that
// goes with the row of mfa confirmed or deleted in the same transaction, so the outbox tells it. The copy of "a factor is on"
// (mfa_confirmed_at) is the database's, written by the trigger of that row (identity.mfa_summary), never here.
func markFactor(dtx z0.Tx, userID string, on bool) error {
	if on {
		return actUser(dtx, userID, userActionConfirmAuthenticator, nil)
	}
	return actUser(dtx, userID, userActionRemoveAuthenticator, nil)
}
