// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The module writes the table users by its own SQL, which core does not see, so each of its writes leaves the outbox rows of the handlers that
// match the resource `user` itself, in the transaction of the write, with z0.Wrote (SET2 S11, trial T8): a sign-up and a CreateUser (a create), an
// address verified or changed and a second factor confirmed or removed (a patch). The wrote analyzer of internal/z0vet lists the statements.
// A module with no wrote (AddUser, ResetSecondFactor, `init --owner`: a script with no app in its context) leaves none.

// wroteUser leaves the rows of a write of the user id: op, old the record before it as to_jsonb gave it (nil for a create), actor the user the
// write is for when ctx has no principal. z0.Wrote reads the new record from tx itself.
func (m *Module) wroteUser(ctx context.Context, tx pgx.Tx, op z0.Op, id string, old []byte, actor string) error {
	if m.wrote == nil {
		return nil
	}
	req := z0.Request{Resource: "user", Op: op, New: map[string]any{"id": id}, Actor: actor}
	if old != nil {
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber() // the version stays an integer
		if err := dec.Decode(&req.Old); err != nil {
			return err
		}
	}
	return m.wrote(ctx, tx, req)
}

// markFactor sets mfa_confirmed_at of a user to now() (on) or to NULL, in tx, with the rows of a patch of the user: the write that goes with the
// row of identity.mfa that was confirmed or deleted in the same transaction. It writes nothing when the field is already so.
func (m *Module) markFactor(ctx context.Context, tx pgx.Tx, userID string, on bool) error {
	var old []byte
	err := tx.QueryRow(ctx, `WITH o AS (SELECT to_jsonb(u) AS j FROM users u WHERE id = $1)
		UPDATE users SET mfa_confirmed_at = CASE WHEN $2 THEN now() END, version = version + 1, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL AND (mfa_confirmed_at IS NULL) = $2 RETURNING (SELECT j FROM o)`, userID, on).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.wroteUser(ctx, tx, z0.OpPatch, userID, old, userID)
}
