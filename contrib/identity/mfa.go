// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The second factors of a person: a TOTP authenticator here, the passkeys in passkey.go, and one set of recovery codes for the person, whatever the factors
// are: the first factor brings it, a code stands in for a factor at a second step, and the last factor takes it along (identity.mfa_summary). What may
// touch them is a fact about the credential (an access token of the person's own login), not a row of the policy; where a second factor is asked for
// after a login is a row on $request.amr.
const (
	recoveryCodes = 10
	recoveryChars = 26 // rand.Text without the letter L ([newRecovery]): 128.8 random bits
)

// decayedFailures is the count of wrong TOTP codes of a factor now: failures halved for each whole hour since failed_at. The clamp
// greatest(0, ...) keeps the count when failed_at lies in the future (a clock stepped back); least(31, ...) keeps the shift defined; a NULL
// failed_at is no decay (greatest ignores a NULL).
const decayedFailures = `(failures >> least(31, greatest(0, floor(extract(epoch FROM now() - failed_at) / 3600))::int))`

// factorNo is a refusal a transaction of the second factor decided on; it wrote nothing but the count of a wrong code (and the notice that this
// code reached the cap, [lockedNotice]).
type factorNo struct {
	status       int
	code, detail string
}

var (
	factorBadCode           = &factorNo{http.StatusForbidden, "invalid_code", "the code is wrong, used or expired"}
	authenticatorEnabled    = &factorNo{http.StatusConflict, "authenticator_enabled", "the authenticator is on: remove it first"}
	authenticatorNotEnabled = &factorNo{http.StatusConflict, "authenticator_not_enabled", "no authenticator is on"}
	factorNotEnabled        = &factorNo{http.StatusConflict, "factor_not_enabled", "no second factor is on, so there are no recovery codes: add a passkey or an authenticator first"}
	authenticatorLocked     = &factorNo{http.StatusForbidden, "authenticator_locked", authenticatorLockedDetail}
)

const (
	authenticatorLockedDetail = "too many codes of the authenticator were wrong: use a recovery code"
	factorWhat                = "the second factor could not be changed" // the 503 text of the factor routes
)

// callerStale is what fn returns to ask for the step-up (a login within reauthWindow) when only fn can tell it is needed.
var callerStale = &factorNo{}

// callerTx runs fn in one [z0.Do] (SERIALIZABLE) as auth, with the caller's token judged in the same transaction and handed to fn
// (needFresh: a login within reauthWindow, unless the current password already proved the caller). A factor is the module's own confirmed
// fact, so its routes pass [z0.AsHandler] (no row, no actor); a write the person asked for passes [z0.AsHandlerFor] with the request's
// principal, so the write carries them. what is the 503 text. It answers every refusal itself and returns done when fn did its work, and refused
// when fn's refusal (its factorNo) was COMMITTED (what it wrote, a wrong code's count, is kept): a transaction that failed, a token that is gone
// or stale and a refusal of the rows are neither, so a record that says "refused" is true.
func (m *Identity) callerTx(w http.ResponseWriter, r *http.Request, c caller, needFresh bool, what string, auth z0.Authority, fn func(z0.Tx, tokenRow) (*factorNo, error)) (done, refused bool) {
	return m.callerTell(w, r, c, needFresh, what, auth, func(dtx z0.Tx, t tokenRow, _ func(Message) error) (*factorNo, error) { return fn(dtx, t) })
}

