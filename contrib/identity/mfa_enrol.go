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
	"strings"
	"time"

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
type enrolRequired struct {
	challenge string
	ttl       time.Duration // as [pendingLogin]'s
}

func (enrolRequired) Error() string {
	return "identity: the login needs a second factor to be enrolled first"
}

var (
	// errPasswordLogin: the rows would let the user in with a second factor, which a login by the code of a mail can never make (SP 800-63B 5.1.3.1).
	errPasswordLogin = errors.New("identity: a login with a second factor starts with the password")
	// errNoMFA: the rows want a second factor and the module has no key encryption key to seal one with: nobody enrols, and nobody is let in.
	errNoMFA = errors.New("identity: a second factor is needed and cannot be enrolled: no key encryption key")
	// errUnverified: a second factor is enrolled only on a verified address, so the proof of an address only ever ends what someone who never
	// proved it set ([Module.markVerified]).
	errUnverified = errors.New("identity: a second factor needs a verified address")
)

// unverifiedSQL says the address of the user $1 is not verified, read in the enrolling transaction (email_verified_at is set by a proof and never
// cleared, so a read that says verified stays true at the commit).
const unverifiedSQL = `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND email_verified_at IS NULL)`

// unverified answers [errUnverified] for a user whose address is not verified.
func unverified(ctx context.Context, tx pgx.Tx, userID string) error {
	var no bool
	if err := tx.QueryRow(ctx, unverifiedSQL, userID).Scan(&no); err != nil || !no {
		return err
	}
	return errUnverified
}

const unverifiedDetail = "a second factor needs a verified address: verify the address first"

// verifiedRequired is the answer of an enrolment of a user whose address is not verified.
var verifiedRequired = &factorNo{http.StatusForbidden, "verified_email_required", unverifiedDetail}

