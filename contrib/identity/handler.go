// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// maxBody is the largest body of a form, a page post, and of login, signup and invitations/accept (readCapped); another JSON route's body is
// bounded by its declared Body.
const maxBody = 16 << 10

// gate runs the throttle and answers 429 or 503 itself; it returns false then. A throttle that cannot decide refuses.
func (m *Identity) gate(w http.ResponseWriter, r *http.Request, kind, key string, account bool) bool {
	_, ok := m.gateIDs(w, r, kind, key, account)
	return ok
}

// gateIDs is gate that also returns the ids of the attempt rows, for a login to take back with [throttle.forgive] when it succeeds.
func (m *Identity) gateIDs(w http.ResponseWriter, r *http.Request, kind, key string, account bool) ([]string, bool) {
	ok, retry, ids, err := m.thr.attempt(r.Context(), kind, key, m.addr(r), account)
	if err == nil && !ok {
		m.event(r, "throttle", "refused", "kind", kind)
	}
	return ids, refuse(w, ok, retry, err)
}

// refuse answers the verdict of the throttle when it is a refusal and returns whether the attempt may go on.
func refuse(w http.ResponseWriter, ok bool, retry time.Duration, err error) bool {
	switch {
	case err != nil:
		busy(w, "the throttle could not decide", err)
	case !ok:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", retry)
	default:
		return true
	}
	return false
}

// hashFailed answers for a hash that could not run.
func hashFailed(w http.ResponseWriter, err error) {
	if !errors.Is(err, errBusy) {
		slog.Error("identity: hashing failed", "error", err)
	}
	problem(w, http.StatusServiceUnavailable, "unavailable", "try again later", time.Second)
}

// signup answers 202 {challenge, expires_in} whether the address is new or taken: no second user, no sign of the first. A new address gets
// a verify code through the mail plugin, a taken one a "account_exists" message to the address the user has (no code); the challenge row is made
// in both cases, for a taken address with no user, so that nobody can use it.
//
// Who may sign up: without the provider, the setting identity.signup.open; with it, the mode of the client the body names (open only: a closed,
// invitation, unknown or registered client answers 404, as a closed sign-up does, before a proof is verified or a password hashed). The body carries a
// password or an identity proof, never both: a proof must be fresh and works once (doorProof, spendProof), its pair (issuer, subject) is kept with the
// challenge of a new user and linked to it when the code is verified (win), and the code mailed to the address is what proves the address. A pair that is
// linked already takes the path of a taken address: no user, a dead challenge, the same 202 and no mail. An app whose rows give the module no get of
// the user a link names (identity-reads-users) can never verify such a sign-up: the verify answers 403, and the rows must not depend on the user record.
//
// Law: Accounts.account_through_admitted_door
func (m *Identity) signup(w http.ResponseWriter, r *http.Request) {
	if !m.provider() && !m.acct.signupOpen.Get(r.Context()) {
		problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
		return
	}
	if s, ok := readSignup(w, r); ok {
		m.signUp(w, r, s)
	}
}

