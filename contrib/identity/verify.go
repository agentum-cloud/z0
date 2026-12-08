// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// judgeable is a challenge o that a guess may be judged against ($1 its id, $2 the address, $3 the purpose): it exists, is not used, not
// expired, has judged fewer guesses than the parameter attempts (identity.otp.attempts), is of this address and of EXACTLY this purpose, and, for a change, is of a session that still
// lives (the family has a row that is neither revoked nor expired).
func judgeable(attempts string) string {
	return `o.id_digest = $1 AND o.email = $2 AND o.purpose = $3 AND o.used_at IS NULL AND o.expires_at > now() AND o.attempts < ` + attempts + `
  AND (o.purpose <> 'change' OR EXISTS (SELECT 1 FROM identity.token t WHERE t.family = o.family AND t.revoked_at IS NULL AND t.expires_at > now()))`
}

// lockSQL takes the row of the user of a judgeable challenge, before anything else (see deleteOpenCodes). A guess that cannot be judged
// takes nothing, so the lock says nothing of who is known (ASVS V6.3.8). A change whose new address is taken (no user_id) takes the asker's
// row (the family's), as one to a free address does.
// ponytail: a live reset or verify challenge of no user has no row to take, so only a known one waits behind another writer of its user,
// for at most identity.otp.attempts guesses a challenge; closing that needs a lock that is not a row, which the project's rules do not allow.
// $4 is the attempts.
var lockSQL = `
SELECT FROM users WHERE id = (SELECT ` + ownerExpr + ownerFrom + `) FOR NO KEY UPDATE`

// ownerSQL reads, before the transaction, the user a judgeable challenge is for (the person the transaction acts as: the engine needs the actor of
// a Do before the code is judged); NULL for a challenge that cannot be judged, which says nothing of who is known. The transaction judges again and
// refuses a challenge of another user. Same parameters as lockSQL.
var ownerSQL = `SELECT (` + ownerExpr + `)::text` + ownerFrom

// ownerExpr is the user of a challenge: its own, or, for a change whose new address is taken (no user_id), the asker's (the family's).
const ownerExpr = `coalesce(o.user_id, (SELECT t.actor FROM identity.token t WHERE t.family = o.family LIMIT 1))`

var ownerFrom = `
  FROM identity.otp o WHERE ` + judgeable("$4::int")

// errOtherPerson is a challenge that was of one user when the transaction was started as that person and is of another when it is judged.
var errOtherPerson = errors.New("identity: the challenge is no more of the user the transaction acts as")

// judgeSQL counts and judges a guess ($4 the digest of the code) in ONE statement: a judgeable challenge has its attempts counted and is
// spent when the code is right. Of any number of guesses at once at most identity.otp.attempts are judged and at most one succeeds: they all update the one
// row. It returns whether the code was right, the user the challenge is for (NULL: none, the row is dead), the sign-up flag and, for a
// change, the new address as typed.
var judgeSQL = `
UPDATE identity.otp o SET attempts = attempts + 1, used_at = CASE WHEN code_digest = $4 THEN now() END
WHERE ` + judgeable("$5::int") + `
RETURNING used_at IS NOT NULL, user_id::text, signup, address`

type verifyBody struct {
	Challenge string  `json:"challenge"`
	Email     string  `json:"email"`
	Purpose   string  `json:"purpose"`
	Code      string  `json:"code"`
	Password  *string `json:"password"`
}

func badCode(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "invalid_code", "the code is wrong, used or expired", 0)
}

// outcome of a proof, once the code was right.
type outcome int

const (
	refusedCode outcome = iota // the code was right but nothing may follow from it: a user who is gone, disabled, or whose address is another
	taken                      // a change to an address a user has by now
	proved
)

