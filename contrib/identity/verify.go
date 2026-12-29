// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// judgeable is a challenge o that a guess may be judged against ($1 its id, $2 the address, $3 the purpose): it exists, is not used, not
// expired, has judged fewer guesses than the parameter attempts (identity.otp.attempts), is of this address and of EXACTLY this purpose, made above the
// cut S of its user, and, for a change, is of a session that still lives (the family has a live row, identity.session_live; the parameter idle is the
// limit of a browser session in seconds, whose page may have asked for the change).
func judgeable(attempts, idle string) string {
	return `o.id_digest = $1 AND o.email = $2 AND o.purpose = $3 AND o.used_at IS NULL AND o.expires_at > now() AND o.attempts < ` + attempts + `
  AND o.created_at > identity.cut('S', ` + ownerExpr + `)
  AND (o.purpose <> 'change' OR EXISTS (SELECT 1 FROM token t WHERE t.family = o.family AND identity.session_live(t, ` + idle + `)))`
}

// lockSQL takes the row of the user of a judgeable challenge, before anything else (see deleteOpenCodes). A guess that cannot be judged
// takes nothing, so the lock says nothing of who is known (ASVS V6.3.8). A change whose new address is taken (no user_id) takes the asker's
// row (the family's), as one to a free address does.
// ponytail: a live reset or verify challenge of no user has no row to take, so only a known one waits behind another writer of its user,
// for at most identity.otp.attempts guesses a challenge; closing that needs a lock that is not a row, which the project's rules do not allow.
// $4 is the attempts, $5 the idle limit.
var lockSQL = `
SELECT FROM users WHERE id = (SELECT ` + ownerExpr + ownerFrom + `) FOR NO KEY UPDATE`

// ownerExpr is the user of a challenge: its own, or, for a change whose new address is taken (no user_id), the asker's (the family's).
const ownerExpr = `coalesce(o.user_id, (SELECT t.actor_id FROM token t WHERE t.family = o.family LIMIT 1))`

var ownerFrom = `
  FROM otp o WHERE ` + judgeable("$4::int", "$5::float8")

// errOtherPerson is a challenge that was of one user when the transaction was started as that person and is of another when it is judged.
var errOtherPerson = errors.New("identity: the challenge is no more of the user the transaction acts as")

// judgeSQL counts and judges a guess ($4 the digest of the code) in ONE statement: a judgeable challenge has its attempts counted and is
// spent when the code is right. Of any number of guesses at once at most identity.otp.attempts are judged and at most one succeeds: they all update the one
// row. It returns whether the code was right, the user the challenge is for (NULL: none, the row is dead), the sign-up flag and,
// with an identity proof, the pair to link.
var judgeSQL = `
UPDATE otp o SET attempts = attempts + 1, used_at = CASE WHEN code_digest = $4 THEN now() END
WHERE ` + judgeable("$5::int", "$6::float8") + `
RETURNING used_at IS NOT NULL, user_id::text, signup, link_issuer, link_subject`

// kept is what a sign-up's challenge keeps for its verify: the pair of the identity proof (none for a password).
type kept struct {
	pair proofOf
}

// verifyIn is what the handler reads of [verifyBody]; Password is nil when the member was left out or null.
type verifyIn struct {
	Challenge, Email, Purpose, Code string
	Password                        *string
}

func badCode(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "invalid_code", "the code is wrong, used or expired", 0)
}

// outcome of a proof, once the code was right.
type outcome int

const (
	outcomeRefused outcome = iota // the code was right but nothing may follow from it: a user who is gone, disabled, or whose address is another
	outcomeTaken                  // a change to an address a user has by now
	outcomeProved
)

// otpVerify is POST {Prefix}/otp/verify: {challenge, email, purpose, code} and, for a reset, {password}. The code of one purpose never completes
// another. verify makes the address verified and answers a login; reset sets the password, verifies the address, revokes every token and key
// and answers a login, or the second step (401 mfa_required) of a user with a second factor, an authenticator or a passkey: a reset keeps them (the reset of an unverified address is its first proof: it ends the second factor, its codes and the passkeys too, as verify does); change swaps the address of the user who asked for it, answers 204, starts no session and clears nothing (the one who asked is logged in and proves the new address; only the other open codes end). Every refusal of a code
// is the same 401 invalid_code.
func (m *Identity) otpVerify(w http.ResponseWriter, r *http.Request) {
	body, ok := verifyBody.Read(w, r)
	if !ok {
		return
	}
	b := verifyIn{asString(body["challenge"]), asString(body["email"]), asString(body["purpose"]), asString(body["code"]), nil}
	if p, ok := body["password"].(string); ok {
		b.Password = &p
	}
	var p pair
	m.verifyCode(w, r, b, m.pairWriter(newUUID(), &p), func(userID string, err error) { m.session(w, r, userID, amrEmail, p, err) })
}

