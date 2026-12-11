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
// (at least once). The action ended its credentials AT the commit, by the marks every verifier reads (sessions_valid_after, factors_reset_at), and
// answered 200: this only deletes what is dead. It reads the marks now, never the event's action, so a repeated, late or reordered delivery removes only
// what is dead at that moment and a newer login, key or factor stays; no once-table is needed. A redelivery may mail twice.
func (m *Module) collect(ctx context.Context, _ http.Handler, e z0.Event) error {
	id := e.RecordID
	var address string
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		address = ""
		if e := revokeCutTokens(ctx, tx, id); e != nil {
			return e
		}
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
		_, e = tx.Exec(ctx, `DELETE FROM identity.recovery WHERE user_id = $1 AND NOT EXISTS (SELECT 1 FROM identity.mfa WHERE user_id = $1 AND `+confirmedLive+`)`, id)
		return e
	})
	if err != nil {
		return err
	}
	if err = m.clearFactorMark(ctx, id); err != nil {
		return err
	}
	m.endLeftKeys(ctx, id) // the keys and grants a credential change or a factor reset ended: they stopped authenticating at the commit
	if address != "" && e.Action == "factor_reset" {
		m.mail(Message{To: address, Purpose: PurposeFactorReset})
	}
	if e.Action != "" {
		slog.Info("identity: the garbage of an administrator's action is collected", "event", "user_"+e.Action, "user", id)
	}
	return nil
}

// clearFactorMark clears mfa_confirmed_at of the user (the action factor, as the module with nobody behind it) when it is at or before factors_reset_at: a
// factor confirmed after the reset keeps it.
func (m *Module) clearFactorMark(ctx context.Context, id string) error {
	return z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		var stale bool
		switch e := tx.SQL().QueryRow(tx.Context(), `SELECT mfa_confirmed_at IS NOT NULL AND mfa_confirmed_at <= coalesce(factors_reset_at, '-infinity') FROM users WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&stale); {
		case errors.Is(e, pgx.ErrNoRows):
			return nil
		case e != nil:
			return e
		}
		if !stale {
			return nil
		}
		return actUser(tx, id, "factor", map[string]any{"mfa_confirmed_at": nil})
	})
}
