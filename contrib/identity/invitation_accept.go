// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

type inviteBody struct {
	Token string `json:"token"`
}

// errInviteRefused rolls the Do back: nothing of a refused accept is written.
var errInviteRefused = errors.New("identity: the invitation is refused")

// badInvitation is the one answer to every refusal of a token: unknown, malformed, used, revoked, expired, or an address a disabled user holds.
func badInvitation(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "invalid_invitation", "the invitation is wrong, used or expired", 0)
}

// inviteSQL is the lookup of a pending invitation by the digest of its token ($1), at the instant of the request ($2): a token is dead at or
// after expires_at whether or not the flow has marked it, and a deleted record has none.
const inviteSQL = `SELECT id::text, email FROM invitations WHERE token_hash = $1 AND state = 'pending' AND expires_at > $2 AND deleted_at IS NULL`

// inviteAccept is POST {Prefix}/invitations/accept {token}: the holder of the token proves the mailbox, and the user of the address is made
// with the address verified (or, for an existing unverified user, is verified as a code of otp/verify does it: the password deleted, every
// token and key ended). It answers 204 and starts no session and grants no role; every refusal is the same 401. The digest is taken and the
// throttle counted before anything is read, and the whole accept is one SERIALIZABLE Do: of two accepts of one token the loser finds no
// pending invitation. A disabled user's address is refused with nothing written.
//
// Law: Invite.invite_once, Invite.accept_no_role, Invite.accept_refusal_uniform
func (m *Module) inviteAccept(w http.ResponseWriter, r *http.Request) {
	var b inviteBody
	if !decode(w, r, &b, "token") {
		return
	}
	h := inviteDigest(b.Token)
	if !m.gate(w, r, "invite", h, false) { // counted before judged
		return
	}
	var uid, ended string
	err := z0.Do(r.Context(), z0.AsHandler(m.self), func(tx z0.Tx) error {
		uid, ended = "", ""
		ctx, db := tx.Context(), tx.SQL()
		var id, email string
		if e := db.QueryRow(ctx, inviteSQL, h, z0.At(ctx)).Scan(&id, &email); errors.Is(e, pgx.ErrNoRows) {
			return errInviteRefused
		} else if e != nil {
			return e
		}
		key, e := EmailKey(email)
		if e != nil {
			return errInviteRefused
		}
		got, made, e := createUser(tx, newUUID(), email, key, true)
		if e != nil {
			return e
		}
		if !made { // a user has the address: read it with its row taken (as lockSQL does), the first thing a writer of the user does
			var disabled, verified *time.Time
			if e = db.QueryRow(ctx, `SELECT disabled_at, email_verified_at FROM users WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`, got).Scan(&disabled, &verified); e != nil {
				return e
			}
			if disabled != nil {
				return errInviteRefused
			}
			if verified == nil {
				if e = m.markVerified(ctx, tx, got, false); e != nil {
					return e
				}
				ended = got
			}
		}
		uid = got
		_, e = tx.Action("invitation", id, inviteAccept, map[string]any{})
		return e
	})
	if err == nil && ended != "" {
		m.endLeftKeys(r.Context(), ended) // more keys than one Do ends: they stopped authenticating at the commit
	}
	switch {
	case errors.Is(err, errInviteRefused):
		m.event(r, "invite", "refused")
		badInvitation(w)
	case err != nil:
		busy(w, "the invitation could not be accepted", err)
	default:
		m.event(r, "invite", "ok", "user", uid)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}
