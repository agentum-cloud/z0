// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// bearer reads the caller of POST {Prefix}/password and /email: an access token of the module. A key never changes a password or an
// address; a refresh token is no Principal at all. It answers 401 or 403 itself and returns false then.
func bearer(w http.ResponseWriter, r *http.Request) (p z0.Principal, tokenID string, ok bool) {
	p, ok = z0.PrincipalFrom(r.Context())
	tokenID, _ = p.Claims["token_id"].(string)
	switch {
	case !ok:
		problem(w, http.StatusUnauthorized, "unauthorized", "a token is needed", 0)
	case p.Claims["token_kind"] != "access" || tokenID == "":
		problem(w, http.StatusForbidden, "forbidden", "only an access token makes this change", 0)
	case fromClient(p): // fail closed: a token that does not say it is a login's is not one
		problem(w, http.StatusForbidden, "forbidden", "a token issued to an application does not make this change: sign in", 0)
	default:
		return p, tokenID, true
	}
	return p, "", false
}

// reauthWindow is how recent a login (auth_time) must be for a password or email change without the current password (ASVS 6.2.3).
const reauthWindow = 10 * time.Minute

// callerToken reads, in tx, the access token tokenID of the user actor: its family, and whether its login (auth_time, which a refresh
// copies and never renews) is within reauthWindow. found is false for a token that is revoked, expired, not the actor's or of a user who
// is disabled or deleted.
func callerToken(ctx context.Context, tx pgx.Tx, tokenID, actor string) (family string, fresh, found bool, err error) {
	t, found, err := tokenOf(ctx, tx, tokenID, actor)
	return t.family, t.fresh, found, err
}

// tokenRow is the caller's access token as tokenOf reads it: what callerToken answers, and its scopes and audiences (the mint keeps a
// key within them).
type tokenRow struct {
	family           string
	fresh            bool
	scopes, audience []string
}

// tokenOf is the one read of the caller's access token behind callerToken and the mint.
func tokenOf(ctx context.Context, tx pgx.Tx, tokenID, actor string) (t tokenRow, found bool, err error) {
	err = tx.QueryRow(ctx, `SELECT t.family::text, coalesce(t.auth_time > now() - $2::float8 * interval '1 second', false), t.scopes, t.audience
		FROM identity.token t JOIN users u ON u.id = t.actor
		WHERE t.id = $1 AND t.kind = 'access' AND t.client_id IS NULL AND t.actor::text = $3 AND t.revoked_at IS NULL AND t.expires_at > now()
		  AND u.disabled_at IS NULL AND u.deleted_at IS NULL AND t.created_at > `+cutS("t.actor"), tokenID, reauthWindow.Seconds(), actor).Scan(&t.family, &t.fresh, &t.scopes, &t.audience)
	if errors.Is(err, pgx.ErrNoRows) {
		return tokenRow{}, false, nil
	}
	return t, err == nil, err
}

// staleLogin is the 401 step-up of RFC 9470 for a login older than reauthWindow.
func staleLogin(w http.ResponseWriter, r *http.Request) {
	z0.WriteStepUp(w, r, "", int(reauthWindow.Seconds()))
}

func tokenGone(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "invalid_token", "the token is no longer valid", 0)
}

// caller is who asks for a sensitive change, once it passed the throttle and proved itself.
type caller struct {
	id, tokenID string
	email       string // the address of the user, as stored
	viaCurrent  bool   // the current password was given and matched: no fresh login is needed
}

// reauth throttles and checks the caller of a sensitive change: the current password (it must match when given), or a fresh login. It
// answers itself and returns false when it refuses. The throttle is counted before a hash; a stale caller with no password costs none.
func (m *Module) reauth(w http.ResponseWriter, r *http.Request, kind string, p z0.Principal, tokenID, current string) (c caller, ok bool) {
	if len(current) > maxPassword {
		problem(w, http.StatusBadRequest, "invalid_record", passwordSizeRule, 0)
		return c, false
	}
	if !m.gate(w, r, kind, p.Actor, true) {
		return c, false
	}
	ctx := r.Context()
	c = caller{id: p.Actor, tokenID: tokenID}
	var fresh, found bool
	var stored string
	err := m.serializable(ctx, true, func(tx pgx.Tx) error {
		fresh, found, stored = false, false, ""
		var t tokenRow
		var e error
		t, found, e = tokenOf(ctx, tx, tokenID, p.Actor)
		fresh = t.fresh
		if e != nil || !found {
			return e
		}
		return tx.QueryRow(ctx, `SELECT u.email, coalesce(w.hash, '') FROM users u LEFT JOIN identity.password w ON w.user_id = u.id WHERE u.id = $1`,
			p.Actor).Scan(&c.email, &stored)
	})
	switch {
	case err != nil:
		busy(w, "the database could not answer", err)
		return c, false
	case !found:
		tokenGone(w)
		return c, false
	case current == "" && !fresh:
		staleLogin(w, r)
		return c, false
	case current == "":
		return c, true
	}
	h := stored
	if h == "" {
		h = m.dummy // the same work whether or not there is a password
	}
	match, _, err := m.hash.check(ctx, current, h)
	switch {
	case errors.Is(err, errBadHash):
		slog.Error("identity: a stored hash is refused", "user", p.Actor)
		match = false
	case err != nil:
		hashFailed(w, err)
		return c, false
	}
	if !match || stored == "" {
		m.event(r, "reauth", "refused", "user", p.Actor, "kind", kind)
		problem(w, http.StatusForbidden, "invalid_credentials", "the current password is wrong", 0)
		return c, false
	}
	m.event(r, "reauth", "ok", "user", p.Actor, "kind", kind)
	c.viaCurrent = true
	return c, true
}

