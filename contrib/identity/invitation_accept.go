// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Each rolls the Do back: nothing of a refused accept is written. After errInvitePassword the token stays good for a better password.
var (
	errInviteRefused  = errors.New("identity: the invitation is refused")
	errInvitePassword = errors.New("identity: the password is a word of the invitation's address")
)

// badInvitation is the one answer to every refusal of a token: unknown, malformed, used, revoked, expired, or an address a disabled user holds.
// Law: Invite.accept_refusal_uniform
func badInvitation(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "invalid_invitation", "the invitation is wrong, used or expired", 0)
}

// inviteSQL is the lookup of a pending invitation by the digest of its token ($1), at the instant of the request ($2): a token is dead at or
// after expires_at whether or not the flow has marked it, and a deleted record has none.
const inviteSQL = `SELECT id::text, email FROM invitations WHERE token_digest = $1 AND status = 'pending' AND expires_at > $2 AND deleted_at IS NULL`

// acceptInvitation is POST {Prefix}/invitations/accept {token}: the holder of the token proves the mailbox, and the user of the address is made
// with the address verified (or, for an existing unverified user, is verified as a code of otp/verify does it: the password deleted, every
// token and key ended). It answers 204 and starts no session and grants no role; every refusal is the same 401. The digest is taken and the
// throttle counted before anything is read, and the whole accept is one SERIALIZABLE Do: of two accepts of one token the loser finds no
// pending invitation. A disabled user's address is refused with nothing written.
//
// With the provider the body names the client the accept goes through, and its mode must be invitation_only or open (anything else is the same 401,
// before a proof is verified). A body that carries a proof (another provider's token holding this API's audience, fresh and never used before:
// doorProof, spendProof; a stale or used one is the same 401) links the user the accept MADE to its sign-in; for an address that already has a user
// the accept links nothing and answers the same 204. A pair that is linked already is a 409 with nothing written.
//
// A body that carries a password (never beside a proof) sets it for the user this accept makes or first proves, and for no other: an account that was
// verified before is not written, keeps its password or its lack of one, and the answer is the same 204. The policy is judged in two parts, and each
// is a 400 that says nothing of an account: the body's own part for every token, before anything is read, and the part of the address on the address
// of the invitation, before any user is read; nothing is written then and the token stays good.
//
// Law: Invite.invite_once
func (m *Identity) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	b, ok := readCapped(inviteBody, w, r)
	if !ok {
		return
	}
	in := acceptIn{asString(b["token"]), asString(b["client_id"]), asString(b["proof"]), asString(b["password"])}
	if in.Proof != "" && in.Password != "" {
		problem(w, http.StatusBadRequest, "invalid_record", "at most one of password and proof", 0)
		return
	}
	m.accept(w, r, in)
}

// acceptIn is what an accept reads: Proof and Password are "" for none, and never both given.
type acceptIn struct{ Token, ClientID, Proof, Password string }