// enrolStep is asked, in the transaction that issues, when the rows of session refused a login of a user with no confirmed factor
// (refused is that refusal). It returns the challenge it wrote, or an error: refused itself when nothing a factor adds would lift it (the rows
// decided nothing, or deny the login with a factor too), errPasswordLogin, errUnverified, errNoMFA or the database's. The lifted question is the same with the
// methods `pwd otp mfa` at age 0, as askCode asks it. ttl is the life of the row, as pendingStep's.
func (m *Module) enrolStep(ctx context.Context, tx pgx.Tx, userID string, amr []string, refused error, ttl time.Duration) (challenge string, err error) {
	if errors.Is(refused, z0.ErrUndetermined) { // never a challenge for a question no row decided (StepUp.lean undetermined_never_challenges)
		return "", refused
	}
	switch e := m.askSession(ctx, tx, personAsk(userID, joinedAMR([]string{amrPassword}))); {
	case errors.Is(e, errSessionRefused):
		return "", refused
	case e != nil:
		return "", e
	case !slices.Contains(amr, "pwd"):
		return "", errPasswordLogin
	case !isKEK(m.opt.kek):
		return "", errNoMFA
	}
	if err = unverified(ctx, tx, userID); err != nil {
		return "", err
	}
	tok, d := newToken(prefixEnrol)
	err = wrote(tx.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, created_at)
		SELECT $1, gen_random_uuid(), 'enrol', $2, $3::uuid, '{}', '{}', now(), $4, now() + $5::float8 * interval '1 second', 'person', $6
		WHERE identity.can_act($3::uuid) AND $6::timestamptz > identity.cut('S', $3::uuid)`,
		d, newUUID(), userID, amr, ttl.Seconds(), z0.At(ctx)))
	return tok, err
}

const noKEKDetail = "a second factor is required and cannot be set up: the application has no key encryption key"

// mfaUnavailable is the answer of a login that needs a second factor the module cannot enrol; mfaUnavailablePage is the one of the pages.
func mfaUnavailable(w http.ResponseWriter, user string) {
	slog.Error("identity: the rows of session want a second factor and there is no key encryption key to enrol one", "user", user)
	problem(w, http.StatusServiceUnavailable, "mfa_unavailable", noKEKDetail, 0)
}

func mfaUnavailablePage(w http.ResponseWriter, user string) {
	slog.Error("identity: the rows of session want a second factor and there is no key encryption key to enrol one", "user", user)
	errorPage(w, http.StatusServiceUnavailable, noKEKDetail)
}

// enrolUser reads the live enrol row of challenge: the user it is for (enabled) and their address. ok is false for every refusal.
func (m *Module) enrolUser(ctx context.Context, challenge string) (userID, email string, ok bool, err error) {
	if !shaped(challenge, prefixEnrol) {
		return "", "", false, nil
	}
	err = m.pool.QueryRow(ctx, `SELECT t.actor::text, u.email FROM identity.token t JOIN users u ON u.id = t.actor
		WHERE t.digest = $1 AND`+liveEnrol, digestOf(challenge), m.acct.pendingAttempts.Get(ctx)).Scan(&userID, &email) // #nosec G202 -- constants only
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	return userID, email, err == nil, err
}

var (
	errEnrolGone = errors.New("identity: the enrolment challenge is not live")
	errFactorOn  = errors.New("identity: a second factor was confirmed meanwhile: this challenge is for a login that no longer needs it")
)

// enrolSecret makes the unconfirmed factor of the user the challenge is for (it replaces an older unconfirmed one) and returns its secret in
// letters and as an otpauth link. With reuse an unconfirmed factor that is still within confirm_ttl is kept and shown again (the page shows
// what the person scanned after a wrong code). The errors: errEnrolGone (no live challenge), errNoMFA (no key encryption key; userID is set),
// errFactorOn, or the database's.
func (m *Module) enrolSecret(ctx context.Context, challenge string, reuse bool) (userID, text, uri string, err error) {
	userID, email, ok, err := m.enrolUser(ctx, challenge)
	switch {
	case err != nil:
		return "", "", "", err
	case !ok:
		return "", "", "", errEnrolGone
	case !isKEK(m.opt.kek):
		return userID, "", "", errNoMFA
	}
	fresh := make([]byte, totpBytes)
	_, _ = rand.Read(fresh) // never fails (Go 1.24)
	sealed, err := m.seal(userID, "totp", fresh)
	if err != nil {
		return userID, "", "", err
	}
	d, tries, window := digestOf(challenge), m.acct.pendingAttempts.Get(ctx), m.acct.confirmTTL.Get(ctx).Seconds()
	var live, enabled bool
	var secret []byte
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		live, enabled, secret = false, false, fresh
		if e := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM identity.token t WHERE t.digest = $1 AND`+liveEnrol+`)`, d, tries).Scan(&live); e != nil || !live { // #nosec G202 -- constants only
			return e
		}
		if reuse {
			var old string
			// only the secret made for THIS challenge: another challenge of the user never sees it
			switch e := tx.QueryRow(ctx, `SELECT sealed FROM identity.mfa WHERE user_id = $1 AND `+pendingSQL+` AND challenge = $3`, userID, window, d).Scan(&old); {
			case errors.Is(e, pgx.ErrNoRows):
			case e != nil:
				return e
			default:
				if s, e := m.open(userID, "totp", old); e == nil {
					secret = s
					return nil
				}
			}
		}
		at := z0.At(ctx)
		applied, e := pendingFactor(ctx, tx, userID, sealed, d, at, at.Add(m.acct.confirmTTL.Get(ctx)))
		enabled = e == nil && !applied
		return e
	})
	switch {
	case err != nil:
		return userID, "", "", err
	case !live:
		return userID, "", "", errEnrolGone
	case enabled:
		return userID, "", "", errFactorOn
	}
	text = base32Plain.EncodeToString(secret)
	return userID, text, otpauthURI(m.totpIssuer(), email, text), nil
}

