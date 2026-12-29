// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The forced enrolment. A person the rows of session refuse at the first factor (the password), who has
// no confirmed factor and whom the rows would let in with one, gets no token: the login answers 401 mfa_enrolment_required with a challenge,
// a row of the table token of kind enrol, which lives and counts tries as the pending second step does (identity.mfa.login_ttl and
// identity.mfa.login_max_failures). The challenge opens two public routes and nothing else: {Prefix}/login/mfa/enrol (the secret) and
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
	// errUnverified: a second factor is enrolled only on a verified address, so the proof of an address only ever ends what someone who never
	// proved it set ([Identity.markVerified]).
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
// decided nothing, or deny the login with a factor too), errPasswordLogin, errUnverified or the database's. The lifted question is the same with the
// methods `pwd otp mfa` at age 0, as askCode asks it. ttl is the life of the row, as pendingStep's, and session the
// browser session it is begun from.
func (m *Identity) enrolStep(ctx context.Context, tx pgx.Tx, userID string, amr []string, session string, refused error, ttl time.Duration) (challenge string, err error) {
	// Law: StepUp.undetermined_never_challenges
	if errors.Is(refused, z0.ErrUndetermined) { // never a challenge for a question no row decided
		return "", refused
	}
	switch e := m.askSession(ctx, tx, personAsk(userID, joinedAMR([]string{amrPassword}))); {
	case errors.Is(e, errSessionRefused):
		return "", refused
	case e != nil:
		return "", e
	case !slices.Contains(amr, amrPassword):
		return "", errPasswordLogin
	}
	if err = unverified(ctx, tx, userID); err != nil {
		return "", err
	}
	return enrolRow(ctx, tx, userID, amr, session, ttl)
}

