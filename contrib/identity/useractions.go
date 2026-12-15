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
// a repeated, late or reordered delivery removes only what is dead at that moment and a newer login, key or factor stays; no once-table is needed. The
// notice of a factor reset is a row of mail of a Do after the deletes' commit: a notice that fails never keeps the garbage, and a redelivery finds the
// factor gone and mails nothing.
func (m *Module) collect(ctx context.Context, _ http.Handler, e z0.Event) error {
	id, action := e.RecordID, e.Action
	var address string // the factor that was deleted: the one the notice is for
	err := z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		tx := dtx.SQL()
		address = ""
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
		return nil
	})
	if err != nil {
		return err
	}
	if address != "" && action == "factor_reset" { // after the commit: the garbage is collected whatever the notice does (a failure is an error in the log)
		m.noticeAfter(ctx, Message{To: address, Purpose: PurposeFactorReset})
	}
	if err := m.collectCut(ctx, id); err != nil {
		return err
	}
	if action != "" {
		slog.Info("identity: the garbage of an administrator's action is collected", "event", "user_"+action, "user", id)
	}
	return nil
}

// collectCut deletes, as the module in one z0.Do (the engine's set delete), the keys, links and grants of the user at or below the user's cut, read at
// delivery as the prune reads them: what a factor reset ended (its action is core's route, whose transaction is not the module's). A disable or an
// end_sessions moves no cut, so it deletes nothing, and a key, link or grant made after the reset stays. A refusal is the error: the outbox delivers
// the event again, and the hourly prune is the backstop.
func (m *Module) collectCut(ctx context.Context, id string) error {
	return z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		for _, c := range [][4]string{{"api_keys", "api_key", "actor_id", keysToPrune}, {"login_identities", "login_identity", "user_id", linksToPrune}, {"oauth_grants", "oauth_grant", "actor_id", grantsToPrune}} {
			if c[1] == "oauth_grant" && !m.provider() {
				continue
			}
			if _, e := deletePicked(dtx, c[1], `SELECT id::text FROM `+c[0]+` WHERE deleted_at IS NULL AND `+c[2]+` = $1::uuid AND `+c[3], id); e != nil {
				return e
			}
		}
		return nil
	})
}