// callerTell is callerTx whose fn may queue, by tell, the notice of a write that must commit whatever its notice does ([Identity.tellDo]).
func (m *Identity) callerTell(w http.ResponseWriter, r *http.Request, c caller, needFresh bool, what string, auth z0.Authority, fn func(z0.Tx, tokenRow, func(Message) error) (*factorNo, error)) (done, refused bool) {
	var gone, stale bool
	var no *factorNo
	err := m.tellDo(r.Context(), auth, func(dtx z0.Tx, tell func(Message) error) error {
		gone, stale, no = false, false, nil
		t, found, err := tokenOf(r.Context(), platform.SQL(dtx), c.tokenID, c.id, m.idle(r.Context()))
		switch {
		case err != nil:
			return err
		case !found:
			gone = true
		case needFresh && !c.viaCurrent && !t.fresh:
			stale = true
		default:
			if no, err = fn(dtx, t, tell); no == callerStale {
				no, stale = nil, true
			}
		}
		return err
	})
	switch code, msg := ruleCode(err); {
	case code == ruleLastSignIn: // a refusal the person can do something about, and no fault to log: as core answers it at DELETE /passkeys/{id}
		problem(w, http.StatusUnprocessableEntity, "database_refused", msg, 0)
	// The rows of the app refuse the write the person asked for, or the check of a reference refuses it (a target the person may not get, such as
	// their own user when no row lets them): z0.Code names a refusal of the body, which is not "try again" (the code itself is core's, no second copy of it
	// here). Any other invalid body is the module's own fault, so it is logged by busy and answers 503 as every fault of the module does.
	case errors.Is(err, z0.ErrForbidden), errors.Is(err, z0.ErrNotFound), z0.Code(err) != "": // (not found: they hide the person's own record from the write too)
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let you do this", 0)
	case conflict(err): // a unique index refused the write, still there after the one run again: 409, never a 503 (the link of a pair that is linked)
		problem(w, http.StatusConflict, "unique_conflict", "a record with these values already exists", 0)
	case err != nil:
		busy(w, what, err)
	case gone:
		tokenGone(w)
	case stale:
		staleLogin(w, r)
	case no != nil:
		problem(w, no.status, no.code, no.detail, 0)
		return false, true
	default:
		return true, false
	}
	return false, false
}

// The bodies of the four overrides of the second factor: the route's document and the handler's read are each one declaration. The code and
// the passwords are Secret: no 400 and no log echoes them.
var (
	// enrolBody is the body of enrol_authenticator and regenerate_recovery_codes: the current password, or none within a fresh login.
	enrolBody = z0.Body{z0.String("current").MaxLen(maxPassword).Optional().Secret()}
	// confirmBody is the body of confirm_authenticator: the first code of the new authenticator.
	confirmBody = z0.Body{z0.String("code").MaxLen(64).Secret()}
	// removeBody is the body of remove_authenticator: the current password (or a fresh login) and exactly one of a code or a recovery code.
	removeBody = z0.Body{
		z0.String("current").MaxLen(maxPassword).Optional().Secret(),
		z0.String("code").MaxLen(64).Optional().Secret(),
		z0.String("recovery_code").MaxLen(64).Optional().Secret(),
	}
)

// lockUser takes the row of the user (FOR NO KEY UPDATE) before a transaction of the second factor writes anything: the triggers of mfa and
// recovery write the row of the user too, so every writer takes it first and two of one user go one after the other.
func lockUser(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `SELECT FROM users WHERE id = $1 FOR NO KEY UPDATE`, id)
	return err
}

// totpIssuer is the name an authenticator app shows: the host of the issuer, or of the resource.
func (m *Identity) totpIssuer() string {
	from := m.cfg.Issuer
	if from == "" {
		from = m.cfg.Resource
	}
	if u, err := url.Parse(from); err == nil && u.Host != "" {
		return u.Host
	}
	return from
}

