// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The second step of a login. A first factor (a password, a code of a mail) of a user with a confirmed factor issues nothing: it makes a
// pending row of token of kind mfa, and only a code of the factor or a recovery code against that row issues the tokens or the
// browser session.
const (
	prefixPending = "z0mf_"
	// liveRow is a pending row of token (alias t) that is unused, has judged fewer than $2 tries (identity.mfa.login_max_failures) and is live
	// (identity.session_live: not revoked or expired, of a user who can act, above the user's cut S).
	liveRow = ` t.used_at IS NULL AND t.attempts < $2 AND identity.session_live(t, NULL)`
	// livePending is the second step of a login. One begun from a browser session (t.sid, its family) lives no longer than that session does ($3 the
	// idle limit of [Identity.idle]); one begun at a first factor has no session (NULL).
	livePending = ` t.kind = 'mfa' AND` + liveRow + `
		AND (t.sid IS NULL OR EXISTS (SELECT 1 FROM token b WHERE b.kind = 'browser' AND b.family = t.sid AND identity.session_live(b, $3)))`
)

// liveEnrol is the enrolment of a login (mfa_enrol.go), never read as the one above. One begun from a browser session lives while the login of that
// session is fresh (reauthWindow), as the enrolment asked when it began. A read, a wrong code's count and the confirm all have the condition in their own
// transaction. Anomaly admitted: a confirm in flight may commit after an end of the session that it did not see, as if it had come just before it.
var liveEnrol = ` t.kind = 'enrol' AND` + liveRow + `
		AND (t.sid IS NULL OR EXISTS (SELECT 1 FROM token b WHERE b.kind = 'browser' AND b.family = t.sid AND identity.login_fresh(b, $3, ` +
	strconv.Itoa(int(reauthWindow/time.Second)) + `)))`

// pendingLogin is what an issuing path returns instead of tokens or a session: the first factor passed and the second is asked.
type pendingLogin struct {
	challenge string
	ttl       time.Duration // the identity.mfa.login_ttl the row was written with: the answer says the same
}

func (pendingLogin) Error() string { return "identity: the login needs its second factor" }

