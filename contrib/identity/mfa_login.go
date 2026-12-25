// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The second step of a login. A first factor (a password, a code of a mail) of a user with a confirmed factor issues nothing: it makes a
// pending row of identity.token of kind mfa, and only a code of the factor or a recovery code against that row issues the tokens or the
// browser session.
const (
	prefixPending = "z0mf_"
	liveRow       = ` used_at IS NULL AND revoked_at IS NULL AND expires_at > now() AND attempts < $2` // $2: identity.mfa.pending_attempts
	livePending   = ` kind = 'mfa' AND` + liveRow                                                      // the second step of a login
	liveEnrol     = ` kind = 'enrol' AND` + liveRow                                                    // the forced enrolment (mfa_enrol.go): never read as the one above
)

// pendingLogin is what an issuing path returns instead of tokens or a session: the first factor passed and the second is asked.
type pendingLogin struct {
	challenge string
	ttl       time.Duration // the identity.mfa.pending_ttl the row was written with: the answer says the same
}

func (pendingLogin) Error() string { return "identity: the login needs its second factor" }

// pendingStep is asked by every path that issues a login from a first factor, in the transaction that would issue it: for a user with a
// confirmed factor it writes the pending row (amr is the first factor) and returns its challenge; for any other user it returns "". ttl is
// the life of the row: the caller reads identity.mfa.pending_ttl once, for the row and for its answer (a setting's snapshot may swap between two reads).
func (m *Module) pendingStep(ctx context.Context, tx pgx.Tx, userID string, amr []string, ttl time.Duration) (challenge string, err error) {
	tok, d := newToken(prefixPending)
	tag, err := tx.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, created_at)
		SELECT $1, gen_random_uuid(), 'mfa', $2, $3::uuid, '{}', '{}', now(), $4, now() + $5::float8 * interval '1 second', 'person', $6
		WHERE EXISTS (SELECT 1 FROM identity.mfa WHERE user_id = $3::uuid AND `+confirmedLive+`) AND `+canActSQL("$3"), d, newUUID(), userID, amr, ttl.Seconds(), z0.At(ctx))
	if err != nil || tag.RowsAffected() == 0 {
		return "", err
	}
	return tok, nil
}

// joinedAMR is what a login of two steps did (RFC 8176): the first factor and otp (a recovery code is a one-time password too), and mfa
// when the first factor was the password. A code of a mail is not an authenticator (SP 800-63B 5.1.3.1), so it makes no mfa.
func joinedAMR(first []string) []string {
	amr := append(slices.Clone(first), amrOTP)
	if slices.Contains(first, amrPassword) {
		amr = append(amr, amrMFA)
	}
	return amr
}

var errSpent = errors.New("identity: the pending login was spent meanwhile")

// secondStep judges the second factor of a pending login and, when it is right, spends the row and calls issue in the same transaction.
// loginRefused is every refusal of a challenge or a code but a TOTP code of a locked factor (loginLocked). The throttle is counted by the account before the code is judged, so a new
// challenge does not reset it (RFC 4226 7.3). A wrong code is counted on the row; a success forgives its throttle rows.
func (m *Module) secondStep(r *http.Request, challenge, code, recovery string, issue func(dtx z0.Tx, userID string, amr []string) error) (userID string, st loginStatus, wait time.Duration, err error) {
	ctx := r.Context()
	if !shaped(challenge, prefixPending) {
		return "", loginRefused, 0, nil
	}
	d, tries := digestOf(challenge), m.acct.pendingAttempts.Get(ctx)
	// whose account the attempt counts against; the transaction below reads the row again
	err = m.pool.QueryRow(ctx, `SELECT actor::text FROM identity.token WHERE digest = $1 AND`+livePending, d, tries).Scan(&userID) // #nosec G202 -- constants only
	if errors.Is(err, pgx.ErrNoRows) {
		return "", loginRefused, 0, nil
	}
	if err != nil {
		return "", loginBusy, 0, err
	}
	who := userID // a refusal answers no user, the record names the one it was for
	defer func() {
		if o := outcomes[st]; o != "" {
			m.event(r, "second_factor", o, "user", who, "factor", factorName(recovery))
		}
	}()
	ok, retry, ids, err := m.thr.attempt(ctx, "mfa", userID, m.addr(r), true)
	switch {
	case err != nil:
		return "", loginBusy, 0, err
	case !ok:
		return "", loginThrottled, retry, nil
	}
	var done bool
	var j judged
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		tx := dtx.SQL()
		done, j = false, judged{}
		var amr []string
		e := tx.QueryRow(ctx, `SELECT amr FROM identity.token t WHERE digest = $1 AND`+livePending+`
			AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.actor AND u.disabled_at IS NULL AND u.deleted_at IS NULL) AND t.created_at > `+cutS("t.actor"), d, tries).Scan(&amr) // #nosec G202 -- constants only
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		j, e = m.secondFactor(ctx, tx, userID, code, recovery)
		if e != nil {
			return e
		}
		if e = m.usedNotice(dtx, j, locale(r)); e != nil { // in this transaction: a login the rows refuse rolls the spent code and its notice back together
			return e
		}
		if !j.ok {
			_, e = tx.Exec(ctx, `UPDATE identity.token SET attempts = attempts + 1 WHERE digest = $1 AND`+livePending, d, tries) // #nosec G202 -- constants only
			return e
		}
		tag, e := tx.Exec(ctx, `UPDATE identity.token SET used_at = now() WHERE digest = $1 AND`+livePending, d, tries) // #nosec G202 -- constants only
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return errSpent // rolls the use of the code back
		}
		done = true
		return issue(dtx, userID, joinedAMR(amr))
	})
	if err == nil {
		m.lockedNotice(ctx, userID, j, locale(r)) // the count is committed: the lock never waits for its notice
	}
	switch {
	case errors.Is(err, errSessionRefused): // rolled back: the challenge, the code and the recovery code are as they were
		return "", loginForbidden, 0, nil
	case err == nil && j.locked:
		return "", loginLocked, 0, nil
	case errors.Is(err, errSpent), errors.Is(err, errCannotAct), err == nil && !done:
		return "", loginRefused, 0, nil
	case err != nil:
		return "", loginBusy, 0, err
	}
	m.thr.forgive(ctx, ids)
	return userID, loginOK, 0, nil
}

// mfaRequired is the answer of an API login whose first factor passed and whose user has a second one.
func mfaRequired(w http.ResponseWriter, challenge string, ttl time.Duration) {
	challenged(w, "mfa_required", "send a code of the second factor or a recovery code with the challenge", challenge, ttl)
}

// challenged is a 401 that carries a challenge to answer, and no token.
func challenged(w http.ResponseWriter, code, detail, challenge string, ttl time.Duration) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": http.StatusUnauthorized, "title": http.StatusText(http.StatusUnauthorized), "code": code,
		"detail": detail, "challenge": challenge, "expires_in": int(ttl / time.Second)})
}

// loginMFA is POST {Prefix}/login/mfa: {challenge, code} or {challenge, recovery_code}, answered with the tokens of a login.
func (m *Module) loginMFA(w http.ResponseWriter, r *http.Request) {
	body, ok := mfaLoginBody.Read(w, r)
	if !ok {
		return
	}
	challenge, code, recovery := asString(body["challenge"]), asString(body["code"]), asString(body["recovery_code"])
	if (code == "") == (recovery == "") { // the one rule of the body that a member alone cannot say (its Comment says it too)
		problem(w, http.StatusBadRequest, "invalid_record", "give code or recovery_code", 0)
		return
	}
	fam := newUUID()
	var p pair
	_, st, wait, err := m.secondStep(r, challenge, code, recovery, m.pairWriter(fam, &p))
	switch st {
	case loginOK:
		writeJSON(w, http.StatusOK, p.json())
	case loginThrottled:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", wait)
	case loginBusy:
		busy(w, "the second step could not be decided", err)
	case loginLocked:
		problem(w, http.StatusUnauthorized, factorLocked.code, factorLocked.detail, 0)
	case loginForbidden:
		problem(w, http.StatusForbidden, "access_denied", "the rules of this application do not let this login in", 0)
	default:
		badCode(w)
	}
}

// mfaSubmit is POST /mfa of the provider: the second step of its login page. One field takes a code of the authenticator (6 digits) or a
// recovery code.
func (m *Module) mfaSubmit(w http.ResponseWriter, r *http.Request) {
	id, areqd, ok := m.postedRequest(w, r)
	if !ok {
		return
	}
	challenge, code, recovery := r.PostFormValue("challenge"), strings.TrimSpace(r.PostFormValue("code")), ""
	if len(code) != totpDigits {
		code, recovery = "", code
	}
	write, set := m.newBrowser(r)
	user, st, wait, err := m.secondStep(r, challenge, code, recovery, write)
	switch st {
	case loginOK:
		set(w)
		m.signedIn(w, r, areqd, id, user)
	case loginThrottled:
		w.Header().Set("Retry-After", retryAfter(wait))
		errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
	case loginBusy:
		busyPage(w, err)
	case loginForbidden:
		errorPage(w, http.StatusForbidden, "this application does not let you sign in")
	default:
		m.page(w, r, Page{Name: "mfa", Status: http.StatusUnauthorized, Request: id, Challenge: challenge, CSRF: csrf(w), Failed: true, Locked: st == loginLocked})
	}
}