// mfaEnrol is the override of the action enrol_authenticator of the user, POST /users/{id}/enrol_authenticator (a person's own login, no Via, else 403 with nothing
// written): it writes an unconfirmed factor (it replaces an older unconfirmed one) and answers its secret, once. The rows of the app judge the action;
// the secret is sealed by core at the row's address (Tx.Seal) and is in no record, event or outbox row, and each call draws a new one. A user whose
// address is not verified enrols nothing (403 verified_email_required).
func (m *Identity) mfaEnrol(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personOnSelf(w, r)
	if !ok {
		return
	}
	b, ok := enrolBody.Read(w, r)
	if !ok {
		return
	}
	c, ok := m.reauth(w, r, "mfa-enrol", p, tokenID, asString(b["current"]))
	if !ok {
		return
	}
	secret := make([]byte, totpBytes)
	_, _ = rand.Read(secret) // never fails (Go 1.24)
	if done, _ := m.callerTx(w, r, c, true, factorWhat, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		if err := lockUser(r.Context(), platform.SQL(dtx), c.id); err != nil {
			return nil, err
		}
		var on bool // an authenticator on is no enrolment at all, whoever asks
		if err := platform.SQL(dtx).QueryRow(r.Context(), `SELECT identity.totp_on($1)`, c.id).Scan(&on); err != nil || on {
			return authenticatorEnabled, err
		}
		if no, err := credentialOK(dtx, c, p, t); no != nil || err != nil {
			return no, err
		}
		switch err := unverified(r.Context(), platform.SQL(dtx), c.id); {
		case errors.Is(err, errUnverified):
			return verifiedRequired, nil
		case err != nil:
			return nil, err
		}
		at := z0.At(dtx.Context())
		applied, err := pendingFactor(dtx, c.id, secret, "", at, at.Add(m.acct.confirmTTL.Get(r.Context())))
		switch {
		case err != nil:
			return nil, err
		case !applied: // a factor is on: nothing was written, and no action was made
			return authenticatorEnabled, nil
		}
		return nil, actUser(dtx, c.id, userActionEnrolAuthenticator, nil) // a refusal of the rows rolls the factor back with it
	}); !done {
		return
	}
	text := base32Plain.EncodeToString(secret)
	writeJSON(w, http.StatusCreated, map[string]string{"secret": text, "uri": otpauthURI(m.totpIssuer(), c.email, text)})
}

// newSet is the ONE way a person gets recovery codes: a new set takes the place of the one before, whoever drew that, in the transaction dtx, and the
// person is told by a mail of the same transaction. A factor of theirs is on, and is written before the codes: with none the database keeps none. shown
// is answered once and kept nowhere.
// Law: ResetFactors.others_codes_stay
func newSet(dtx z0.Tx, user, email, loc string, tell func(Message) error) (shown []string, err error) {
	shown, digests := newRecovery()
	replaced, err := replaceRecovery(dtx.Context(), platform.SQL(dtx), user, digests)
	if err != nil {
		return nil, err
	}
	purpose := PurposeRecoveryCodesMade
	if replaced { // whoever had none is not told that the ones before do not work
		purpose = PurposeRecoveryCodesRenewed
	}
	return shown, tell(Message{To: email, Purpose: purpose, Locale: loc})
}

// firstCodes is newSet for a person who has turned a factor on, in dtx, and has no unused code: with the first factor, or later when none is left. Whoever has
// some keeps them, and the answer is an empty list. The caller holds the row of the user, so that of two factors at once one brings the set.
//
// A table of mail that does not admit this purpose, one that lists the purposes of before, must not refuse the factor: tell is that of a
// [Identity.tellDo], which keeps the write and logs the refusal. The person is told of the factor itself in any case, and by words that name the codes.
// Law: ResetFactors.first_brings
func firstCodes(dtx z0.Tx, user, email, loc string, tell func(Message) error) (shown []string, err error) {
	var left bool
	if err = platform.SQL(dtx).QueryRow(dtx.Context(), `SELECT EXISTS (SELECT 1 FROM recovery WHERE user_id = $1 AND used_at IS NULL AND deleted_at IS NULL)`, user).Scan(&left); err != nil || left {
		return []string{}, err
	}
	return newSet(dtx, user, email, loc, tell)
}

// typedRecovery is a code as it was drawn, from one in capitals as a person typed it. The alphabet of a code (RFC 4648 base32) has no 0, 1 or 8, so each of
// them is the letter it looks like, and no text that was a code before is another one now.
var typedRecovery = strings.NewReplacer("-", "", " ", "", "0", "O", "1", "I", "8", "B")

