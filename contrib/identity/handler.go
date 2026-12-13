// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// maxBody is the largest body of a JSON route: a password of 1024 bytes escaped as \uXXXX is 6 KiB.
const maxBody = 16 << 10

var errTrailing = errors.New("not one JSON object") // data after it, or null

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// read decodes the one JSON object of the body and checks
// the password length. It answers the error itself and returns false.
func read(w http.ResponseWriter, r *http.Request) (c credentials, ok bool) {
	if !decode(w, r, &c, "email and password") {
		return c, false
	}
	if !passwordSized(c.Password) {
		problem(w, http.StatusBadRequest, "invalid_record", passwordSizeRule, 0)
		return c, false
	}
	return c, true
}

// decode reads the one JSON object of the body into v (at most 16 KiB, no unknown member). It answers as the core does and returns
// false: 413 body_too_large, 400 invalid_body for what is not one JSON object, 400 invalid_record for a member the route does not take
// or one of the wrong type.
func decode(w http.ResponseWriter, r *http.Request, v any, members string) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil && string(bytes.TrimSpace(body)) == "null" { // decodes into any struct without a word, core says it is no object
		err = errTrailing
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err == nil {
		err = dec.Decode(v)
	}
	if err == nil {
		if _, e := dec.Token(); !errors.Is(e, io.EOF) {
			err = errors.Join(errTrailing, e)
		}
	}
	var tooBig *http.MaxBytesError
	var wrongType *json.UnmarshalTypeError
	switch {
	case err == nil:
		return true
	case errors.As(err, &tooBig):
		problem(w, http.StatusRequestEntityTooLarge, "body_too_large", "body is larger than "+strconv.Itoa(maxBody)+" bytes", 0)
	case strings.HasPrefix(err.Error(), "json: unknown field "): // encoding/json has no type for it
		problem(w, http.StatusBadRequest, "invalid_record", strings.TrimPrefix(err.Error(), "json: "), 0)
	case errors.As(err, &wrongType) && wrongType.Field != "": // "" is a value that is no object at all
		problem(w, http.StatusBadRequest, "invalid_record", "the member "+strconv.Quote(wrongType.Field)+" has the wrong type", 0)
	default:
		problem(w, http.StatusBadRequest, "invalid_body", "the body must be one JSON object with "+members, 0)
	}
	return false
}

// gate runs the throttle and answers 429 or 503 itself; it returns false then. A throttle that cannot decide refuses.
func (m *Module) gate(w http.ResponseWriter, r *http.Request, kind, key string, account bool) bool {
	_, ok := m.gateIDs(w, r, kind, key, account)
	return ok
}

// gateIDs is gate that also returns the ids of the attempt rows, for a login to take back with [throttle.forgive] when it succeeds.
func (m *Module) gateIDs(w http.ResponseWriter, r *http.Request, kind, key string, account bool) ([]string, bool) {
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
// a verify code through the Sender, a taken one a "account_exists" message to the address the user has (no code); the challenge row is made
// in both cases, for a taken address with no user, so that nobody can use it.
func (m *Module) signup(w http.ResponseWriter, r *http.Request) {
	if !m.acct.signupOpen.Get(r.Context()) {
		problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
		return
	}
	c, ok := read(w, r)
	if !ok {
		return
	}
	if !m.passwordOK(r.Context(), c.Password) { // before the address is looked at: the answer says nothing about it
		problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
		return
	}
	key, err := EmailKey(c.Email)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid_record", "the email is not accepted", 0)
		return
	}
	if !m.gate(w, r, "signup", key, false) || !m.sendGate(w, r, key) {
		return
	}
	hash, err := m.hash.make(r.Context(), c.Password) // before the transaction: it can run many times
	if err != nil {
		hashFailed(w, err)
		return
	}
	ch := m.challenge(r.Context())
	// One Do as the new user itself (the person of the event): create-if-absent through the engine, then the one statement of signupSQL, the same
	// for a new and a taken address, so what the transaction asks of the database does not tell them apart. Only the module learns made.
	newID := newUUID()
	var made bool
	var to string
	err = m.asPerson(r.Context(), newID, func(tx z0.Tx) error {
		made, to = false, ""
		id, ok, e := createUser(tx, newID, c.Email, key, false)
		if e != nil {
			return e
		}
		made = ok
		return tx.SQL().QueryRow(tx.Context(), signupSQL, id, hash, made, ch.id, ch.digest, key, ch.ttl.Seconds(), z0.At(tx.Context())).Scan(&to)
	})
	if err != nil {
		if errors.Is(err, z0.ErrForbidden) { // the rows refuse the module's create: it fails the same for every address, and says nothing of who exists
			slog.Error("identity: the rows of the application do not let the module create a user: sign-up fails", "error", err)
		}
		busy(w, "signup failed", err)
		return
	}
	if made {
		m.mail(r.Context(), Message{To: c.Email, Purpose: PurposeVerify, Code: ch.code, ExpiresIn: ch.ttl, Locale: locale(r)})
	} else {
		m.mail(r.Context(), Message{To: to, Purpose: PurposeAccountExists, ExpiresIn: ch.ttl, Locale: locale(r)})
	}
	ch.answer(w)
}