// loginEnrol is POST {Prefix}/login/mfa/enrol: {challenge}, answered with the secret of a new authenticator and its otpauth link, as
// POST /mfa/totp does (it replaces an unconfirmed one).
// ponytail: no cap on how often one challenge asks for a secret; the challenge lives pending_ttl and needs the password.
func (m *Module) loginEnrol(w http.ResponseWriter, r *http.Request) {
	b, ok := enrolChallengeBody.Read(w, r)
	if !ok {
		return
	}
	userID, text, uri, err := m.enrolSecret(r.Context(), asString(b["challenge"]), false)
	switch {
	case errors.Is(err, errEnrolGone):
		badCode(w)
	case errors.Is(err, errNoMFA):
		mfaUnavailable(w, userID)
	case errors.Is(err, errFactorOn):
		problem(w, factorEnabled.status, factorEnabled.code, factorEnabled.detail, 0)
	case err != nil:
		busy(w, "the second factor could not be set up", err)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"secret": text, "uri": uri})
	}
}

// enrolled is what a confirmed enrolment hands its caller: the user and the recovery codes, shown once.
type enrolled struct {
	user     string
	recovery []string
}

// confirmEnrol judges the first code of the new authenticator against the challenge. A right code, in the window of the factor's own secret (as
// POST /mfa/totp/confirm), spends the challenge, turns the factor on and calls issue, in the same transaction, with the methods `pwd otp mfa`;
// issue asks the rows of session first. Nothing of it is kept when issue refuses (loginForbidden: the transaction rolls back). A wrong code
// counts a try on the challenge (loginRefused), and the throttle of the account counts it too (loginThrottled).
func (m *Module) confirmEnrol(r *http.Request, challenge, code string, issue func(dtx z0.Tx, userID string, amr []string) error) (out enrolled, st loginStatus, wait time.Duration, err error) {
	ctx := r.Context()
	userID, _, ok, err := m.enrolUser(ctx, challenge)
	switch {
	case err != nil:
		return out, loginBusy, 0, err
	case !ok:
		return out, loginRefused, 0, nil
	}
	allowed, retry, ids, err := m.thr.attempt(ctx, "mfa", userID, m.addr(r), true)
	switch {
	case err != nil:
		return out, loginBusy, 0, err
	case !allowed:
		return out, loginThrottled, retry, nil
	}
	d, tries := digestOf(challenge), m.acct.pendingAttempts.Get(ctx)
	shown, digests := newRecovery()
	var email string
	var done bool
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error { // the action factor of the user is the module's confirmed fact (no row), for the person's own record
		tx := dtx.SQL()
		email, done = "", false
		var amr []string
		e := tx.QueryRow(ctx, `SELECT amr FROM identity.token t WHERE t.digest = $1 AND`+liveEnrol, d, tries).Scan(&amr) // #nosec G202 -- constants only
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		// only the factor made for THIS challenge: not another challenge's, not one of POST /mfa/totp (its challenge is NULL)
		step, right, _, e := m.matchFactor(ctx, tx, userID, code, pendingSQL+` AND challenge = $3`, m.acct.confirmTTL.Get(ctx).Seconds(), d)
		if e != nil {
			return e
		}
		if !right {
			_, e = tx.Exec(ctx, `UPDATE identity.token t SET attempts = attempts + 1 WHERE t.digest = $1 AND`+liveEnrol, d, tries) // #nosec G202 -- constants only
			return e
		}
		if tag, e := tx.Exec(ctx, `UPDATE identity.token t SET used_at = now() WHERE t.digest = $1 AND`+liveEnrol, d, tries); e != nil || tag.RowsAffected() != 1 { // #nosec G202 -- constants only
			return cmp.Or(e, errSpent)
		}
		var found bool
		if email, found, e = m.confirmFactor(ctx, dtx, userID, step, digests); e != nil || !found {
			return cmp.Or(e, errSpent)
		}
		if e = issue(dtx, userID, joinedAMR(amr)); e != nil { // the rows may have changed since the challenge: nothing above is kept; they are asked on the Do's context, so a row reading the factor just written sees it
			return e
		}
		done = true
		return m.notice(dtx, Message{To: email, Purpose: PurposeFactorAdded, Locale: locale(r)}) // with the factor: a login the rows refuse rolls both back
	})
	switch {
	case errors.Is(err, errSessionRefused):
		m.event(r, "enrol", "denied", "user", userID)
		return out, loginForbidden, 0, nil
	case errors.Is(err, errSpent), errors.Is(err, errCannotAct), err == nil && !done:
		m.event(r, "enrol", "refused", "user", userID)
		return out, loginRefused, 0, nil
	case err != nil:
		return out, loginBusy, 0, err
	}
	m.thr.forgive(ctx, ids)
	m.event(r, "enrol", "ok", "user", userID)
	return enrolled{user: userID, recovery: shown}, loginOK, 0, nil
}