// newRecovery makes a set of recovery codes: what the person is shown, once, and what is stored (the digest of each, z0.DigestOf). A code has no L, so that a
// 1 stands for I alone: 31 letters and digits are left for each of the 26 places, 128.8 bits.
func newRecovery() (shown, digests []string) {
	for range recoveryCodes {
		s := rand.Text()
		for strings.Contains(s, "L") { // (more than one draw in two has one)
			s = rand.Text()
		}
		shown = append(shown, s[:5]+"-"+s[5:10]+"-"+s[10:15]+"-"+s[15:20]+"-"+s[20:])
		digests = append(digests, z0.DigestOf(s))
	}
	return shown, digests
}

// replaceRecovery deletes the codes of the user and writes the new set, only while the user can act, read in the insert: a user
// who cannot act gets none, errCannotAct. replaced says that one of them was still good.
func replaceRecovery(ctx context.Context, tx pgx.Tx, userID string, digests []string) (replaced bool, err error) {
	if err = tx.QueryRow(ctx, `WITH d AS (DELETE FROM recovery WHERE user_id = $1 RETURNING used_at) SELECT EXISTS (SELECT 1 FROM d WHERE used_at IS NULL)`, userID).Scan(&replaced); err != nil {
		return false, err
	}
	return replaced, wrote(tx.Exec(ctx, `INSERT INTO recovery (user_id, digest) SELECT $1, d FROM unnest($2::text[]) d WHERE identity.can_login($1::uuid)`, userID, digests))
}

// pendingFactor writes the unconfirmed authenticator of the user, replacing an older unconfirmed one (or one the user's last mark cut), as the
// module's handler: the secret sealed by core at the address of the row (a new id at each write, so a seal never opens at another row) and only
// while the user can act, read in the statement. challenge is the enrolment's digest ("": NULL, the factor of POST
// /users/{id}/enrol_authenticator). applied is false when the authenticator is on (identity.totp_on), or the user cannot act.
func pendingFactor(dtx z0.Tx, user string, secret []byte, challenge string, at, until time.Time) (applied bool, err error) {
	id := newUUID()
	sealed, err := platform.Seal(dtx, "mfa", "secret", id, base64.StdEncoding.EncodeToString(secret))
	if err != nil {
		return false, err
	}
	tag, err := platform.SQL(dtx).Exec(dtx.Context(), `INSERT INTO mfa AS f (id, user_id, secret, challenge, created_at, pending_until) SELECT $1, $2, $3, $4, $5, $6 WHERE identity.can_login($2::uuid)
		ON CONFLICT (user_id) DO UPDATE SET id = excluded.id, secret = excluded.secret, last_step = 0, created_at = excluded.created_at, pending_until = excluded.pending_until,
		  challenge = excluded.challenge, failures = 0, failed_at = NULL, locked_until = NULL, confirmed_at = NULL, version = f.version + 1, updated_at = now()
		WHERE NOT identity.totp_on(f.user_id)`, id, user, sealed, orNull(challenge), at, until)
	return tag.RowsAffected() == 1, err
}

// pendingSQL is the condition on mfa that its row is an authenticator of the user waiting for its first code: the authenticator is not on, made
// above the user's cut F and within identity.mfa.confirm_ttl ($2, in seconds).
const pendingSQL = `NOT identity.totp_on(user_id) AND created_at > identity.cut('F', user_id) AND created_at > now() - $2::float8 * interval '1 second'`

// confirmSQL proves the pending authenticator of the user $1 with the step $2 at the instant $3, its confirmed_at: the authenticator is not on,
// the row and the stamp are both above the user's cut F. It returns the user's address; no row is a refusal.
const confirmSQL = `UPDATE mfa f SET last_step = $2, confirmed_at = $3 WHERE user_id = $1 AND NOT identity.totp_on(user_id) AND last_step < $2
	AND created_at > identity.cut('F', user_id) AND $3::timestamptz > identity.cut('F', user_id)
	RETURNING (SELECT email FROM users u WHERE u.id = f.user_id)`

