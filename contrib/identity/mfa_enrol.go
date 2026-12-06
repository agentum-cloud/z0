// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The forced enrolment (SET2 S07, round table 58 item 2). A person the rows of session refuse at the first factor (the password), who has
// no confirmed factor and whom the rows would let in with one, gets no token: the login answers 401 mfa_enrollment_required with a challenge,
// a row of identity.token of kind enrol, which lives and counts tries as the pending second step does (identity.mfa.pending_ttl and
// pending_attempts). The challenge opens two public routes and nothing else: {Prefix}/login/mfa/enrol (the secret) and
// {Prefix}/login/mfa/enrol/confirm (the first code; it answers the recovery codes and the login). Not a Bearer token, and not read by
// /login/mfa, which reads kind mfa only. A first factor that is not the password (a code of a mail) never enrols: 403 password_login_required.
const prefixEnrol = "z0en_"

// enrolRequired is what loginPair returns instead of tokens for a user who must enrol first.
type enrolRequired struct{ challenge string }

func (enrolRequired) Error() string {
	return "identity: the login needs a second factor to be enrolled first"
}

var (
	// errPasswordLogin: the rows would let the user in with a second factor, which a login by the code of a mail can never make (SP 800-63B 5.1.3.1).
	errPasswordLogin = errors.New("identity: a login with a second factor starts with the password")
	// errNoMFA: the rows want a second factor and the module has no key encryption key to seal one with: nobody enrols, and nobody is let in.
	errNoMFA = errors.New("identity: a second factor is needed and cannot be enrolled: no key encryption key")
)

// enrolStep is asked, in the transaction that issues, when the rows of session refused a login of a user with no confirmed factor
// (refused is that refusal). It returns the challenge it wrote, or an error: refused itself when nothing a factor adds would lift it (the rows
// decided nothing, or deny the login with a factor too), errPasswordLogin, errNoMFA or the database's. The lifted question is the same with the
// methods `pwd otp mfa` at age 0, as askCode asks it.
func (m *Module) enrolStep(ctx context.Context, tx pgx.Tx, userID string, amr []string, refused error) (challenge string, err error) {
	if errors.Is(refused, z0.ErrUndetermined) { // never a challenge for a question no row decided (StepUp.lean undetermined_never_challenges)
		return "", refused
	}
	switch e := m.askSession(ctx, tx, personAsk(userID, []string{"pwd", "otp", "mfa"})); {
	case errors.Is(e, errSessionRefused):
		return "", refused
	case e != nil:
		return "", e
	case !slices.Contains(amr, "pwd"):
		return "", errPasswordLogin
	case !isKEK(m.opt.kek):
		return "", errNoMFA
	}
	tok, d := newToken(prefixEnrol)
	_, err = tx.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind)
		VALUES ($1, gen_random_uuid(), 'enrol', $2, $3::uuid, '{}', '{}', now(), $4, now() + $5::float8 * interval '1 second', 'person')`,
		d, newUUID(), userID, amr, m.acct.pendingTTL.Get(ctx).Seconds())
	return tok, err
}

// mfaUnavailable is the answer of a login that needs a second factor the module cannot enrol.
func mfaUnavailable(w http.ResponseWriter, user string) {
	slog.Error("identity: the rows of session want a second factor and there is no key encryption key to enrol one", "user", user)
	problem(w, http.StatusServiceUnavailable, "mfa_unavailable", "a second factor is required and cannot be set up: the application has no key encryption key", 0)
}

// enrolUser reads the live enrol row of challenge: the user it is for (enabled) and their address. ok is false for every refusal.
func (m *Module) enrolUser(ctx context.Context, challenge string) (userID, email string, ok bool, err error) {
	if !shaped(challenge, prefixEnrol) {
		return "", "", false, nil
	}
	err = m.pool.QueryRow(ctx, `SELECT t.actor::text, u.email FROM identity.token t JOIN users u ON u.id = t.actor
		WHERE t.digest = $1 AND`+liveEnrol+` AND u.disabled_at IS NULL AND u.deleted_at IS NULL`, digestOf(challenge), m.acct.pendingAttempts.Get(ctx)).Scan(&userID, &email) // #nosec G202 -- constants only
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	return userID, email, err == nil, err
}

// loginEnrol is POST {Prefix}/login/mfa/enrol: {challenge}, answered with the secret of a new authenticator and its otpauth link, as
// POST /mfa/totp does (it replaces an unconfirmed one).
// ponytail: no cap on how often one challenge asks for a secret; the challenge lives pending_ttl and needs the password.
func (m *Module) loginEnrol(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Challenge string `json:"challenge"`
	}
	if !decode(w, r, &b, "challenge") {
		return
	}
	ctx := r.Context()
	userID, email, ok, err := m.enrolUser(ctx, b.Challenge)
	switch {
	case err != nil:
		busy(w, "the enrolment could not be decided", err)
		return
	case !ok:
		badCode(w)
		return
	case !isKEK(m.opt.kek):
		mfaUnavailable(w, userID)
		return
	}
	secret := make([]byte, totpBytes)
	_, _ = rand.Read(secret) // never fails (Go 1.24)
	sealed, err := m.seal(userID, "totp", secret)
	if err != nil {
		busy(w, "sealing the secret failed", err)
		return
	}
	d, tries := digestOf(b.Challenge), m.acct.pendingAttempts.Get(ctx)
	var live, enabled bool
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		live, enabled = false, false
		if e := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM identity.token t WHERE digest = $1 AND`+liveEnrol+` AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.actor AND u.disabled_at IS NULL AND u.deleted_at IS NULL))`, d, tries).Scan(&live); e != nil || !live { // #nosec G202 -- constants only
			return e
		}
		tag, e := tx.Exec(ctx, `INSERT INTO identity.mfa AS f (user_id, sealed) VALUES ($1, $2)
			ON CONFLICT (user_id) DO UPDATE SET sealed = excluded.sealed, last_step = 0, created_at = now() WHERE f.confirmed_at IS NULL`, userID, sealed)
		enabled = e == nil && tag.RowsAffected() == 0
		return e
	})
	switch {
	case err != nil:
		busy(w, "the second factor could not be set up", err)
	case !live:
		badCode(w)
	case enabled: // a factor was confirmed meanwhile: this challenge is for a login that no longer needs it
		problem(w, factorEnabled.status, factorEnabled.code, factorEnabled.detail, 0)
	default:
		text := base32Plain.EncodeToString(secret)
		writeJSON(w, http.StatusCreated, map[string]string{"secret": text, "uri": otpauthURI(m.totpIssuer(), email, text)})
	}
}

