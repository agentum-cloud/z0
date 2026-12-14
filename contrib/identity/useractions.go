// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// collectedActions are the actions of an administrator the module's handler collects after: enable ends nothing, so it has no garbage.
var collectedActions = []string{"disable", "end_sessions", "factor_reset"}

// matchOffboard is the Match of the module's handler: a write of the resource user that is one of the actions it collects after.
func matchOffboard(_ context.Context, r z0.Request) []string {
	if r.Resource == "user" && slices.Contains(collectedActions, r.Action) {
		return []string{r.Action}
	}
	return nil
}

// collect is the Func of the module's handler for an action of an administrator on a user (disable, end_sessions or factor_reset), run after its commit
// (at least once). The action ended its credentials AT the commit, by the marks every verifier reads (sessions_valid_after, factors_reset_at), and the
// trigger users_cut_tokens revoked the tokens (and so ended the records of their sessions) in the same transaction: this only deletes the rest (the open
// codes, the factor and its recovery codes, the keys and grants a credential change ended) and mails. It reads the marks now, never the event's action, so
// a repeated, late or reordered delivery removes only what is dead at that moment and a newer login, key or factor stays; no once-table is needed. A
// redelivery may mail twice.
func (m *Module) collect(ctx context.Context, _ http.Handler, e z0.Event) error {
	id, action := e.RecordID, e.Action
	err := z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error { // a Do, not a bare transaction: the notice is a row of mail in it, so a full slot or a crash never loses it
		tx := dtx.SQL()
		var address string
		if _, e := tx.Exec(ctx, `DELETE FROM identity.otp WHERE user_id = $1 AND used_at IS NULL AND created_at <= `+cutS("$1::uuid"), id); e != nil {
			return e
		}
		var email string
		switch e := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&email); {
		case errors.Is(e, pgx.ErrNoRows):
			return nil
		case e != nil:
			return e
		}
		tag, e := tx.Exec(ctx, `DELETE FROM identity.mfa WHERE user_id = $1 AND coalesce(confirmed_at, created_at) <= `+cutF("$1::uuid"), id)
		if e != nil {
			return e
		}
		if tag.RowsAffected() > 0 {
			address = email
		}
		// the codes of a factor that is not live: a new confirm replaces them
		if _, e = tx.Exec(ctx, `DELETE FROM identity.recovery WHERE user_id = $1 AND NOT EXISTS (SELECT 1 FROM identity.mfa WHERE user_id = $1 AND `+confirmedLive+`)`, id); e != nil {
			return e
		}
		if address != "" && action == "factor_reset" {
			return m.notice(dtx, Message{To: address, Purpose: PurposeFactorReset})
		}
		return nil
	})
	if err != nil {
		return err
	}
	m.endLeftKeys(ctx, id) // the keys and grants a credential change or a factor reset ended: they stopped authenticating at the commit
	if action != "" {
		slog.Info("identity: the garbage of an administrator's action is collected", "event", "user_"+action, "user", id)
	}
	return nil
}