// loginEnrolConfirm is POST {Prefix}/login/mfa/enrol/confirm: {challenge, code}. The first code of the new authenticator confirms the factor
// and issues the login (confirmEnrol): the answer is the pair of tokens and the recovery codes.
func (m *Module) loginEnrolConfirm(w http.ResponseWriter, r *http.Request) {
	b, ok := enrolConfirmBody.Read(w, r)
	if !ok {
		return
	}
	fam := newUUID()
	var p pair
	out, st, wait, err := m.confirmEnrol(r, asString(b["challenge"]), asString(b["code"]), m.pairWriter(fam, &p))
	switch st {
	case loginOK:
		body := p.json()
		body["recovery_codes"] = out.recovery
		writeJSON(w, http.StatusOK, body)
	case loginThrottled:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", wait)
	case loginBusy:
		busy(w, "the second factor could not be set up", err)
	case loginForbidden:
		problem(w, http.StatusForbidden, "access_denied", "the rules of this application do not let this login in", 0)
	default:
		badCode(w)
	}
}

// enrolSubmit is POST /mfa/enrol of the provider: the first code of the new authenticator, from the page mfa_enroll. A right code confirms
// the factor, makes the browser session (the methods pwd otp mfa; the session of the request, if any, ends) and answers the page recovery_codes,
// the one time the codes are shown, whose form goes on with the request. A wrong code shows the page again with the same secret.
func (m *Module) enrolSubmit(w http.ResponseWriter, r *http.Request) {
	id, _, ok := m.postedRequest(w, r)
	if !ok {
		return
	}
	challenge := r.PostFormValue("challenge")
	write, set := m.newBrowser(r)
	out, st, wait, err := m.confirmEnrol(r, challenge, strings.TrimSpace(r.PostFormValue("code")), write)
	switch st {
	case loginOK: // the recovery codes are shown now and never again: the page's form goes on to /consent, which judges the request (hint, max_age) as it does for any session
		set(w)
		m.page(w, r, Page{Name: "recovery_codes", Status: http.StatusOK, Request: id, Codes: out.recovery})
	case loginThrottled:
		w.Header().Set("Retry-After", retryAfter(wait))
		errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
	case loginBusy:
		busyPage(w, err)
	case loginForbidden:
		errorPage(w, http.StatusForbidden, "this application does not let you sign in")
	default:
		m.enrolPage(w, r, id, challenge, http.StatusUnauthorized, true)
	}
}

// enrolPage shows the page mfa_enroll for a live challenge: the secret (the one already made, when there is one), the otpauth link and the field
// of the code. A challenge that is gone (too many wrong codes, expired) is a page that says to sign in again.
func (m *Module) enrolPage(w http.ResponseWriter, r *http.Request, id, challenge string, status int, failed bool) {
	userID, text, uri, err := m.enrolSecret(r.Context(), challenge, true)
	switch {
	case errors.Is(err, errEnrolGone), errors.Is(err, errFactorOn):
		errorPage(w, http.StatusUnauthorized, "this sign-in has expired, or the code was wrong too often: start again from the application")
	case errors.Is(err, errNoMFA):
		mfaUnavailablePage(w, userID)
	case err != nil:
		busyPage(w, err)
	default:
		m.page(w, r, Page{Name: "mfa_enroll", Status: status, Request: id, Challenge: challenge, CSRF: csrf(w), Failed: failed, Secret: text, URI: uri})
	}
}