// enrolRow writes, in tx, the challenge of an enrolment of the user whose login has the methods amr (a row of kind enrol, for ttl) and returns it. session
// is the browser session it is begun from, with which it ends (liveEnrol), "" for an enrolment forced at a login.
func enrolRow(ctx context.Context, tx pgx.Tx, userID string, amr []string, session string, ttl time.Duration) (challenge string, err error) {
	tok, d := newToken(prefixEnrol)
	err = wrote(tx.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, created_at, sid)
		SELECT $1, 'enrol', $2, $3, '', '', now(), $4, now() + $5::float8 * interval '1 second', 'person', $6, nullif($7, '')
		WHERE identity.can_login($3::uuid) AND $6::timestamptz > identity.cut('S', $3::uuid)`,
		d, newUUID(), userID, list(amr), ttl.Seconds(), z0.At(ctx), session))
	return tok, err
}

// enrolUser reads the live enrol row of challenge: the user it is for (enabled) and their address. ok is false for every refusal.
func (m *Identity) enrolUser(ctx context.Context, challenge string) (userID, email string, ok bool, err error) {
	if !shaped(challenge, prefixEnrol) {
		return "", "", false, nil
	}
	err = m.pool.QueryRow(ctx, `SELECT t.actor_id::text, u.email FROM token t JOIN users u ON u.id = t.actor_id
		WHERE t.digest = $1 AND`+liveEnrol, z0.DigestOf(challenge), m.acct.loginMaxFailures.Get(ctx), m.idle(ctx)).Scan(&userID, &email) // #nosec G202 -- constants only
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	return userID, email, err == nil, err
}

var (
	errEnrolGone = errors.New("identity: the enrolment challenge is not live")
	errFactorOn  = errors.New("identity: a second factor was confirmed meanwhile: this challenge is for a login that no longer needs it")
)

// factorOnSQL reads whether a factor of the user's set ($1) is on: the authenticator or a passkey. The forced enrolment is for a user who has none,
// so its two steps read it in their own transaction: a challenge issued before a passkey was registered enrols nothing after it (the TOTP's own
// state, identity.totp_on, stays the guard of the authenticator's row).
// Law: IdentityPredicates.factor_on_set
const factorOnSQL = `SELECT identity.factor_on($1)`

// enrolSecret makes the unconfirmed factor of the user the challenge is for (it replaces an older unconfirmed one) and returns its secret in
// letters and as an otpauth link. With reuse an unconfirmed factor that is still within confirm_ttl is kept and shown again (the page shows
// what the person scanned after a wrong code). It is a Do as the module's handler: core seals and opens the secret for it alone (Tx.Seal, Tx.Open).
// The errors: errEnrolGone (no live challenge), errFactorOn (a factor of the set is on: the authenticator, or a passkey registered since the
// challenge), or the database's.
func (m *Identity) enrolSecret(ctx context.Context, challenge string, reuse bool) (userID, text, uri string, err error) {
	userID, email, ok, err := m.enrolUser(ctx, challenge)
	switch {
	case err != nil:
		return "", "", "", err
	case !ok:
		return "", "", "", errEnrolGone
	}
	fresh := make([]byte, totpBytes)
	_, _ = rand.Read(fresh) // never fails (Go 1.24)
	d, tries, idle, window := z0.DigestOf(challenge), m.acct.loginMaxFailures.Get(ctx), m.idle(ctx), m.acct.confirmTTL.Get(ctx).Seconds()
	var live, enabled bool
	var secret []byte
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		tx := platform.SQL(dtx)
		live, enabled, secret = false, false, fresh
		if e := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM token t WHERE t.digest = $1 AND`+liveEnrol+`)`, d, tries, idle).Scan(&live); e != nil || !live { // #nosec G202 -- constants only
			return e
		}
		if e := tx.QueryRow(ctx, factorOnSQL, userID).Scan(&enabled); e != nil || enabled { // a factor of the set came on since the challenge (a passkey)
			return e
		}
		if reuse {
			var id, old string
			// only the secret made for THIS challenge: another challenge of the user never sees it
			switch e := tx.QueryRow(ctx, `SELECT id::text, secret FROM mfa WHERE user_id = $1 AND `+pendingSQL+` AND challenge = $3`, userID, window, d).Scan(&id, &old); {
			case errors.Is(e, pgx.ErrNoRows):
			case e != nil:
				return e
			default:
				if s, e := openSecret(dtx, id, old); e == nil {
					secret = s
					return nil
				}
			}
		}
		at := z0.At(dtx.Context())
		applied, e := pendingFactor(dtx, userID, fresh, d, at, at.Add(m.acct.confirmTTL.Get(ctx)))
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
// POST /users/{id}/enrol_authenticator does (it replaces an unconfirmed one).
// ponytail: no cap on how often one challenge asks for a secret; the challenge lives identity.mfa.login_ttl and needs the password.
func (m *Identity) loginEnrol(w http.ResponseWriter, r *http.Request) {
	b, ok := enrolChallengeBody.Read(w, r)
	if !ok {
		return
	}
	_, text, uri, err := m.enrolSecret(r.Context(), asString(b["challenge"]), false)
	switch {
	case errors.Is(err, errEnrolGone):
		badCode(w)
	case errors.Is(err, errFactorOn):
		problem(w, http.StatusConflict, "factor_enabled", "a second factor is on", 0) // the authenticator or a passkey (identity.factor_on)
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
// POST /users/{id}/confirm_authenticator), spends the challenge, turns the factor on and calls issue, in the same transaction, with the methods `pwd otp mfa`;
// issue asks the rows of session first. Nothing of it is kept when issue refuses (loginForbidden: the transaction rolls back). A wrong code
// counts a try on the challenge (loginRefused), and the throttle of the account counts it too (loginThrottled). A user who has a factor of the
// set on by now (a passkey registered since the challenge) enrols nothing: loginRefused, nothing written.
func (m *Identity) confirmEnrol(r *http.Request, challenge, code string, issue func(dtx z0.Tx, userID string, amr []string) error) (out enrolled, st loginStatus, wait time.Duration, err error) {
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
	d, tries, idle := z0.DigestOf(challenge), m.acct.loginMaxFailures.Get(ctx), m.idle(ctx)
	var email string
	var shown []string
	var done bool
	err = m.tellDo(ctx, z0.AsHandler(m.self), func(dtx z0.Tx, tell func(Message) error) error { // the action confirm_authenticator of the user is the module's confirmed fact (no row), for the person's own record
		tx := platform.SQL(dtx)
		email, done = "", false
		var amr string
		e := tx.QueryRow(ctx, `SELECT amr FROM token t WHERE t.digest = $1 AND`+liveEnrol, d, tries, idle).Scan(&amr) // #nosec G202 -- constants only
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		var on bool // a factor of the set came on since the challenge (a passkey): the login it was for no longer enrols
		if e = tx.QueryRow(ctx, factorOnSQL, userID).Scan(&on); e != nil || on {
			return cmp.Or(e, errFactorOn)
		}
		// only the factor made for THIS challenge: not another challenge's, not one of POST /users/{id}/enrol_authenticator (its challenge is NULL)
		step, right, _, e := m.matchFactor(ctx, dtx, userID, code, pendingSQL+` AND challenge = $3`, m.acct.confirmTTL.Get(ctx).Seconds(), d)
		if e != nil {
			return e
		}
		if !right {
			_, e = tx.Exec(ctx, `UPDATE token t SET attempts = attempts + 1 WHERE t.digest = $1 AND`+liveEnrol, d, tries, idle) // #nosec G202 -- constants only
			return e
		}
		// the challenge is spent: its use ends it (as a rotation's does)
		if tag, e := tx.Exec(ctx, `UPDATE token t SET used_at = now(), `+endStamp+` WHERE t.digest = $1 AND`+liveEnrol, d, tries, idle); e != nil || tag.RowsAffected() != 1 { // #nosec G202 -- constants only
			return cmp.Or(e, errSpent)
		}
		var found bool
		if email, shown, found, e = m.confirmFactor(ctx, dtx, userID, step, locale(r), tell); e != nil || !found {
			return cmp.Or(e, errSpent)
		}
		if e = issue(dtx, userID, joinedAMR(strings.Fields(amr))); e != nil { // the rows may have changed since the challenge: nothing above is kept; they are asked on the Do's context, so a row reading the factor just written sees it
			return e
		}
		done = true
		return m.notice(dtx, Message{To: email, Purpose: PurposeFactorAdded, Locale: locale(r)}) // with the factor: a login the rows refuse rolls both back
	})
	switch {
	case errors.Is(err, errSessionRefused):
		m.event(r, "enrol", "denied", "user", userID)
		return out, loginForbidden, 0, nil
	case errors.Is(err, errSpent), errors.Is(err, errCannotAct), errors.Is(err, errFactorOn), err == nil && !done:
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
func (m *Identity) loginEnrolConfirm(w http.ResponseWriter, r *http.Request) {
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
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let this login in", 0)
	default:
		badCode(w)
	}
}

// enrolSubmit is POST /mfa/enrol of the provider: the first code of the new authenticator, from the page mfa_enrol. A right code confirms
// the factor, makes the browser session (the methods pwd otp mfa; the session of the request, if any, ends) and answers the page recovery_codes,
// the one time the codes are shown, whose form goes on with the request. A wrong code shows the page again with the same secret. With no challenge, in a
// login begun by a page of the application, it begins the enrolment of the person signed in ([Identity.beginEnrol]).
func (m *Identity) enrolSubmit(w http.ResponseWriter, r *http.Request) {
	id, _, ok := m.postedRequest(w, r)
	if !ok {
		return
	}
	challenge := r.PostFormValue("challenge")
	if challenge == "" && m.isReturn(id) { // the button of the login page: a person signed in asks to set one up
		m.beginEnrol(w, r, id)
		return
	}
	write, set := m.newBrowser(r)
	out, st, wait, err := m.confirmEnrol(r, challenge, strings.TrimSpace(r.PostFormValue("code")), write)
	switch st {
	case loginOK: // the recovery codes are shown now and never again: the page's form goes on to /consent, which judges the request (hint, max_age) as it does for any session
		set(w)
		m.page(w, r, Page{Name: "recovery_codes", Status: http.StatusOK, Request: id, Codes: out.recovery})
	case loginThrottled:
		w.Header().Set("Retry-After", retryAfter(wait))
		m.errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
	case loginBusy:
		m.busyPage(w, err)
	case loginForbidden:
		m.errorPage(w, http.StatusForbidden, "this application does not let you sign in")
	default:
		m.enrolPage(w, r, id, challenge, http.StatusUnauthorized, true)
	}
}

// enrolPage shows the page mfa_enrol for a live challenge: the secret (the one already made, when there is one), the otpauth link and the field
// of the code. A challenge that is gone (too many wrong codes, expired) is a page that says to sign in again, and one whose right code has turned the
// factor on (the button pressed twice, an answer that was lost) a page that says so and where new recovery codes are made: the first answer had them.
func (m *Identity) enrolPage(w http.ResponseWriter, r *http.Request, id, challenge string, status int, failed bool) {
	_, text, uri, err := m.enrolSecret(r.Context(), challenge, true)
	switch {
	case errors.Is(err, errEnrolGone) && m.enrolDone(r.Context(), challenge):
		to := accountPath // which leads through the sign-in when the lost answer had the session too
		if _, live, e := m.browser(r); (e != nil || !live) && m.paged.Load() {
			to = loginReturningTo(accountPath)
		}
		m.render(w, http.StatusConflict, "enrolled", to)
	case errors.Is(err, errEnrolGone), errors.Is(err, errFactorOn):
		next := "start again from the application"
		if m.isReturn(id) {
			next = "sign in again"
		}
		m.errorPageOf(w, http.StatusUnauthorized, "this sign-in has expired or ended, or the code was wrong too often: "+next, id)
	case err != nil:
		m.busyPage(w, err)
	default:
		m.page(w, r, Page{Name: "mfa_enrol", Status: status, Request: id, Challenge: challenge, CSRF: csrf(w, r), Failed: failed, Code: strings.TrimSpace(r.PostFormValue("code")), Secret: text, URI: uri})
	}
}

// enrolDone says the right code of this very challenge has turned the authenticator on, and it is on still (nobody has reset it since): the row of the challenge is spent, which an expired one, a revoked one and
// one of too many wrong codes are not. Only who holds the challenge can ask. A failed read is a no: the page then says to sign in again.
func (m *Identity) enrolDone(ctx context.Context, challenge string) (done bool) {
	err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM token WHERE digest = $1 AND kind = 'enrol' AND used_at IS NOT NULL AND identity.totp_on(actor_id))`, z0.DigestOf(challenge)).Scan(&done)
	return err == nil && done
}