// pendingStep is asked by every path that issues a login from a first factor, in the transaction that would issue it: for a user with a
// confirmed factor it writes the pending row (amr is the first factor) and returns its challenge; for any other user it returns "". ttl is
// the life of the row: the caller reads identity.mfa.login_ttl once, for the row and for its answer (a setting's snapshot may swap between two reads).
// session is the browser session it is begun from, with which it ends (livePending), "" at a first factor.
func (m *Identity) pendingStep(ctx context.Context, tx pgx.Tx, userID string, amr []string, session string, ttl time.Duration) (challenge string, err error) {
	tok, d := newToken(prefixPending)
	tag, err := tx.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, created_at, sid)
		SELECT $1, 'mfa', $2, $3, '', '', now(), $4, now() + $5::float8 * interval '1 second', 'person', $6, nullif($7, '')
		WHERE identity.factor_on($3::uuid) AND identity.can_login($3::uuid) AND $6::timestamptz > identity.cut('S', $3::uuid)`, d, newUUID(), userID, list(amr), ttl.Seconds(), z0.At(ctx), session)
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

// stepJudge judges the second factor of a pending login of userID, in dtx, the transaction that spends the login: a code of the authenticator or
// a recovery code ([Identity.codeJudge]), or a passkey ([Identity.passkeyFactor]).
type stepJudge func(ctx context.Context, dtx z0.Tx, userID string) (judged, error)

// codeJudge is the stepJudge of a code of the authenticator, or of a recovery code when recovery is not empty.
func (m *Identity) codeJudge(code, recovery string) stepJudge {
	return func(ctx context.Context, dtx z0.Tx, userID string) (judged, error) {
		return m.secondFactor(ctx, dtx, userID, code, recovery)
	}
}

// secondStep judges the second factor of a pending login (factor names it in the record: totp, recovery or passkey) and, when it is right, spends
// the row and calls issue in the same transaction with the methods amrOf makes of the first factor's. loginRefused is every refusal of a challenge
// or a factor but a TOTP code of a locked factor (loginLocked). The throttle is counted by the account before the factor is judged, so a new
// challenge does not reset it (RFC 4226 7.3). A wrong factor is counted on the row; a success forgives its throttle rows.
func (m *Identity) secondStep(r *http.Request, challenge, factor string, judge stepJudge, amrOf func([]string) []string, issue func(dtx z0.Tx, userID string, amr []string) error) (userID string, st loginStatus, wait time.Duration, err error) {
	ctx := r.Context()
	if !shaped(challenge, prefixPending) {
		return "", loginRefused, 0, nil
	}
	d, tries, idle := z0.DigestOf(challenge), m.acct.loginMaxFailures.Get(ctx), m.idle(ctx)
	// whose account the attempt counts against; the transaction below reads the row again
	err = m.pool.QueryRow(ctx, `SELECT t.actor_id::text FROM token t WHERE t.digest = $1 AND`+livePending, d, tries, idle).Scan(&userID) // #nosec G202 -- constants only
	if errors.Is(err, pgx.ErrNoRows) {
		return "", loginRefused, 0, nil
	}
	if err != nil {
		return "", loginBusy, 0, err
	}
	who := userID // a refusal answers no user, the record names the one it was for
	defer func() {
		if o := outcomes[st]; o != "" {
			m.event(r, "second_factor", o, "user", who, "factor", factor)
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
	err = m.tellDo(ctx, z0.AsHandler(m.self), func(dtx z0.Tx, tell func(Message) error) error {
		tx := platform.SQL(dtx)
		done, j = false, judged{}
		var amr string
		e := tx.QueryRow(ctx, `SELECT t.amr FROM token t WHERE t.digest = $1 AND`+livePending, d, tries, idle).Scan(&amr) // #nosec G202 -- constants only
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		j, e = judge(ctx, dtx, userID)
		if e != nil {
			return e
		}
		if e = m.usedNotice(dtx, j, locale(r)); e != nil { // in this transaction: a login the rows refuse rolls the spent code and its notice back together
			return e
		}
		if !j.ok {
			if _, e = tx.Exec(ctx, `UPDATE token t SET attempts = attempts + 1 WHERE t.digest = $1 AND`+livePending, d, tries, idle); e != nil { // #nosec G202 -- constants only
				return e
			}
			return lockedNotice(tell, j, locale(r)) // in the count's transaction; a refused notice runs it again without (tellDo)
		}
		// the pending row is spent: its use ends it (as a rotation's does)
		tag, e := tx.Exec(ctx, `UPDATE token t SET used_at = now(), `+endStamp+` WHERE t.digest = $1 AND`+livePending, d, tries, idle) // #nosec G202 -- constants only
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return errSpent // rolls the use of the code back
		}
		done = true
		return issue(dtx, userID, amrOf(strings.Fields(amr)))
	})
	if err == nil {
		logLocked(userID, j)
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
	challenged(w, "mfa_required", "send a code of the second factor or a recovery code with the challenge, or answer it with a passkey", challenge, ttl)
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
func (m *Identity) loginMFA(w http.ResponseWriter, r *http.Request) {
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
	_, st, wait, err := m.secondStep(r, challenge, factorName(recovery), m.codeJudge(code, recovery), joinedAMR, m.pairWriter(fam, &p))
	switch st {
	case loginOK:
		writeJSON(w, http.StatusOK, p.json())
	case loginThrottled:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", wait)
	case loginBusy:
		busy(w, "the second step could not be decided", err)
	case loginLocked:
		problem(w, http.StatusUnauthorized, authenticatorLocked.code, authenticatorLocked.detail, 0)
	case loginForbidden:
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let this login in", 0)
	default:
		badCode(w)
	}
}

// mfaSubmit is POST /mfa of the provider: the second step of its login page. One field takes a code of the authenticator (6 digits) or a
// recovery code.
func (m *Identity) mfaSubmit(w http.ResponseWriter, r *http.Request) {
	id, areqd, ok := m.postedRequest(w, r)
	if !ok {
		return
	}
	challenge, code, recovery := r.PostFormValue("challenge"), strings.TrimSpace(r.PostFormValue("code")), ""
	typed := code // which stays in its field, to be mended
	if len(code) != totpDigits {
		code, recovery = "", code
	}
	write, set := m.newBrowser(r)
	user, st, wait, err := m.secondStep(r, challenge, factorName(recovery), m.codeJudge(code, recovery), joinedAMR, write)
	switch st {
	case loginOK:
		set(w)
		m.signedIn(w, r, areqd, id, user)
	case loginThrottled:
		w.Header().Set("Retry-After", retryAfter(wait))
		m.errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
	case loginBusy:
		m.busyPage(w, err)
	case loginForbidden:
		m.errorPage(w, http.StatusForbidden, "this application does not let you sign in")
	default:
		m.page(w, r, Page{Name: "mfa", Status: http.StatusUnauthorized, Request: id, Challenge: challenge, CSRF: csrf(w, r), Failed: true, Locked: st == loginLocked, Code: typed})
	}
}