// confirmFactor turns the unconfirmed authenticator of the user on with the step of the code that proved it (last_step too: that code is not
// accepted again as a second step), stamped with the instant of the Do (confirmed_at, which the trigger folds into users.mfa_confirmed_at, the
// one copy of "a factor is on"), gives the person recovery codes when they have none ([firstCodes]) and makes the action confirm_authenticator. A confirm stamped at or below the user's cut
// F (a replica whose clock lags the enrolment's) is refused in its transaction, as a row made at or below it is. found is false when no
// unconfirmed authenticator of the user is left.
// Law: IdentityPredicates.factor_column_exact
// The control, a confirm stamped below the cut: IdentityPredicates.lagging_confirm_splits.
func (m *Identity) confirmFactor(ctx context.Context, dtx z0.Tx, user string, step int64, loc string, tell func(Message) error) (email string, codes []string, found bool, err error) {
	err = platform.SQL(dtx).QueryRow(ctx, confirmSQL, user, step, z0.At(dtx.Context())).Scan(&email)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil, false, nil
	case err != nil:
		return "", nil, false, err
	}
	if codes, err = firstCodes(dtx, user, email, loc, tell); err != nil {
		return "", nil, false, err
	}
	return email, codes, true, markFactor(dtx, user, true)
}

// judged is what [Identity.secondFactor] decided: ok when the code was accepted and spent; locked when a TOTP code was not judged because
// the factor has too many failures; tell, the user's address, when this refusal is the one that reached the cap (told in the same transaction by
// [lockedNotice]); used, the user's address, when the code accepted was a recovery code (told in the same transaction by [Identity.usedNotice]).
type judged struct {
	ok, locked bool
	tell, used string
}

// secondFactor judges a second factor of the user in dtx, a Do as the module's handler (the secret opens for it alone): a recovery code when
// recovery is not empty, while any factor of the person is on (the codes are the person's: one who has only passkeys has them too), else a TOTP code of the confirmed factor. What it accepts it spends by ONE conditional UPDATE, and a success of either
// kind ends the count of failures. A TOTP code that was compared and refused (a right code of a spent step too) adds one failure, up to
// identity.mfa.max_failures, from where no TOTP code is judged (RFC 4226 7.2); the caller must commit the Do for a refusal too, whatever the notice
// of the lock does ([lockedNotice] in a [Identity.tellDo]). A factor whose seal does not open counts nothing, or a deployment with a wrong key would lock every
// person. The caller has passed the throttle (kind "mfa", keyed by the user) and commits what the factor was for in the same transaction. A code is a second
// step and nothing else: no route takes one without a first factor or a login before it.
// Law: ResetFactors.code_after_first
func (m *Identity) secondFactor(ctx context.Context, dtx z0.Tx, userID, code, recovery string) (judged, error) {
	tx := platform.SQL(dtx)
	if recovery != "" {
		s := typedRecovery.Replace(strings.ToUpper(recovery))
		if len(s) != recoveryChars {
			return judged{}, nil
		}
		var email string
		// Law: Mfa.codes_of_the_set
		err := tx.QueryRow(ctx, `UPDATE recovery r SET used_at = now() WHERE user_id = $1 AND digest = $2 AND used_at IS NULL AND deleted_at IS NULL AND identity.factor_on($1)
			RETURNING (SELECT email FROM users u WHERE u.id = r.user_id)`, userID, z0.DigestOf(s)).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return judged{}, nil
		}
		if err != nil {
			return judged{}, err
		}
		_, err = tx.Exec(ctx, `UPDATE mfa SET failures = 0, failed_at = NULL, locked_until = NULL WHERE user_id = $1`, userID)
		return judged{ok: err == nil, used: email}, err
	}
	limit := m.thrSet.maxFailures.Get(ctx)
	var locked bool
	err := tx.QueryRow(ctx, `SELECT `+decayedFailures+` >= $2 FROM mfa WHERE user_id = $1 AND identity.totp_on(user_id)`, userID, limit).Scan(&locked)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return judged{}, nil
	case err != nil || locked:
		return judged{locked: locked}, err
	}
	step, ok, opened, err := m.matchFactor(ctx, dtx, userID, code, `identity.totp_on(user_id)`)
	if err != nil || !opened {
		return judged{}, err
	}
	if ok {
		// RFC 6238 5.2: a step, and every step before it, is accepted once
		tag, err := tx.Exec(ctx, `UPDATE mfa SET last_step = $2 WHERE user_id = $1 AND identity.totp_on(user_id) AND last_step < $2 AND `+decayedFailures+` < $3`, userID, step, limit)
		if err != nil || tag.RowsAffected() == 1 {
			return judged{ok: err == nil}, err
		}
	}
	var crossed bool
	var email string
	err = tx.QueryRow(ctx, `UPDATE mfa f SET failures = `+decayedFailures+` + 1, failed_at = now(), locked_until = CASE WHEN `+decayedFailures+` + 1 >= $2 THEN now() + interval '1 hour' END WHERE user_id = $1 AND identity.totp_on(user_id) AND `+decayedFailures+` < $2
		RETURNING failures = $2, (SELECT email FROM users u WHERE u.id = f.user_id)`, userID, limit).Scan(&crossed, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return judged{}, nil
	}
	if err != nil || !crossed {
		return judged{}, err
	}
	return judged{tell: email}, nil
}