type passwordBody struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// changePassword is POST {Prefix}/password (a Bearer access token): the current password or a fresh login, a new password of 8 to 1024
// bytes. One transaction reads the token again, sets the hash and revokes the user's other sessions (the caller's family and the keys stay);
// the address is told through the Sender. 204.
func (m *Module) changePassword(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := bearer(w, r)
	if !ok {
		return
	}
	var b passwordBody
	if !decode(w, r, &b, "current and new") {
		return
	}
	if !m.passwordOK(r.Context(), b.New) {
		problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
		return
	}
	c, ok := m.reauth(w, r, "password", p, tokenID, b.Current)
	if !ok {
		return
	}
	hash, err := m.hash.make(r.Context(), b.New) // before the transaction: it can run many times
	if err != nil {
		hashFailed(w, err)
		return
	}
	ctx := r.Context()
	clients := m.prov.revokeClients.Get(ctx) // read once: the transaction can run again
	var refused string
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		refused = ""
		if _, e := tx.Exec(ctx, `SELECT FROM users WHERE id = $1 FOR NO KEY UPDATE`, c.id); e != nil { // first: see deleteOpenCodes
			return e
		}
		fam, fresh, found, e := callerToken(ctx, tx, tokenID, c.id)
		switch {
		case e != nil:
			return e
		case !found:
			refused = "gone"
			return nil
		case !fresh && !c.viaCurrent:
			refused = "stale"
			return nil
		}
		if _, e = tx.Exec(ctx, `INSERT INTO identity.password (user_id, hash, changed_at) VALUES ($1, $2, now())
			ON CONFLICT (user_id) DO UPDATE SET hash = EXCLUDED.hash, changed_at = now()`, c.id, hash); e != nil {
			return e
		}
		if e = revokeOthers(ctx, tx, c.id, fam, clients); e != nil {
			return e
		}
		return deleteOpenCodes(ctx, tx, c.id)
	})
	switch {
	case err != nil:
		busy(w, "the database could not answer", err)
	case refused == "gone":
		tokenGone(w)
	case refused == "stale":
		staleLogin(w, r)
	default:
		m.mail(Message{To: c.email, Purpose: PurposePasswordChanged, Locale: locale(r)})
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}

type emailBody struct {
	Email   string `json:"email"`
	Current string `json:"current"`
}

// changeEmail is POST {Prefix}/email (a Bearer access token): the current password or a fresh login, and the new address. It sends a
// verify code to the NEW address (the challenge keeps the family of the caller's session: it is judged only while that session lives) and answers 202 {challenge, expires_in} whether that address is free or taken (for a taken one the
// challenge belongs to no user). The address changes when the code is verified at POST {Prefix}/otp/verify.
func (m *Module) changeEmail(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := bearer(w, r)
	if !ok {
		return
	}
	var b emailBody
	if !decode(w, r, &b, "email and current") {
		return
	}
	key, err := EmailKey(b.Email)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid_record", "the email is not accepted", 0)
		return
	}
	c, ok := m.reauth(w, r, "email", p, tokenID, b.Current)
	if !ok || !m.sendGate(w, r, key) {
		return
	}
	ch := m.challenge(r.Context())
	ctx := r.Context()
	var refused string
	var sent bool
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		refused, sent = "", false
		fam, fresh, found, e := callerToken(ctx, tx, tokenID, c.id)
		switch {
		case e != nil:
			return e
		case !found:
			refused = "gone"
			return nil
		case !fresh && !c.viaCurrent:
			refused = "stale"
			return nil
		}
		return tx.QueryRow(ctx, `INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, family, address, expires_at, created_at)
			SELECT $1, $2, CASE WHEN NOT EXISTS (SELECT 1 FROM users WHERE email_key = $3 AND deleted_at IS NULL) THEN $4::uuid END, $3, 'change', $6::uuid, $7::text,
			  now() + $5::float8 * interval '1 second', $8
			RETURNING user_id IS NOT NULL`, ch.id, ch.digest, key, c.id, ch.ttl.Seconds(), fam, b.Email, z0.At(ctx)).Scan(&sent)
	})
	switch {
	case err != nil:
		busy(w, "the database could not answer", err)
	case refused == "gone":
		tokenGone(w)
	case refused == "stale":
		staleLogin(w, r)
	default:
		if sent {
			m.mail(Message{To: b.Email, Purpose: PurposeVerify, Code: ch.code, ExpiresIn: ch.ttl, Locale: locale(r)})
		}
		ch.answer(w)
	}
}
