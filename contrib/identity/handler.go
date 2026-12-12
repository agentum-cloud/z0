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

	"github.com/google/jsonschema-go/jsonschema"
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

// docs is the OpenAPI fragment of the public routes under Prefix and, for a provider, of /introspect.
func (m *Module) docs() []byte {
	// form routes answer errors as RFC 6749 does ({"error"}), the others as problems
	op := func(summary string, ok int, okDesc string, okSchema string, errs ...int) map[string]any {
		return opOf(summary, "application/json", "identity_credentials", "application/problem+json", "identity_error", ok, okDesc, okSchema, errs...)
	}
	formOp := func(summary string, ok int, okDesc string, okSchema, reqSchema string, errs ...int) map[string]any {
		return opOf(summary, "application/x-www-form-urlencoded", reqSchema, "application/json", "identity_oauth_error", ok, okDesc, okSchema, errs...)
	}
	bearerOp := func(summary, reqSchema string, ok int, okDesc, okSchema string, errs ...int) map[string]any { // behind WithAuth: a route behind the token
		o := opOf(summary, "application/json", reqSchema, "application/problem+json", "identity_error", ok, okDesc, okSchema, errs...)
		o["post"].(map[string]any)["security"] = []any{map[string]any{"bearer": []string{}}}
		return o
	}
	str := map[string]any{"type": "string"}
	spec := map[string]any{
		"tags": []any{map[string]any{"name": "identity", "description": "Sign up and log in with an email and a password, ask for a code by mail, refresh and revoke tokens."}},
		"paths": map[string]any{
			m.cfg.Prefix + "/signup":     op("Sign up (when the application allows it); the answer is the same for a new and a known address", 202, "Accepted", "identity_challenge", 400, 404, 413, 429, 503),
			m.cfg.Prefix + "/otp":        opOf("Ask for a code by mail (identity.otp.digits digits, 8 by default), to verify an address or to reset a password; the answer is the same for every address", "application/json", "identity_otp_request", "application/problem+json", "identity_error", 202, "Accepted", "identity_challenge", 400, 413, 429, 503),
			m.cfg.Prefix + "/otp/verify": verifyOp(),
			m.cfg.Prefix + "/login":      op("Log in with an email and a password; a user with a second factor is answered 401 mfa_required with a challenge", 200, "The access token", "identity_token", 400, 401, 413, 429, 503),
			m.cfg.Prefix + "/login/mfa": opOf("The second step of a login: the challenge with a code of the authenticator or with a recovery code", "application/json",
				"identity_mfa_request", "application/problem+json", "identity_error", 200, "The pair of the login", "identity_token", 400, 401, 409, 413, 429, 503),
			m.cfg.Prefix + "/login/mfa/enrol": opOf("Set up the second factor a login is refused for (the challenge of a 401 mfa_enrollment_required): the secret of a new authenticator and its otpauth link", "application/json",
				"identity_enrol_request", "application/problem+json", "identity_error", 201, "The secret and the link", "identity_enrol", 400, 401, 409, 413, 503),
			m.cfg.Prefix + "/login/mfa/enrol/confirm": opOf("Confirm the new authenticator with its first code: the pair of the login (with the second factor in its methods) and the recovery codes, shown once", "application/json",
				"identity_enrol_confirm_request", "application/problem+json", "identity_error", 200, "The pair of the login and the recovery codes", "identity_token", 400, 401, 403, 413, 429, 503),
			m.cfg.Prefix + "/keys":     bearerOp("Make an API key for the caller (a person's fresh access token with identity:keys): the key is in the answer once", "identity_key_request", 201, "The key", "identity_key", 400, 401, 403, 413, 503),
			m.cfg.Prefix + "/password": bearerOp("Change the caller's password (the current one or a fresh login is needed); the user's other sessions end", "identity_password_request", 204, "Changed", "", 400, 401, 403, 413, 429, 503),
			m.cfg.Prefix + "/email":    bearerOp("Ask for a change of address: a code goes to the new address, answered the same for a free and a taken one; POST /otp/verify with purpose change completes it", "identity_email_request", 202, "Accepted", "identity_challenge", 400, 401, 403, 413, 429, 503),
			m.cfg.Prefix + "/token": formOp("Exchange a refresh token for a new access token and a new refresh token (the old one is used up)", 200, "The new pair", "identity_token",
				"identity_token_request", 400, 503),
			m.cfg.Prefix + "/revoke": formOp("Revoke a token (RFC 7009): a refresh token ends its family, an access token of a client only itself, a login's access token its family, or a key; a client authenticates as at /token; the answer is 200 for a token that is none or unknown, 400 for an empty one or one issued to another party", 200, "Done", "identity_empty",
				"identity_revoke_request", 400, 503),
		},
		"components": map[string]any{"schemas": map[string]any{
			"identity_credentials": body[credentials](func(p props) {
				p["email"], p["password"] = address(), newPassword(passwordRule+" (the floor: identity.password.min_length may raise it for a new password).")
			}),
			"identity_password_request": body[passwordBody](func(p props) {
				p["new"] = newPassword(passwordRule + " (the floor: identity.password.min_length may raise it).")
			}),
			"identity_email_request": body[emailBody](func(p props) { p["email"] = address() }),
			"identity_key_request": body[mintBody](func(p props) {
				p["kind"].Enum, p["name"].MaxLength = []any{kindAgent, kindService}, jsonschema.Ptr(100)
				p["scopes"].MinItems, p["scopes"].MaxItems, p["audience"].MinItems, p["audience"].MaxItems = jsonschema.Ptr(1), jsonschema.Ptr(32), jsonschema.Ptr(1), jsonschema.Ptr(8)
			}),
			"identity_key": map[string]any{"type": "object", "required": []string{"id", "status", "name", "kind", "scopes", "audience", "created_at"},
				"properties": map[string]any{"id": str, "status": str, "name": str, "kind": str, "scopes": map[string]any{"type": "array", "items": str}, "audience": map[string]any{"type": "array", "items": str},
					"expires_at": str, "created_at": str, "key": map[string]any{"type": "string", "description": "The key, shown once; none while the key is pending."}, "prefix": str}},
			"identity_challenge": map[string]any{"type": "object", "required": []string{"challenge", "expires_in"}, "properties": map[string]any{
				"challenge": map[string]any{"type": "string", "description": "256 random bits, base64url: send it back with the code."}, "expires_in": map[string]any{"type": "integer", "description": "Seconds."}}},
			"identity_otp_verify_request": body[verifyBody](func(p props) {
				p["email"], p["password"], p["code"].Pattern = address(), newPassword("Required for a reset, refused for the others."), otpPattern
				p["purpose"].Enum = []any{PurposeVerify, PurposeReset, "change"}
			}),
			"identity_otp_request": body[otpBody](func(p props) {
				p["email"], p["purpose"].Enum = address(), []any{PurposeVerify, PurposeReset}
			}),
			"identity_token": map[string]any{"type": "object", "required": []string{"access_token", "token_type", "expires_in"},
				"properties": map[string]any{"access_token": str, "token_type": map[string]any{"type": "string", "enum": []string{"Bearer"}}, "expires_in": map[string]any{"type": "integer"},
					"refresh_token": str, "scope": map[string]any{"type": "string", "description": "The scopes, separated by spaces."}}},
			"identity_mfa_request":           body[secondStepBody](func(p props) { p["code"].Pattern = totpPattern }),
			"identity_enrol_request":         body[enrolBody](nil),
			"identity_enrol":                 map[string]any{"type": "object", "required": []string{"secret", "uri"}, "properties": map[string]any{"secret": str, "uri": str}},
			"identity_enrol_confirm_request": body[enrolConfirmBody](func(p props) { p["code"].Pattern = totpPattern }),
			"identity_token_request": map[string]any{"type": "object", "required": []string{"grant_type", "refresh_token"}, "properties": map[string]any{
				"grant_type": map[string]any{"type": "string", "enum": []string{"refresh_token"}}, "refresh_token": str,
				"resource": map[string]any{"type": "string", "description": "One of the audiences of the token (RFC 8707): the new access token names only it."}}},
			"identity_revoke_request": map[string]any{"type": "object", "required": []string{"token"}, "properties": map[string]any{"token": str}},
			"identity_empty":          map[string]any{"type": "object"},
			"identity_oauth_error":    map[string]any{"type": "object", "properties": map[string]any{"error": str}},
			"identity_error":          map[string]any{"type": "object", "properties": map[string]any{"status": map[string]any{"type": "integer"}, "title": str, "code": str, "detail": str}},
		}},
	}
	if m.provider() {
		spec["paths"].(map[string]any)[introspectPath] = formOp("Ask whether a token is valid for this resource server (RFC 7662); a confidential client authenticates as at /token; a token that is not for its resource is inactive", 200, "The state of the token", "identity_introspection",
			"identity_revoke_request", 400, 401, 429, 503)
		spec["components"].(map[string]any)["schemas"].(map[string]any)["identity_introspection"] = map[string]any{"type": "object", "required": []string{"active"}, "properties": map[string]any{
			"active": map[string]any{"type": "boolean"}, "scope": str, "client_id": str, "sub": str, "aud": str, "iss": str, "exp": map[string]any{"type": "integer"}, "token_type": str}}
	}
	b, _ := json.Marshal(spec)
	return b
}