// usedNotice queues, in the transaction dtx that judged j, the notice that a recovery code was spent: a row of the resource mail that stands or
// falls with the judgment (a login the rows refuse fails closed, the code unspent).
func (m *Identity) usedNotice(dtx z0.Tx, j judged, loc string) error {
	if j.used == "" {
		return nil
	}
	return m.notice(dtx, Message{To: j.used, Purpose: PurposeRecoveryCodeUsed, Locale: loc})
}

// lockedNotice tells the owner, by tell in the transaction of the count that judged j ([Identity.tellDo]), that this refusal reached the cap of
// the factor. The count and the lock commit whatever the notice does: a notice that fails (the rows, the address) never rolls back the lock it
// reports, as it could not if a client could make it fail.
func lockedNotice(tell func(Message) error, j judged, loc string) error {
	if j.tell == "" {
		return nil
	}
	return tell(Message{To: j.tell, Purpose: PurposeAuthenticatorLocked, Locale: loc})
}

// logLocked logs, after the commit of the count that judged j, that the factor reached its cap.
func logLocked(userID string, j judged) {
	if j.tell != "" {
		slog.Warn("identity: a second factor is locked: too many wrong codes", "event", "mfa_locked", "user", userID)
	}
}

// matchFactor reads the factor of the user that satisfies where (a constant; $2 and on are args) and compares code with the codes of its OWN
// secret at the database's step and the one before. The secret is opened by core at the address of the row (Tx.Open), in dtx, a Do as the module's
// handler. opened says the code was compared: without a factor, or when the sealed secret does not open (another key, a value moved from another row),
// no code is.
func (m *Identity) matchFactor(ctx context.Context, dtx z0.Tx, userID, code, where string, args ...any) (step int64, ok, opened bool, err error) {
	var id, sealed string
	var now int64
	err = platform.SQL(dtx).QueryRow(ctx, `SELECT id::text, secret, `+totpStepSQL+` FROM mfa WHERE user_id = $1 AND `+where, append([]any{userID}, args...)...).Scan(&id, &sealed, &now) // #nosec G202 -- constants only
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return 0, false, false, nil
	case err != nil:
		return 0, false, false, err
	}
	secret, e := openSecret(dtx, id, sealed)
	if e != nil {
		slog.Error("identity: a second factor does not open", "user", userID, "error", e)
		return 0, false, false, nil
	}
	step, ok = totpMatch(secret, code, now)
	return step, ok, true, nil
}