// loginEnrolConfirm is POST {Prefix}/login/mfa/enrol/confirm: {challenge, code}. The first code of the new authenticator, in the window of
// the factor's own secret (as POST /mfa/totp/confirm), spends the challenge, turns the factor on, and issues the login with the methods
// `pwd otp mfa`, asked of session first: the answer is the pair of tokens and the recovery codes. Nothing of it is kept when the rows
// refuse the login now (the transaction rolls back). A wrong code counts a try on the challenge; the throttle of the account counts it too.
func (m *Module) loginEnrolConfirm(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if !decode(w, r, &b, "challenge and code") {
		return
	}
	ctx := r.Context()
	userID, _, ok, err := m.enrolUser(ctx, b.Challenge)
	switch {
	case err != nil:
		busy(w, "the enrolment could not be decided", err)
		return
	case !ok:
		badCode(w)
		return
	}
	allowed, retry, ids, err := m.thr.attempt(ctx, "mfa", userID, m.addr(r), true)
	switch {
	case err != nil:
		busy(w, "the enrolment could not be decided", err)
		return
	case !allowed:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", retry)
		return
	}
	d, tries := digestOf(b.Challenge), m.acct.pendingAttempts.Get(ctx)
	shown, digests := newRecovery()
	fam := newUUID()
	var p pair
	var email string
	var done bool
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		p, email, done = pair{}, "", false
		var amr []string
		e := tx.QueryRow(ctx, `SELECT amr FROM identity.token t WHERE digest = $1 AND`+liveEnrol+`
			AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.actor AND u.disabled_at IS NULL AND u.deleted_at IS NULL)`, d, tries).Scan(&amr) // #nosec G202 -- constants only
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		step, right, _, e := m.matchFactor(ctx, tx, userID, b.Code, `confirmed_at IS NULL AND created_at > now() - interval '1 second' * `+strconv.Itoa(int(m.acct.confirmTTL.Get(ctx).Seconds())))
		if e != nil {
			return e
		}
		if !right {
			_, e = tx.Exec(ctx, `UPDATE identity.token SET attempts = attempts + 1 WHERE digest = $1 AND`+liveEnrol, d, tries) // #nosec G202 -- constants only
			return e
		}
		if tag, e := tx.Exec(ctx, `UPDATE identity.token SET used_at = now() WHERE digest = $1 AND`+liveEnrol, d, tries); e != nil || tag.RowsAffected() != 1 { // #nosec G202 -- constants only
			return cmp.Or(e, errSpent)
		}
		// last_step too: the code that confirms is not accepted again as a second step
		e = tx.QueryRow(ctx, `UPDATE identity.mfa f SET confirmed_at = now(), last_step = $2 WHERE user_id = $1 AND confirmed_at IS NULL AND last_step < $2
			RETURNING (SELECT email FROM users u WHERE u.id = f.user_id)`, userID, step).Scan(&email)
		if errors.Is(e, pgx.ErrNoRows) {
			return errSpent
		}
		if e != nil {
			return e
		}
		if e = replaceRecovery(ctx, tx, userID, digests); e != nil {
			return e
		}
		if e = m.markFactor(ctx, tx, userID, true); e != nil {
			return e
		}
		login := joinedAMR(amr)
		if e = m.askSession(ctx, tx, personAsk(userID, login)); e != nil { // the rows may have changed since the challenge: nothing above is kept
			return e
		}
		g := grant{family: fam, actor: userID, scopes: m.opt.scopes, aud: m.audiences(), amr: login, kind: string(z0.KindPerson)}
		p, e = m.insertPair(ctx, tx, g, g.aud)
		done = e == nil
		return e
	})
	switch {
	case errors.Is(err, errSessionRefused):
		m.event(r, "enrol", "denied", "user", userID)
		problem(w, http.StatusForbidden, "access_denied", "the rules of this application do not let this login in", 0)
	case errors.Is(err, errSpent), err == nil && !done:
		m.event(r, "enrol", "refused", "user", userID)
		badCode(w)
	case err != nil:
		busy(w, "the second factor could not be set up", err)
	default:
		m.thr.forgive(ctx, ids)
		m.event(r, "enrol", "ok", "user", userID)
		m.tell(r, email, PurposeFactorAdded)
		out := p.json()
		out["recovery_codes"] = shown
		writeJSON(w, http.StatusOK, out)
	}
}