// loginStatus is what [Module.checkLogin] decided.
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
// and taken back for a success), the account, the hash, the rehash. It returns the user's id and loginOK, or why not. wait is the
// Retry-After of loginThrottled. The hash runs for every failure (an unknown email against a dummy).
func (m *Module) checkLogin(r *http.Request, email, password string) (userID string, st loginStatus, wait time.Duration) {
	ctx := r.Context()
	var acct Account
	defer func() { // one record for each attempt that was decided; the user is named when the address has one, never the typed text
		if o := outcomes[st]; o != "" {
			m.event(r, "login", o, "user", acct.ID, "amr", "pwd")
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
		return "", loginBusy, 0
	case !ok:
		return "", loginThrottled, retry
	}
	var stored string
	var found bool
	if valid {
		if acct, stored, found, err = m.account(ctx, key); err != nil {
			slog.Error("identity: reading the account failed", "error", err)
			return "", loginBusy, 0
		}
	}
	real := found && stored != ""
	if !real {
		stored = m.dummy
	}
	match, rehash, err := m.hash.check(ctx, password, stored)
	if errors.Is(err, errBadHash) {
		slog.Error("identity: a stored hash is refused", "user", acct.ID)
		return "", loginRefused, 0
	}
	if err != nil {
		if !errors.Is(err, errBusy) {
			slog.Error("identity: hashing failed", "error", err)
		}
		return "", loginBusy, 0
	}
	if !real || !match || acct.DisabledAt != nil || (!m.acct.allowUnverified.Get(ctx) && acct.EmailVerifiedAt == nil) {
		return "", loginRefused, 0
	}
	if rehash {
		m.rehash(ctx, acct.ID, stored, password)
	}
	m.thr.forgive(ctx, ids)
	return acct.ID, loginOK, 0
}

// login is POST {Prefix}/login: a password checked by checkLogin, answered with the tokens of a login. Every failure is the same 401.
func (m *Module) login(w http.ResponseWriter, r *http.Request) {
	c, ok := read(w, r)
	if !ok {
		return
	}
	id, st, wait := m.checkLogin(r, c.Email, c.Password)
	switch st {
	case loginOK:
		m.session(w, r, id, amrPassword)
	case loginThrottled:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", wait)
	case loginBusy:
		problem(w, http.StatusServiceUnavailable, "unavailable", "try again later", time.Second)
	default:
		invalidCredentials(w)
	}
}

// session answers 200 with the tokens of a login of the user, made with the first factor amr ("pwd", "email"), or 401 mfa_required for a
// user with a second one.
func (m *Module) session(w http.ResponseWriter, r *http.Request, userID, amr string) {
	p, err := m.loginPair(r.Context(), userID, amr)
	var step pendingLogin
	var enrol enrolRequired
	switch {
	case errors.As(err, &step):
		mfaRequired(w, step.challenge, m.acct.pendingTTL.Get(r.Context()))
		return
	case errors.As(err, &enrol): // the rows want a second factor of a user who has none: no token until one is enrolled
		m.event(r, "login", "enrol_required", "user", userID, "amr", amr)
		challenged(w, "mfa_enrollment_required", "set up a second factor: POST "+m.cfg.Prefix+"/login/mfa/enrol, then "+m.cfg.Prefix+"/login/mfa/enrol/confirm, with this challenge",
			enrol.challenge, m.acct.pendingTTL.Get(r.Context()))
		return
	case errors.Is(err, errPasswordLogin): // a code of a mail never makes a second factor
		m.event(r, "login", "denied", "user", userID, "amr", amr)
		problem(w, http.StatusForbidden, "password_login_required", "the rules of this application need a second factor: log in with the password", 0)
		return
	case errors.Is(err, errNoMFA):
		mfaUnavailable(w, userID)
		return
	case errors.Is(err, errSessionRefused): // the rows of session: no token was made
		m.event(r, "login", "denied", "user", userID, "amr", amr)
		problem(w, http.StatusForbidden, "access_denied", "the rules of this application do not let this login in", 0)
		return
	case errors.Is(err, errCannotAct): // disabled between the check and the issue: nothing was made
		invalidCredentials(w)
		return
	case err != nil:
		busy(w, "issuing a token failed", err)
		return
	}
	writeJSON(w, http.StatusOK, p.json())
}

// rehash replaces a hash made with other parameters, compare-and-swap: a password changed in between is left alone. The hash is made
// before the transaction; a failure is logged and the login goes on, the next one tries again.
func (m *Module) rehash(ctx context.Context, id, old, password string) {
	fresh, err := m.hash.make(ctx, password)
	if err == nil {
		err = m.serializable(ctx, false, func(tx pgx.Tx) error {
			_, e := tx.Exec(ctx, `UPDATE identity.password SET hash = $1, changed_at = now() WHERE user_id = $2 AND hash = $3`, fresh, id, old)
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