// verifyCode is what POST {Prefix}/otp/verify does with what it read. write makes the login of a verify and a reset, the pair of the API or the browser session of
// the page of a sign-up ([Identity.signupSubmit]), and done answers how it ended (as [loginIssued] says, or the error of its own write). With no write a proof
// issues no login and answers 204: the page of a forgotten password ([Identity.forgotSubmit]) asks for less, the reset alone, and the person signs in after
// it as always, with the second factor when one is on.
func (m *Identity) verifyCode(w http.ResponseWriter, r *http.Request, b verifyIn, write func(dtx z0.Tx, actor string, amr []string) error, done func(userID string, err error)) {
	reset := b.Purpose == PurposeReset
	switch {
	case reset != (b.Password != nil): // the one rule of the body that a member alone cannot say
		problem(w, http.StatusBadRequest, "invalid_record", "a password is for a reset only, and a reset needs one", 0)
		return
	case reset && !m.passwordOK(r.Context(), *b.Password, b.Email): // before the code is judged: it stays good for a better password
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
	attempts, idle := m.acct.otpAttempts.Get(r.Context()), m.idle(r.Context())
	// The writes of a proof are the module's own confirmed fact (its actions verify_email and confirm_email_change, made only by its handler, Handler.Confirms: no row),
	// for the user the code is for: the user is read before the Do, from the challenge, and the Do judges the challenge again and refuses another
	// user. A challenge that cannot be judged has no user: actor is a stranger's id, no challenge is judged for it and nothing is written.
	// The read is a plain SELECT of the same statement as lockSQL ($1 to $5), NULL for a challenge that cannot be judged: it says nothing of who is known.
	var person *string
	if e := m.pool.QueryRow(r.Context(), `SELECT (`+ownerExpr+`)::text`+ownerFrom, idDigest(b.Challenge), key, b.Purpose, attempts, idle).Scan(&person); e != nil && !errors.Is(e, pgx.ErrNoRows) {
		busy(w, "the database could not answer", e)
		return
	}
	actor := newUUID()
	if person != nil {
		actor = *person
	}
	// A verify and a reset answer a login the code licenses, issued in the Do that spends the code, after the proof's writes: a cut that commits
	// first deletes the code (the Do runs again and finds it used), and one that commits after ends the session. A refusal of the rows of session
	// issues nothing and keeps the proof (refused, answered as the login's); any other error of the issue rolls the whole Do back, the spend included,
	// and is answered as the login's too (failed), never as an error of the proof's own writes.
	// Law: CredTx.code_before_cut_issues_nothing
	ttl := m.acct.loginTTL.Get(r.Context())
	var challenge, enrol string
	var refused, failed error
	err = z0.Do(r.Context(), z0.AsHandler(m.self), func(dtx z0.Tx) error {
		tx := platform.SQL(dtx)
		out, userID, old, right = outcomeRefused, "", "", false
		challenge, enrol, refused, failed = "", "", nil, nil
		var signup bool
		var uid, linkIss, linkSub *string
		if _, e := tx.Exec(r.Context(), lockSQL, idDigest(b.Challenge), key, b.Purpose, attempts, idle); e != nil { // first
			return e
		}
		e := tx.QueryRow(r.Context(), judgeSQL, idDigest(b.Challenge), key, b.Purpose, codeDigest(b.Challenge, b.Code), attempts, idle).Scan(&right, &uid, &signup, &linkIss, &linkSub)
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
		var k kept
		if linkIss != nil && linkSub != nil {
			k.pair = proofOf{iss: *linkIss, sub: *linkSub}
		}
		out, old, e = m.win(r.Context(), dtx, b.Purpose, key, userID, signup, hash, k)
		switch {
		case e != nil || out != outcomeProved:
			return e
		case b.Purpose == PurposeChange: // the old address is told in the transaction of the change: it is never lost
			return m.notice(dtx, Message{To: old, Purpose: PurposeEmailChanged, Locale: locale(r)})
		case write == nil:
			return nil
		}
		challenge, enrol, e = m.issueLogin(dtx, userID, "", []string{amrEmail}, ttl, write)
		if errors.Is(e, errSessionRefused) || errors.Is(e, errPasswordLogin) { // asked before any write of the issue (errUnverified cannot come: amrEmail meets errPasswordLogin first)
			refused, e = e, nil
		}
		failed = e
		return e
	})
	if err == nil {
		o := "ok"
		if !right || out == outcomeRefused || out == outcomeTaken {
			o = "refused"
		}
		m.event(r, "otp", o, "user", userID, "purpose", b.Purpose)
	}
	switch {
	case failed != nil: // the issue of the login failed: the whole Do rolled back, the code included
		done(userID, err)
	case errors.Is(err, errOtherPerson), errors.Is(err, errDoorClosed): // nothing is kept: the code stays as it was (a closed client admits no verify of a sign-up it admitted)
		badCode(w)
	case conflict(err): // the pair a sign-up's proof named was linked in between (the unique index): 409, nothing is written, the code stays as it was
		problem(w, http.StatusConflict, "unique_conflict", "a record with these values already exists", 0)
	case errors.Is(err, errCannotAct): // the reset's password could not be set (the user cannot act): the whole Do rolled back, the code included
		invalidCredentials(w)
	case z0.Code(err) != "": // a refusal of the body (core's code, no second copy of it here): the rows give the module no get of the user the link names (docs/identity.md "The rows the module needs"): not "try again"
		slog.Error("identity: the rows of the application do not let the module get the user a link names: the link of a sign-up with a proof fails", "error", err)
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let this sign-up link a sign-in", 0)
	case err != nil:
		busy(w, "the database could not answer", err)
	case !right || out == outcomeRefused:
		badCode(w)
	case out == outcomeTaken:
		problem(w, http.StatusConflict, "email_taken", "another user has this address", 0)
	case b.Purpose == PurposeChange, write == nil:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	default:
		done(userID, loginIssued(challenge, enrol, ttl, refused))
	}
}

// win does what a right code is for, in the transaction that spent it. old is the address a change leaves, as it was stored. A verify of a user that came
// through a client (users.signup_client_id) first asks the mode of that client again (the first read of the Do after the code was
// judged): a client that is not open now admits no verify, the Do ends with [errDoorClosed] and nothing, the spent code included, is kept. A user made
// another way (an administrator's, the owner's, a sign-up with no client while the provider was off) has no door, NULL, and its verify asks no client:
// every sign-up through a client writes the door in its create, the column is immutable, and no other path writes it ([createUser]). A reset is of an
// account that exists: it holds none and works whatever the client's mode. Then, for a code that kept the pair of an identity proof, it
// links the pair to the new user, the one create of a link of a door. Only the sign-up's own challenge keeps a pair: a code sent again (POST /otp) keeps
// none, so whoever signed up with another person's address and his own proof is not linked to the account its owner verifies.
//
// Law: Accounts.account_through_admitted_door
func (m *Identity) win(ctx context.Context, dtx z0.Tx, purpose, key, userID string, signup bool, hash string, k kept) (out outcome, old string, err error) {
	tx := platform.SQL(dtx)
	var client string
	var v *time.Time
	var canLogin bool
	err = tx.QueryRow(ctx, `SELECT email, email_verified_at, identity.can_login(id), coalesce(signup_client_id, '') FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&old, &v, &canLogin, &client)
	if errors.Is(err, pgx.ErrNoRows) {
		return outcomeRefused, "", nil
	}
	if err != nil || !canLogin {
		return outcomeRefused, "", err
	}
	switch purpose {
	case PurposeVerify:
		// Law: Accounts.verify_admits
		if v != nil || old != key { // a code never logs a verified user in; and the address of the code is the user's own
			return outcomeRefused, "", nil
		}
		// Law: Accounts.verify_reads_door
		if client != "" { // the user came through a client (users.signup_client_id): the sign-up's own code, and a code sent again for that user
			if open, e := admits(dtx, client, signupModeOpen); e != nil || !open {
				return outcomeRefused, "", cmp.Or(e, errDoorClosed)
			}
		}
		// Law: Accounts.link_needs_both
		if err = m.markVerified(dtx, userID, signup); err == nil && signup && k.pair.sub != "" {
			if err = refuseAtCut(dtx, userID); err == nil {
				// Law: Accounts.door_names_new_account
				_, err = dtx.Create("login_identity", map[string]any{"issuer": k.pair.iss, "subject": k.pair.sub, "user_id": userID})
			}
		}
	case PurposeReset:
		if old != key {
			return outcomeRefused, "", nil
		}
		// ONE patch of the user: the instant of the credential change, which stops every older key and grant at the commit, and the address
		// verified when it was not. A reset of a verified address keeps every second factor, the authenticator and the passkeys (a mailbox alone
		// never passes one); a reset of an unverified one is the address's first proof, so, as markVerified, it ends whatever was set before it
		// (the password, the factor and its codes, the passkeys) before the new password is set
		set := map[string]any{}
		if v == nil {
			set["email_verified_at"] = instant(dtx)
		}
		if err = m.endCredentialsOf(dtx, userID, userActionVerifyEmail, set, v == nil); err == nil {
			err = wrote(tx.Exec(ctx, setPassword, userID, hash))
		}
	case PurposeChange:
		var exists bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1 AND deleted_at IS NULL)`, key).Scan(&exists); err != nil || exists {
			return outcomeTaken, "", err
		}
		if err = actUser(dtx, userID, userActionConfirmEmailChange, map[string]any{"email": key, "email_verified_at": instant(dtx)}); err != nil { //mutant:equivalent drop-cond a refused or failed write ends the Do whatever its function returns after it (z0.Do)
			return outcomeRefused, "", err
		}
		err = deleteOpenCodes(ctx, tx, userID)
	}
	if err != nil {
		return outcomeRefused, "", err
	}
	return outcomeProved, old, nil
}