// otpVerify is POST {Prefix}/otp/verify: {challenge, email, purpose, code} and, for a reset, {password}. The code of one purpose never completes
// another. verify makes the address verified and answers a login; reset sets the password, verifies the address, revokes every token and key
// and answers a login; change swaps the address of the user who asked for it, answers 204, starts no session and clears nothing (the one who asked is logged in and proves the new address; only the other open codes end). Every refusal of a code
// is the same 401 invalid_code.
func (m *Module) otpVerify(w http.ResponseWriter, r *http.Request) {
	var b verifyBody
	if !decode(w, r, &b, "challenge, email, purpose, code and, for a reset, password") {
		return
	}
	reset := b.Purpose == PurposeReset
	switch {
	case b.Purpose != PurposeVerify && !reset && b.Purpose != purposeChange,
		len(b.Challenge) != 43, len(b.Code) < minDigits || len(b.Code) > maxDigits || strings.Trim(b.Code, "0123456789") != "",
		reset != (b.Password != nil):
		problem(w, http.StatusBadRequest, "invalid_record", "the body is not what this route takes: a 43 character challenge, "+otpShape+", one of three purposes, a password for a reset only", 0)
		return
	case reset && !m.passwordOK(r.Context(), *b.Password): // before the code is judged: it stays good for a better password
		problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
		return
	}
	key, err := EmailKey(b.Email)
	valid := err == nil
	if !valid {
		key = strings.ToLower(b.Email)
	}
	if !m.gate(w, r, "otp", key, false) { // counted before judged; a blocked guess costs no hash
		return
	}
	var hash string
	if reset { // before the transaction: it can run many times
		if hash, err = m.hash.make(r.Context(), *b.Password); err != nil {
			hashFailed(w, err)
			return
		}
	}
	var (
		out    outcome
		userID string
		old    string
		right  bool
	)
	attempts := m.acct.otpAttempts.Get(r.Context())
	// The writes of a proof are the person's own (the rows of the app judge them as the user the code is for; the Hook admits the members of the
	// purpose under the module's key): the user is read before the Do, from the challenge, and the Do judges the challenge again and refuses
	// another user. A challenge that cannot be judged has no user: the Do acts as a stranger and writes nothing.
	var person *string
	if e := m.pool.QueryRow(r.Context(), ownerSQL, idDigest(b.Challenge), key, b.Purpose, attempts).Scan(&person); e != nil && !errors.Is(e, pgx.ErrNoRows) {
		busy(w, "the database could not answer", e)
		return
	}
	actor, purpose := newUUID(), writeProof
	if person != nil {
		actor = *person
	}
	if b.Purpose == purposeChange {
		purpose = writeChange
	}
	err = m.asPerson(r.Context(), purpose, actor, func(dtx z0.Tx) error {
		tx := dtx.SQL()
		out, userID, old, right = refusedCode, "", "", false
		var signup bool
		var uid, typed *string
		if _, e := tx.Exec(r.Context(), lockSQL, idDigest(b.Challenge), key, b.Purpose, attempts); e != nil { // first
			return e
		}
		e := tx.QueryRow(r.Context(), judgeSQL, idDigest(b.Challenge), key, b.Purpose, codeDigest(b.Challenge, b.Code), attempts).Scan(&right, &uid, &signup, &typed)
		if errors.Is(e, pgx.ErrNoRows) {
			right = false
			return nil
		}
		if e != nil || !right || uid == nil || !valid {
			return e
		}
		if *uid != actor {
			return errOtherPerson
		}
		userID = *uid
		out, old, e = m.win(r.Context(), dtx, b.Purpose, key, userID, signup, hash, typed)
		return e
	})
	if err == nil && out == proved && b.Purpose != purposeChange {
		m.endLeftKeys(r.Context(), userID) // more keys than one Do ends (keysPerDo): they stopped authenticating at the commit; a failure is logged, the next Prune ends them
	}
	if err == nil {
		o := "ok"
		if !right || out == refusedCode || out == taken {
			o = "refused"
		}
		m.event(r, "otp", o, "user", userID, "purpose", b.Purpose)
	}
	switch {
	case errors.Is(err, errOtherPerson): // nothing is kept: the code stays as it was
		badCode(w)
	case err != nil:
		busy(w, "the database could not answer", err)
	case !right || out == refusedCode:
		badCode(w)
	case out == taken:
		problem(w, http.StatusConflict, "email_taken", "another user has this address", 0)
	case b.Purpose == purposeChange:
		m.mail(Message{To: old, Purpose: PurposeEmailChanged, Locale: locale(r)})
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	default:
		m.session(w, r, userID, amrEmail)
	}
}

const purposeChange = "change"

// win does what a right code is for, in the transaction that spent it. old is the address a change leaves, as it was stored.
func (m *Module) win(ctx context.Context, dtx z0.Tx, purpose, key, userID string, signup bool, hash string, typed *string) (out outcome, old string, err error) {
	tx := dtx.SQL()
	var emailKey string
	var v, d *time.Time
	err = tx.QueryRow(ctx, `SELECT email, email_key, email_verified_at, disabled_at FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&old, &emailKey, &v, &d)
	if errors.Is(err, pgx.ErrNoRows) {
		return refusedCode, "", nil
	}
	if err != nil || d != nil {
		return refusedCode, "", err
	}
	switch purpose {
	case PurposeVerify:
		if v != nil || emailKey != key { // a code never logs a verified user in; and the address of the code is the user's own
			return refusedCode, "", nil
		}
		err = m.markVerified(ctx, dtx, userID, signup)
	case PurposeReset:
		if emailKey != key {
			return refusedCode, "", nil
		}
		// ONE patch of the user (a record is written once in a Do): the instant of the credential change, which stops every older key at the
		// commit, and the address verified when it was not
		at := instant(dtx)
		set := map[string]any{"credentials_changed_at": at}
		if v == nil {
			set["email_verified_at"] = at
		}
		if err = patchUser(dtx, userID, set); err != nil {
			return refusedCode, "", err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO identity.password (user_id, hash, changed_at) VALUES ($1, $2, now())
			ON CONFLICT (user_id) DO UPDATE SET hash = EXCLUDED.hash, changed_at = now()`, userID, hash); err != nil {
			return refusedCode, "", err
		}
		if err = revokeTokensOf(ctx, tx, userID); err != nil {
			return refusedCode, "", err
		}
		err = deleteOpenCodes(ctx, tx, userID)
	case purposeChange:
		address := key // a row of this module always has the address as typed
		if typed != nil {
			address = *typed
		}
		var exists bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email_key = $1 AND deleted_at IS NULL)`, key).Scan(&exists); err != nil || exists {
			return taken, "", err
		}
		if err = patchUser(dtx, userID, map[string]any{"email": address, "email_key": key, "email_verified_at": instant(dtx)}); err != nil {
			return refusedCode, "", err
		}
		err = deleteOpenCodes(ctx, tx, userID)
	}
	if err != nil {
		return refusedCode, "", err
	}
	return proved, old, nil
}