// signUp is what POST {Prefix}/signup does with what it read, and the page of a sign-up too ([Identity.signupSubmit]).
func (m *Identity) signUp(w http.ResponseWriter, r *http.Request, s signupIn) {
	ctx := r.Context()
	if m.provider() { // the cheap look first, from the pool; the read in the Do below is the one that decides
		switch open, e := admitted(ctx, m.pool, s.ClientID, signupModeOpen); {
		case e != nil:
			busy(w, "signup failed", e)
			return
		case !open:
			problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
			return
		}
	}
	if s.Password != "" && !m.passwordOK(ctx, s.Password, s.Email) { // before the address is looked at: the answer says nothing about it
		problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(ctx), 0)
		return
	}
	key, err := EmailKey(s.Email)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid_record", "the email is not accepted", 0)
		return
	}
	if !m.gate(w, r, "signup", key, false) || !m.sendGate(w, r, key) {
		return
	}
	var pr proofOf // the proof is verified before the address is read: a refusal is the one answer of every refused proof
	if s.Proof != "" {
		switch pr, err = m.doorProof(ctx, s.Proof); {
		case errors.Is(err, z0.ErrInvalidToken):
			problem(w, linkBad.status, linkBad.code, linkBad.detail, 0)
			return
		case err != nil:
			busy(w, "the proof could not be verified", err)
			return
		}
	}
	var hash string
	if s.Password != "" {
		if hash, err = m.hash.make(ctx, s.Password); err != nil { // before the transaction: it can run many times
			hashFailed(w, err)
			return
		}
	}
	ch := m.challenge(ctx)
	// One Do as the new user itself (the person of the event): the mode of the client, create-if-absent through the engine, then the one statement
	// of signupSQL, the same for a new and a taken address, so what the transaction asks of the database does not tell them apart. Only the module
	// learns made.
	newID := newUUID()
	var made bool
	var to string
	err = m.asPerson(ctx, newID, func(tx z0.Tx) error {
		made, to = false, ""
		if m.provider() {
			if open, e := admits(tx, s.ClientID, signupModeOpen); e != nil || !open { // first: the mode of the door's snapshot
				return cmp.Or(e, errDoorClosed)
			}
		}
		id, linked := newID, false
		if pr.sub != "" {
			if e := spendProof(tx, pr); e != nil {
				return e
			}
			if e := platform.SQL(tx).QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM login_identities WHERE issuer = $1 AND subject = $2 AND deleted_at IS NULL)`, pr.iss, pr.sub).Scan(&linked); e != nil {
				return e
			}
		}
		if !linked {
			var e error
			door := "" // the door the user came through is on the user's row: the client's mode is asked again when the address is verified
			if m.provider() {
				door = s.ClientID
			}
			if id, made, e = createUser(tx, newID, key, false, true, door); e != nil {
				return e
			}
		}
		var issuer, subject *string // kept with the challenge of a new user only: the pair is linked when its code is verified
		// Law: Accounts.door_names_new_account
		if made && pr.sub != "" {
			issuer, subject = &pr.iss, &pr.sub
		}
		e := platform.SQL(tx).QueryRow(tx.Context(), signupSQL, id, hash, made, ch.id, ch.digest, key, ch.ttl.Seconds(), z0.At(tx.Context()), issuer, subject).Scan(&to)
		if errors.Is(e, pgx.ErrNoRows) { // a linked pair made no user: the challenge is dead and nothing is mailed
			return nil
		}
		return e
	})
	switch {
	case errors.Is(err, errDoorClosed):
		problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
		return
	case errors.Is(err, errProofUsed):
		problem(w, linkBad.status, linkBad.code, linkBad.detail, 0)
		return
	}
	if err != nil {
		if errors.Is(err, z0.ErrForbidden) { // the rows refuse the module's create: it fails the same for every address, and says nothing of who exists
			slog.Error("identity: the rows of the application do not let the module create a user: sign-up fails", "error", err)
		}
		busy(w, "signup failed", err)
		return
	}
	switch {
	case made:
		m.mail(ctx, Message{To: s.Email, Purpose: PurposeVerify, Code: ch.code, ExpiresIn: ch.ttl, Locale: locale(r)})
	case to != "":
		m.mail(ctx, Message{To: to, Purpose: PurposeAccountExists, ExpiresIn: ch.ttl, Locale: locale(r)})
	}
	ch.answer(w)
}

// loginStatus is what [Identity.checkLogin] decided.
type loginStatus int

const (
	loginOK        loginStatus = iota
	loginRefused               // the same 401 for every reason: a wrong password, an unknown email, no password, disabled, unverified
	loginThrottled             // 429, the answer is written with its Retry-After
	loginBusy                  // the throttle, the database or the hash could not decide: 503
	loginLocked                // the second step only: the authenticator is locked, a recovery code is the way back
	loginForbidden             // the second step only: the code was right and the rows of session do not let the login issue (nothing was spent)
)

// checkLogin is the check of a login and nothing of HTTP but the request's address and language: the throttle (counted before the hash,
// and taken back for a success), the account, the hash, the rehash. It returns the user's id, the stored hash it compared (the issue reads it
// again in its own transaction: [Identity.issueLogin]) and loginOK, or why not. wait is the Retry-After of loginThrottled. The hash runs for every
// failure (an unknown email against a dummy).
func (m *Identity) checkLogin(r *http.Request, email, password string) (userID, hash string, st loginStatus, wait time.Duration) {
	ctx := r.Context()
	var acct Account
	defer func() { // one record for each attempt that was decided; the user is named when the address has one, never the typed text
		if o := outcomes[st]; o != "" {
			m.event(r, "login", o, "user", acct.ID, "amr", amrPassword)
		}
	}()
	key, err := EmailKey(email)
	valid := err == nil
	if !valid {
		key = strings.ToLower(email)
	}
	ok, retry, ids, err := m.thr.attempt(ctx, "login", key, m.addr(r), true)
	switch {
	case err != nil:
		slog.Error("identity: the throttle could not decide", "error", err)
		return "", "", loginBusy, 0 //mutant:equivalent const-swap wait is read only for loginThrottled
	case !ok:
		return "", "", loginThrottled, retry
	}
	var stored string
	var found bool
	if valid {
		if acct, stored, found, err = m.account(ctx, key); err != nil {
			slog.Error("identity: reading the account failed", "error", err)
			return "", "", loginBusy, 0 //mutant:equivalent const-swap wait is read only for loginThrottled
		}
	}
	real := found && stored != ""
	if !real {
		stored = m.dummy
	}
	match, rehash, err := m.hash.check(ctx, password, stored)
	if errors.Is(err, errBadHash) {
		slog.Error("identity: a stored hash is refused", "user", acct.ID)
		return "", "", loginRefused, 0 //mutant:equivalent const-swap wait is read only for loginThrottled
	}
	if err != nil {
		if !errors.Is(err, errBusy) {
			slog.Error("identity: hashing failed", "error", err)
		}
		return "", "", loginBusy, 0 //mutant:equivalent const-swap wait is read only for loginThrottled
	}
	if !real || !match || !acct.canLogin || (!m.acct.allowUnverified.Get(ctx) && acct.EmailVerifiedAt == nil) {
		return "", "", loginRefused, 0 //mutant:equivalent const-swap wait is read only for loginThrottled
	}
	if rehash {
		m.rehash(ctx, acct.ID, stored, password)
	}
	m.thr.forgive(ctx, ids)
	return acct.ID, stored, loginOK, 0 //mutant:equivalent const-swap wait is read only for loginThrottled
}

// login is POST {Prefix}/login: a password checked by checkLogin, answered with the tokens of a login. Every failure is the same 401.
func (m *Identity) login(w http.ResponseWriter, r *http.Request) {
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	id, hash, st, wait := m.checkLogin(r, c.Email, c.Password)
	switch st {
	case loginOK:
		p, err := m.loginPair(r.Context(), id, hash, amrPassword)
		m.session(w, r, id, amrPassword, p, err)
	case loginThrottled:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", wait)
	case loginBusy:
		problem(w, http.StatusServiceUnavailable, "unavailable", "try again later", time.Second)
	default:
		invalidCredentials(w)
	}
}

// session answers a login of the user made with the first factor amr ("pwd", "email"), as its issue ended (p and err: [Identity.loginPair], or
// the issue of a code of a mail in the Do that spent it): 200 with the tokens, or 401 mfa_required for a user with a second one.
func (m *Identity) session(w http.ResponseWriter, r *http.Request, userID, amr string, p pair, err error) {
	var step pendingLogin
	var enrol enrolRequired
	switch {
	case errors.As(err, &step):
		mfaRequired(w, step.challenge, step.ttl)
		return
	case errors.As(err, &enrol): // the rows want a second factor of a user who has none: no token until one is enrolled
		m.event(r, "login", "enrol_required", "user", userID, "amr", amr)
		challenged(w, "mfa_enrolment_required", "set up a second factor: POST "+m.cfg.Prefix+"/login/mfa/enrol, then "+m.cfg.Prefix+"/login/mfa/enrol/confirm, with this challenge",
			enrol.challenge, enrol.ttl)
		return
	case errors.Is(err, errPasswordLogin): // a code of a mail never makes a second factor
		m.event(r, "login", "denied", "user", userID, "amr", amr)
		problem(w, http.StatusForbidden, "password_login_required", "the rules of this application need a second factor: log in with the password", 0)
		return
	case errors.Is(err, errUnverified): // the rows want a factor, and a factor is enrolled only on a verified address
		m.event(r, "login", "denied", "user", userID, "amr", amr)
		problem(w, verifiedRequired.status, verifiedRequired.code, unverifiedDetail, 0)
		return
	case errors.Is(err, errSessionRefused): // the rows of session: no token was made
		m.event(r, "login", "denied", "user", userID, "amr", amr)
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let this login in", 0)
		return
	case errors.Is(err, errCannotAct): // disabled, cut, or the password changed between the check and the issue: nothing was made
		invalidCredentials(w)
		return
	case err != nil:
		busy(w, "issuing a token failed", err)
		return
	}
	writeJSON(w, http.StatusOK, p.json())
}

// rehashSQL replaces the hash ($3) of the user ($2) with a fresh one ($1), compare-and-swap, and keeps the SHA-256 of the hash it replaced in
// rehashed_from (never that hash: its weaker parameters would stay in the table): a login that checked the replaced hash and has not issued yet
// still finds its password ([passwordHeld]). A set of the password clears it ([setPassword]), and the proof of an address deletes the row.
// Law: CredTx.rehash_keeps_concurrent_login
const rehashSQL = `UPDATE password SET hash = $1, rehashed_from = encode(sha256(convert_to(hash, 'UTF8')), 'hex'), changed_at = now() WHERE user_id = $2 AND hash = $3`

// rehash replaces a hash made with other parameters, compare-and-swap: a password changed in between is left alone. The hash is made
// before the transaction; a failure is logged and the login goes on, the next one tries again.
func (m *Identity) rehash(ctx context.Context, id, old, password string) {
	fresh, err := m.hash.make(ctx, password)
	if err == nil {
		err = m.serializable(ctx, false, func(tx pgx.Tx) error {
			_, e := tx.Exec(ctx, rehashSQL, fresh, id, old)
			return e
		})
	}
	if err != nil {
		slog.Warn("identity: the rehash failed", "user", id, "error", err)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