type props = map[string]*jsonschema.Schema

// body derives the schema of a request body from the struct its route decodes into: the types, the required members (those with no omitempty)
// and "no other member" come from the struct (jsonschema-go); set writes what a struct cannot say: bounds, a pattern, an enum.
func body[T any](set func(p props)) *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err) // the types are fixed here: any test that reads the document finds it
	}
	if set != nil {
		set(s.Properties)
	}
	return s
}

// totpPattern is the code of an authenticator.
var totpPattern = "^[0-9]{" + strconv.Itoa(totpDigits) + "}$"

// address is an email address in a body.
func address() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", MaxLength: jsonschema.Ptr(254)}
}

// newPassword is a password a body sets: the floor and the ceiling of password.go, desc says the rest.
func newPassword(desc string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", MinLength: jsonschema.Ptr(minPassword), MaxLength: jsonschema.Ptr(maxPassword), Description: desc}
}

// verifyOp is POST {Prefix}/otp/verify: 200 for a verify and a reset, 204 for a change.
func verifyOp() map[string]any {
	op := opOf("Prove an address with the code of a mail: verify an address, reset a password (with a new one) or complete a change of address", "application/json",
		"identity_otp_verify_request", "application/problem+json", "identity_error", 200, "A login (verify, reset)", "identity_token", 400, 401, 409, 413, 429, 503)
	op["post"].(map[string]any)["responses"].(map[string]any)["204"] = map[string]any{"description": "The address was changed; no session is started"}
	return op
}

func opOf(summary, reqType, reqSchema, errType, errSchema string, ok int, okDesc, okSchema string, errs ...int) map[string]any {
	resp := map[string]any{}
	for _, e := range errs {
		resp[strconv.Itoa(e)] = map[string]any{"description": http.StatusText(e), "content": map[string]any{errType: map[string]any{"schema": ref(errSchema)}}}
	}
	good := map[string]any{"description": okDesc}
	if okSchema != "" { // none for a 204
		good["content"] = map[string]any{"application/json": map[string]any{"schema": ref(okSchema)}}
	}
	resp[strconv.Itoa(ok)] = good
	return map[string]any{"post": map[string]any{
		"summary": summary, "tags": []string{"identity"}, "security": []any{},
		"requestBody": map[string]any{"required": true, "content": map[string]any{reqType: map[string]any{"schema": ref(reqSchema)}}},
		"responses":   resp,
	}}
}

func ref(name string) map[string]any { return map[string]any{"$ref": "#/components/schemas/" + name} }