// accept is what POST {Prefix}/invitations/accept does with what it read, and the page of an invitation too ([Identity.invitationSubmit]). The order is
// the law's: the throttle; the policy of the password with no address; its hash, once, before the transaction; in it the invitation, then the policy
// with the invitation's address, and only then the user.
// Law: Invite.bad_password_refused_first
// The control, a policy judged after the user is read: Invite.late_policy_leaks.
func (m *Identity) accept(w http.ResponseWriter, r *http.Request, in acceptIn) {
	h := inviteDigest(in.Token)
	if !m.gate(w, r, "invite", h, false) { // counted before judged
		return
	}
	badPassword := func() { problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0) }
	if in.Password != "" && !m.passwordOK(r.Context(), in.Password, "") {
		badPassword()
		return
	}
	if m.provider() { // the cheap look first, from the pool: a client that admits no accept costs no call to a verifier (the read in the Do decides)
		switch ok, e := admitted(r.Context(), m.pool, in.ClientID, signupModeInvitationOnly, signupModeOpen); {
		case e != nil:
			busy(w, "the invitation could not be accepted", e)
			return
		case !ok:
			m.event(r, "invitation", "refused")
			badInvitation(w)
			return
		}
	}
	var pr proofOf
	if in.Proof != "" {
		var e error
		switch pr, e = m.doorProof(r.Context(), in.Proof); {
		case errors.Is(e, z0.ErrInvalidToken):
			m.event(r, "invitation", "refused")
			badInvitation(w)
			return
		case e != nil:
			busy(w, "the proof could not be verified", e)
			return
		}
	}
	var hash string
	if in.Password != "" {
		var e error
		if hash, e = m.hash.make(r.Context(), in.Password); e != nil { // before the transaction, which can run many times, and before anything is known of the token
			hashFailed(w, e)
			return
		}
	}
	var uid string
	err := z0.Do(r.Context(), z0.AsHandler(m.self), func(tx z0.Tx) error {
		uid = ""
		ctx, db := tx.Context(), platform.SQL(tx)
		if m.provider() {
			// Law: Accounts.account_through_admitted_door
			if open, e := admits(tx, in.ClientID, signupModeInvitationOnly, signupModeOpen); e != nil || !open { // first: the mode of the door's snapshot
				return cmp.Or(e, errInviteRefused)
			}
		}
		if pr.sub != "" {
			if e := spendProof(tx, pr); e != nil {
				return e
			}
		}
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
		// Law: Invite.address_word_same_for_every_account
		if hash != "" && !m.passwordOK(r.Context(), in.Password, email) {
			return errInvitePassword
		}
		first := false // this accept is the first proof of the address
		// Law: Invite.accept_no_role
		got, made, e := createUser(tx, newUUID(), key, true, true, "")
		if e != nil {
			return e
		}
		if !made { // a user has the address: read it with its row taken (as lockSQL does), the first thing a writer of the user does
			var verified *time.Time
			var canLogin bool
			if e = db.QueryRow(ctx, `SELECT identity.can_login(id), email_verified_at FROM users WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`, got).Scan(&canLogin, &verified); e != nil {
				return e
			}
			if !canLogin {
				return errInviteRefused
			}
			if first = verified == nil; first {
				if e = m.markVerified(tx, got, false); e != nil { // the cut and its deletes, in this transaction: the password a stranger may have set goes
					return e
				}
			}
		}
		// Law: Invite.verified_account_kept
		// The control, a password set whatever the account: Invite.password_always_resets.
		if hash != "" && (made || first) {
			if e = wrote(db.Exec(ctx, setPassword, got, hash)); e != nil {
				return e
			}
		}
		// Law: Accounts.link_needs_both
		if made && pr.sub != "" { // only the user this accept made (no cut yet: refuseAtCut has nothing to refuse): an existing user's account is never linked by an invitation
			if _, e = tx.Create("login_identity", map[string]any{"issuer": pr.iss, "subject": pr.sub, "user_id": got}); e != nil {
				return e
			}
		}
		uid = got
		_, e = tx.Action("invitation", id, inviteActionAccept, map[string]any{})
		return e
	})
	switch {
	case errors.Is(err, errInviteRefused), errors.Is(err, errProofUsed):
		m.event(r, "invitation", "refused")
		badInvitation(w)
	case errors.Is(err, errInvitePassword):
		badPassword()
	case conflict(err): // the pair is linked already (the unique index): nothing was written, the invitation stays pending
		problem(w, http.StatusConflict, "unique_conflict", "a record with these values already exists", 0)
	case z0.Code(err) != "": // a refusal of the body (core's code, no second copy of it here): the rows give the module no get of the user the link names (docs/identity.md "The rows the module needs")
		slog.Error("identity: the rows of the application do not let the module get the user a link names: the accept with a proof fails", "error", err)
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let this accept link a sign-in", 0)
	case err != nil:
		busy(w, "the invitation could not be accepted", err)
	default:
		m.event(r, "invitation", "ok", "user", uid)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}
