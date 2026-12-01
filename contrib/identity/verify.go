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
)

// judgeSQL counts and judges a guess in ONE statement: a challenge that exists, is not used, not expired, has judged fewer than 3 guesses,
// is of this address and of EXACTLY this purpose, and, for a change, is of a session that still lives (the family has a row that is neither
// revoked nor expired), has its attempts counted and is spent when the code is right. Of any number of guesses at once at most 3 are judged
// and at most one succeeds: they all update the one row. It returns whether the code was right, the user the challenge is for (NULL: none,
// the row is dead), the sign-up flag and, for a change, the new address as typed.
const judgeSQL = `
UPDATE identity.otp o SET attempts = attempts + 1, used_at = CASE WHEN code_digest = $2 THEN now() END
WHERE id_digest = $1 AND email = $3 AND purpose = $4 AND used_at IS NULL AND expires_at > now() AND attempts < 3
  AND (purpose <> 'change' OR EXISTS (SELECT 1 FROM identity.token t WHERE t.family = o.family AND t.revoked_at IS NULL AND t.expires_at > now()))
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
		len(b.Challenge) != 43, len(b.Code) != 8 || strings.Trim(b.Code, "0123456789") != "",
		reset != (b.Password != nil),
		reset && (len(*b.Password) < minPassword || len(*b.Password) > maxPassword):
		problem(w, http.StatusBadRequest, "invalid_record", "the body is not what this route takes: a 43 character challenge, an 8 digit code, one of three purposes, a password for a reset only", 0)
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
	err = m.serializable(r.Context(), false, func(tx pgx.Tx) error {
		out, userID, old, right = refusedCode, "", "", false
		var signup bool
		var uid, typed *string
		e := tx.QueryRow(r.Context(), judgeSQL, idDigest(b.Challenge), codeDigest(b.Challenge, b.Code), key, b.Purpose).Scan(&right, &uid, &signup, &typed)
		if errors.Is(e, pgx.ErrNoRows) {
			right = false
			return nil
		}
		if e != nil || !right || uid == nil || !valid {
			return e
		}
		userID = *uid
		out, old, e = m.win(r.Context(), tx, b.Purpose, key, userID, signup, hash, typed)
		return e
	})
	switch {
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
		m.session(w, r, userID, "otp")
	}
}

const purposeChange = "change"

// win does what a right code is for, in the transaction that spent it. old is the address a change leaves, as it was stored.
func (m *Module) win(ctx context.Context, tx pgx.Tx, purpose, key, userID string, signup bool, hash string, typed *string) (out outcome, old string, err error) {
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
		_, err = markVerified(ctx, tx, userID, signup)
	case PurposeReset:
		if emailKey != key {
			return refusedCode, "", nil
		}
		if _, err = markVerified(ctx, tx, userID, false); err != nil {
			return refusedCode, "", err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO identity.password (user_id, hash, changed_at) VALUES ($1, $2, now())
			ON CONFLICT (user_id) DO UPDATE SET hash = EXCLUDED.hash, changed_at = now()`, userID, hash); err != nil {
			return refusedCode, "", err
		}
		if err = revokeAllOf(ctx, tx, userID); err != nil {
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
		if _, err = tx.Exec(ctx, `UPDATE users SET email = $3, email_key = $2, email_verified_at = now(), version = version + 1, updated_at = now() WHERE id = $1`, userID, key, address); err != nil {
			return refusedCode, "", err
		}
		err = deleteOpenCodes(ctx, tx, userID)
	}
	if err != nil {
		return refusedCode, "", err
	}
	return proved, old, nil
}