// openSecret is the TOTP secret of the factor row id, the seal read from its column opened by core at the row's address (Tx.Open), in dtx, a Do
// as the module's handler: a value moved from another row, or sealed under another key, does not open.
// Law: Sealed.moved_row_refused
func openSecret(dtx z0.Tx, id, sealed string) ([]byte, error) {
	s, err := platform.Open(dtx, "mfa", "secret", id, sealed)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(s)
}

// mfaConfirm is the override of the action confirm_authenticator of the user, POST /users/{id}/confirm_authenticator (a person's own login, no Via): it proves the
// unconfirmed factor with one of its codes, turns it on and answers the recovery codes drawn with it, once: none for a person who has some. The module's
// own confirmed fact: no row judges it.
func (m *Identity) mfaConfirm(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personOnSelf(w, r)
	if !ok {
		return
	}
	body, ok := confirmBody.Read(w, r)
	if !ok {
		return
	}
	code := asString(body["code"])
	var shown []string
	ids, ok := m.gateIDs(w, r, "mfa", p.Actor, true)
	if !ok {
		return
	}
	ctx := r.Context()
	c := caller{id: p.Actor, tokenID: tokenID}
	confirmed, refused := m.callerTell(w, r, c, true, factorWhat, z0.AsHandler(m.self), func(dtx z0.Tx, t tokenRow, tell func(Message) error) (*factorNo, error) {
		if err := lockUser(ctx, platform.SQL(dtx), p.Actor); err != nil {
			return nil, err
		}
		if no, err := credentialOK(dtx, c, p, t); no != nil || err != nil {
			return no, err
		}
		step, ok, _, err := m.matchFactor(ctx, dtx, p.Actor, code, pendingSQL, m.acct.confirmTTL.Get(ctx).Seconds())
		if err != nil || !ok {
			return factorBadCode, err
		}
		email, codes, found, err := m.confirmFactor(ctx, dtx, p.Actor, step, locale(r), tell)
		if !found {
			return factorBadCode, err
		}
		if err != nil {
			return nil, err
		}
		shown = codes
		return nil, m.notice(dtx, Message{To: email, Purpose: PurposeFactorAdded, Locale: locale(r)})
	})
	switch { // the same fact the forced enrolment logs (ASVS V16.3.1): "refused" when callerTx reports a committed refusal of the code, never for a transaction that failed (this one writes no count)
	case confirmed:
		m.event(r, "enrol", "ok", "user", p.Actor)
	case refused:
		m.event(r, "enrol", "refused", "user", p.Actor)
	}
	if !confirmed {
		return
	}
	m.thr.forgive(ctx, ids)
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": shown})
}

// mfaRegenerate is the override of the action regenerate_recovery_codes of the user, POST /users/{id}/regenerate_recovery_codes (a person's own login, no Via): it
// replaces the recovery codes of a person with a factor on, any, only from a login that used one, and answers the new codes, once. The rows of the app judge
// the action, and the person is told: a set nobody is told of is not made.
func (m *Identity) mfaRegenerate(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personOnSelf(w, r)
	if !ok {
		return
	}
	b, ok := enrolBody.Read(w, r)
	if !ok {
		return
	}
	m.newCodes(w, r, p, tokenID, asString(b["current"]))
}

// newCodes is what POST /users/{id}/regenerate_recovery_codes does with what it read, for the person p whose login is the row tokenID: the page of the
// account too ([Identity.codesSubmit]).
// Law: ResetFactors.codes_by_own_factor
func (m *Identity) newCodes(w http.ResponseWriter, r *http.Request, p z0.Principal, tokenID, current string) {
	c, ok := m.reauth(w, r, "mfa-recovery", p, tokenID, current)
	if !ok {
		return
	}
	var shown []string
	if done, _ := m.callerTx(w, r, c, true, factorWhat, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (_ *factorNo, err error) {
		tx := platform.SQL(dtx)
		if err := lockUser(r.Context(), tx, c.id); err != nil {
			return nil, err
		}
		var on bool // the codes stand in for a factor: none while none is on
		if err := tx.QueryRow(r.Context(), factorOnSQL, c.id).Scan(&on); err != nil || !on {
			return factorNotEnabled, err
		}
		if no, err := credentialOK(dtx, c, p, t); no != nil || err != nil { // a factor is on: the login must have used one
			return no, err
		}
		if shown, err = newSet(dtx, c.id, c.email, locale(r), func(msg Message) error { return m.notice(dtx, msg) }); err != nil {
			return nil, err
		}
		return nil, actUser(dtx, c.id, userActionRegenerateRecoveryCodes, nil) // a refusal of the rows rolls the new codes back with it
	}); !done {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": shown})
}

// mfaRemove is the override of the action remove_authenticator of the user, POST /users/{id}/remove_authenticator (a person's own login, no Via): it deletes the
// authenticator, against a second factor judged as at a login; with none on, a code is not judged and nothing is spent. The recovery codes stay for a
// passkey that is on, and go with the last factor. The module's own confirmed fact: no row judges it.
// Law: Mfa.remove_needs_authenticator
func (m *Identity) mfaRemove(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personOnSelf(w, r)
	if !ok {
		return
	}
	body, ok := removeBody.Read(w, r)
	if !ok {
		return
	}
	code, recovery := asString(body["code"]), asString(body["recovery_code"])
	if (code == "") == (recovery == "") {
		problem(w, http.StatusBadRequest, "invalid_record", "give code or recovery_code", 0)
		return
	}
	c, ok := m.reauth(w, r, "mfa-remove", p, tokenID, asString(body["current"]))
	if !ok {
		return
	}
	ids, ok := m.gateIDs(w, r, "mfa", c.id, true)
	if !ok {
		return
	}
	ctx := r.Context()
	// judgment is nil until a code was judged
	var judgment *judged

	removed, refused := m.callerTell(w, r, c, true, factorWhat, z0.AsHandler(m.self), func(dtx z0.Tx, t tokenRow, tell func(Message) error) (*factorNo, error) { //mutant:equivalent negate-bool credentialOK below reads the same token row's freshness in this transaction and answers the same step-up, before any write
		tx := platform.SQL(dtx)
		judgment = nil
		if err := lockUser(ctx, tx, c.id); err != nil {
			return nil, err
		}
		if no, err := credentialOK(dtx, c, p, t); no != nil || err != nil {
			return no, err
		}
		var on bool // a person with a passkey alone has recovery codes and no authenticator to remove
		if err := tx.QueryRow(ctx, `SELECT identity.totp_on($1)`, c.id).Scan(&on); err != nil || !on {
			return authenticatorNotEnabled, err
		}
		j, err := m.secondFactor(ctx, dtx, c.id, code, recovery)
		judgment = &j
		if err != nil {
			return nil, err
		}
		if err = m.usedNotice(dtx, j, locale(r)); err != nil {
			return nil, err
		}
		switch {
		case j.locked:
			return authenticatorLocked, nil
		case !j.ok:
			return factorBadCode, lockedNotice(tell, j, locale(r)) // in the count's transaction; a refused notice runs it again without (tellDo)
		}
		if _, err = tx.Exec(ctx, `DELETE FROM mfa WHERE user_id = $1`, c.id); err != nil {
			return nil, err
		}
		if err = markFactor(dtx, c.id, false); err != nil {
			return nil, err
		}
		return nil, m.notice(dtx, Message{To: c.email, Purpose: PurposeFactorRemoved, Locale: locale(r)})
	})
	if judgment != nil && (removed || refused) { // only a judgment that was committed is an event: a transaction that failed, a token gone or stale, and a refusal before the code judged nothing
		logLocked(c.id, *judgment)
		o := "refused"
		switch {
		case judgment.ok:
			o = "ok"
		case judgment.locked:
			o = "locked"
		}
		m.event(r, "second_factor", o, "user", c.id, "factor", factorName(recovery))
	}
	if !removed {
		return
	}
	m.thr.forgive(ctx, ids)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
