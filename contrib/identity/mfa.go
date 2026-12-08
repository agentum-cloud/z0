// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The second factor of a person: a TOTP authenticator and its recovery codes. What may touch it is a fact about the credential (an access
// token of the person's own login), not a row of the policy; where a second factor is asked for after a login is a row on $request.amr.
const (
	recoveryCodes = 10
	recoveryChars = 26 // rand.Text: 130 random bits in base32
)

// mfaRoute serves the routes of the second factor under {Prefix}/mfa; it reports whether path is one of them.
func (m *Module) mfaRoute(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, m.cfg.Prefix+"/mfa")
	if !ok {
		return false
	}
	var allow string
	var h http.HandlerFunc
	switch rest {
	case "":
		allow = "GET, DELETE"
		switch r.Method {
		case http.MethodGet:
			h = m.mfaState
		case http.MethodDelete:
			h = m.mfaRemove
		}
	case "/totp":
		allow, h = "POST", m.mfaEnroll
	case "/totp/confirm":
		allow, h = "POST", m.mfaConfirm
	case "/recovery":
		allow, h = "POST", m.mfaRegenerate
	default:
		return false
	}
	if h == nil || allow == "POST" && r.Method != http.MethodPost {
		w.Header().Set("Allow", allow)
		problem(w, http.StatusMethodNotAllowed, "method_not_allowed", "this path takes "+allow, 0)
		return true
	}
	h(w, r)
	return true
}

// factorNo is a refusal a transaction of the second factor decided on; it wrote nothing but the count of a wrong code. tell is the address
// to tell, after the commit, that this code reached the cap.
type factorNo struct {
	status       int
	code, detail string
	tell         string
}

var (
	factorBadCode    = &factorNo{http.StatusForbidden, "invalid_code", "the code is wrong, used or expired", ""}
	factorEnabled    = &factorNo{http.StatusConflict, "mfa_enabled", "a second factor is on: remove it first", ""}
	factorNotEnabled = &factorNo{http.StatusConflict, "mfa_not_enabled", "no second factor is on", ""}
	factorLocked     = &factorNo{http.StatusForbidden, "factor_locked", factorLockedDetail, ""}
)

const factorLockedDetail = "too many codes of the authenticator were wrong: use a recovery code"

// factorTx runs fn in one [z0.Do] (SERIALIZABLE) as the person c, with the caller's token judged in the same transaction (needFresh: a login within
// reauthWindow, unless the current password already proved the caller). The patch of the user that goes with a factor is the person's own, under the
// module's key. It answers every refusal itself and returns true when fn did its work.
func (m *Module) factorTx(w http.ResponseWriter, r *http.Request, c caller, needFresh bool, fn func(z0.Tx) (*factorNo, error)) bool {
	var gone, stale bool
	var no *factorNo
	err := m.asPerson(r.Context(), writeFactor, c.id, func(dtx z0.Tx) error {
		gone, stale, no = false, false, nil
		_, fresh, found, err := callerToken(r.Context(), dtx.SQL(), c.tokenID, c.id)
		switch {
		case err != nil:
			return err
		case !found:
			gone = true
		case needFresh && !c.viaCurrent && !fresh:
			stale = true
		default:
			no, err = fn(dtx)
		}
		return err
	})
	switch {
	case err != nil:
		busy(w, "the second factor could not be changed", err)
	case gone:
		tokenGone(w)
	case stale:
		staleLogin(w, r)
	case no != nil:
		m.tellLocked(r, c.id, no.tell)
		problem(w, no.status, no.code, no.detail, 0)
	default:
		return true
	}
	return false
}

func (m *Module) mfaState(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personCaller(w, r, "a second factor")
	if !ok {
		return
	}
	var found, locked bool
	state, left := "none", 0
	err := m.serializable(r.Context(), true, func(tx pgx.Tx) error {
		state, left, locked = "none", 0, false
		var err error
		if _, _, found, err = callerToken(r.Context(), tx, tokenID, p.Actor); err != nil || !found {
			return err
		}
		var on bool
		switch err := tx.QueryRow(r.Context(), `SELECT confirmed_at IS NOT NULL, failures >= $3 FROM identity.mfa
			WHERE user_id = $1 AND (confirmed_at IS NOT NULL OR created_at > now() - $2::float8 * interval '1 second')`, p.Actor, m.acct.confirmTTL.Get(r.Context()).Seconds(), m.thrSet.maxFailures.Get(r.Context())).Scan(&on, &locked); {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case on:
			state = "on"
		default:
			state = "pending"
		}
		return tx.QueryRow(r.Context(), `SELECT count(*) FROM identity.recovery WHERE user_id = $1 AND used_at IS NULL`, p.Actor).Scan(&left)
	})
	switch {
	case err != nil:
		busy(w, "the database could not answer", err)
	case !found:
		tokenGone(w)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"totp": state, "recovery_left": left, "locked": state == "on" && locked})
	}
}

// totpIssuer is the name an authenticator app shows: the host of the issuer, or of the resource.
func (m *Module) totpIssuer() string {
	from := m.cfg.Issuer
	if from == "" {
		from = m.cfg.Resource
	}
	if u, err := url.Parse(from); err == nil && u.Host != "" {
		return u.Host
	}
	return from
}

// noKEK answers as a route that is off when there is no key encryption key to seal a secret with.
func (m *Module) noKEK(w http.ResponseWriter) bool {
	if isKEK(m.opt.kek) {
		return false
	}
	problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
	return true
}

// mfaEnroll writes an unconfirmed factor (it replaces an older unconfirmed one) and answers its secret, once.
func (m *Module) mfaEnroll(w http.ResponseWriter, r *http.Request) {
	if m.noKEK(w) {
		return
	}
	p, tokenID, ok := personCaller(w, r, "a second factor")
	if !ok {
		return
	}
	var b struct {
		Current string `json:"current"`
	}
	if !decode(w, r, &b, "current") {
		return
	}
	c, ok := m.reauth(w, r, "mfa-enroll", p, tokenID, b.Current)
	if !ok {
		return
	}
	secret := make([]byte, totpBytes)
	_, _ = rand.Read(secret) // never fails (Go 1.24)
	sealed, err := m.seal(c.id, "totp", secret)
	if err != nil {
		busy(w, "sealing the secret failed", err)
		return
	}
	if !m.factorTx(w, r, c, true, func(dtx z0.Tx) (*factorNo, error) {
		tag, err := dtx.SQL().Exec(r.Context(), `INSERT INTO identity.mfa AS f (user_id, sealed) VALUES ($1, $2)
			ON CONFLICT (user_id) DO UPDATE SET sealed = excluded.sealed, last_step = 0, created_at = now(), challenge = NULL WHERE f.confirmed_at IS NULL`, c.id, sealed)
		if err == nil && tag.RowsAffected() == 0 {
			return factorEnabled, nil
		}
		return nil, err
	}) {
		return
	}
	text := base32Plain.EncodeToString(secret)
	writeJSON(w, http.StatusCreated, map[string]string{"secret": text, "uri": otpauthURI(m.totpIssuer(), c.email, text)})
}

// newRecovery makes a set of recovery codes: what the person is shown, once, and what is stored.
func newRecovery() (shown []string, digests [][]byte) {
	for range recoveryCodes {
		s := rand.Text()
		shown = append(shown, s[:5]+"-"+s[5:10]+"-"+s[10:15]+"-"+s[15:20]+"-"+s[20:])
		d := sha256.Sum256([]byte(s))
		digests = append(digests, d[:])
	}
	return shown, digests
}

// replaceRecovery deletes the codes of the user and writes the new set.
func replaceRecovery(ctx context.Context, tx pgx.Tx, userID string, digests [][]byte) error {
	if _, err := tx.Exec(ctx, `DELETE FROM identity.recovery WHERE user_id = $1`, userID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO identity.recovery (user_id, digest) SELECT $1, unnest($2::bytea[])`, userID, digests)
	return err
}

// judged is what [Module.secondFactor] decided: ok when the code was accepted and spent; locked when a TOTP code was not judged because
// the factor has too many failures; tell, the user's address, when this refusal is the one that reached the cap; used, the user's address,
// when the code accepted was a recovery code (told after the commit by [Module.tell]).
type judged struct {
	ok, locked bool
	tell, used string
}

// secondFactor judges a second factor of the user in tx: a recovery code when recovery is not empty, else a TOTP code of the confirmed
// factor. What it accepts it spends by ONE conditional UPDATE, and a success of either kind ends the count of failures. A TOTP code that
// was compared and refused (a right code of a spent step too) adds one failure, up to identity.mfa.max_failures, from where no TOTP code
// is judged (RFC 4226 7.2); the caller must commit tx for a refusal too, and after the commit call [Module.tellLocked]. A factor whose
// seal does not open counts nothing, or a deployment with a wrong key would lock every person. The caller has passed the throttle (kind
// "mfa", keyed by the user) and commits what the factor was for in the same transaction.
func (m *Module) secondFactor(ctx context.Context, tx pgx.Tx, userID, code, recovery string) (judged, error) {
	if recovery != "" {
		s := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(recovery))
		if len(s) != recoveryChars {
			return judged{}, nil
		}
		d := sha256.Sum256([]byte(s))
		var email string
		err := tx.QueryRow(ctx, `UPDATE identity.recovery r SET used_at = now() WHERE user_id = $1 AND digest = $2 AND used_at IS NULL
			RETURNING (SELECT email FROM users u WHERE u.id = r.user_id)`, userID, d[:]).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return judged{}, nil
		}
		if err != nil {
			return judged{}, err
		}
		_, err = tx.Exec(ctx, `UPDATE identity.mfa SET failures = 0 WHERE user_id = $1`, userID)
		return judged{ok: err == nil, used: email}, err
	}
	limit := m.thrSet.maxFailures.Get(ctx)
	var locked bool
	err := tx.QueryRow(ctx, `SELECT failures >= $2 FROM identity.mfa WHERE user_id = $1 AND confirmed_at IS NOT NULL`, userID, limit).Scan(&locked)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return judged{}, nil
	case err != nil || locked:
		return judged{locked: locked}, err
	}
	step, ok, opened, err := m.matchFactor(ctx, tx, userID, code, `confirmed_at IS NOT NULL`)
	if err != nil || !opened {
		return judged{}, err
	}
	if ok {
		// RFC 6238 5.2: a step, and every step before it, is accepted once
		tag, err := tx.Exec(ctx, `UPDATE identity.mfa SET last_step = $2, failures = 0 WHERE user_id = $1 AND confirmed_at IS NOT NULL AND last_step < $2 AND failures < $3`, userID, step, limit)
		if err != nil || tag.RowsAffected() == 1 {
			return judged{ok: err == nil}, err
		}
	}
	var crossed bool
	var email string
	err = tx.QueryRow(ctx, `UPDATE identity.mfa f SET failures = failures + 1 WHERE user_id = $1 AND confirmed_at IS NOT NULL AND failures < $2
		RETURNING failures = $2, (SELECT email FROM users u WHERE u.id = f.user_id)`, userID, limit).Scan(&crossed, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return judged{}, nil
	}
	if err != nil || !crossed {
		return judged{}, err
	}
	return judged{tell: email}, nil
}

// tellLocked tells the person and the log that their factor reached its cap, after the commit that made it so.
func (m *Module) tellLocked(r *http.Request, userID, email string) {
	if email == "" {
		return
	}
	slog.Warn("identity: a second factor is locked: too many wrong codes", "event", "mfa_locked", "user", userID)
	m.tell(r, email, PurposeFactorLocked)
}

// tell hands the person at email a notice of purpose, with no code, after the commit that made it so; "" tells nothing.
func (m *Module) tell(r *http.Request, email, purpose string) {
	if email != "" {
		m.mail(Message{To: email, Purpose: purpose, Locale: locale(r)})
	}
}

// matchFactor reads the factor of the user that satisfies where (a constant; $2 and on are args) and compares code with the codes of its OWN
// secret at the database's step and the one before. opened says the code was compared: without a factor, without the key encryption key, or
// when the sealed secret does not open (another key, a moved row), no code is.
func (m *Module) matchFactor(ctx context.Context, tx pgx.Tx, userID, code, where string, args ...any) (step int64, ok, opened bool, err error) {
	var sealed string
	var now int64
	err = tx.QueryRow(ctx, `SELECT sealed, `+totpStepSQL+` FROM identity.mfa WHERE user_id = $1 AND `+where, append([]any{userID}, args...)...).Scan(&sealed, &now) // #nosec G202 -- constants only
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return 0, false, false, nil
	case err != nil || !isKEK(m.opt.kek):
		return 0, false, false, err
	}
	secret, e := m.open(userID, "totp", sealed)
	if e != nil {
		slog.Error("identity: a second factor does not open", "user", userID, "error", e)
		return 0, false, false, nil
	}
	step, ok = totpMatch(secret, code, now)
	return step, ok, true, nil
}

// mfaConfirm proves the unconfirmed factor with one of its codes, turns it on and answers the first recovery codes, once.
func (m *Module) mfaConfirm(w http.ResponseWriter, r *http.Request) {
	if m.noKEK(w) {
		return
	}
	p, tokenID, ok := personCaller(w, r, "a second factor")
	if !ok {
		return
	}
	var b struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &b, "code") {
		return
	}
	shown, digests := newRecovery()
	ids, ok := m.gateIDs(w, r, "mfa", p.Actor, true)
	if !ok {
		return
	}
	ctx := r.Context()
	var email string
	if !m.factorTx(w, r, caller{id: p.Actor, tokenID: tokenID}, false, func(dtx z0.Tx) (*factorNo, error) {
		tx := dtx.SQL()
		step, ok, _, err := m.matchFactor(ctx, tx, p.Actor, b.Code, `confirmed_at IS NULL AND created_at > now() - interval '1 second' * `+strconv.Itoa(int(m.acct.confirmTTL.Get(ctx).Seconds())))
		if err != nil || !ok {
			return factorBadCode, err
		}
		// last_step too: the code that confirms is not accepted again as a second step
		err = tx.QueryRow(ctx, `UPDATE identity.mfa f SET confirmed_at = now(), last_step = $2 WHERE user_id = $1 AND confirmed_at IS NULL AND last_step < $2
			RETURNING (SELECT email FROM users u WHERE u.id = f.user_id)`, p.Actor, step).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return factorBadCode, nil
		}
		if err != nil {
			return nil, err
		}
		if err = replaceRecovery(ctx, tx, p.Actor, digests); err != nil {
			return nil, err
		}
		return nil, m.markFactor(ctx, dtx, p.Actor, true)
	}) {
		return
	}
	m.thr.forgive(ctx, ids)
	m.tell(r, email, PurposeFactorAdded)
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": shown})
}

// mfaRegenerate replaces the recovery codes: only from a login that used the second factor.
func (m *Module) mfaRegenerate(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personCaller(w, r, "a second factor")
	if !ok {
		return
	}
	var b struct {
		Current string `json:"current"`
	}
	if !decode(w, r, &b, "current") {
		return
	}
	if amr, _ := p.Claims["amr"].([]string); !slices.Contains(amr, "mfa") {
		problem(w, http.StatusForbidden, "mfa_login_required", "new recovery codes need a login with the second factor", 0)
		return
	}
	c, ok := m.reauth(w, r, "mfa-recovery", p, tokenID, b.Current)
	if !ok {
		return
	}
	shown, digests := newRecovery()
	if !m.factorTx(w, r, c, true, func(dtx z0.Tx) (*factorNo, error) {
		tx := dtx.SQL()
		var on bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM identity.mfa WHERE user_id = $1 AND confirmed_at IS NOT NULL)`, c.id).Scan(&on); err != nil || !on {
			return factorNotEnabled, err
		}
		return nil, replaceRecovery(r.Context(), tx, c.id, digests)
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": shown})
}

// mfaRemove deletes the factor and its codes, against a second factor judged as at a login.
func (m *Module) mfaRemove(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personCaller(w, r, "a second factor")
	if !ok {
		return
	}
	var b struct {
		Current  string `json:"current"`
		Code     string `json:"code"`
		Recovery string `json:"recovery_code"`
	}
	if !decode(w, r, &b, "current and code or recovery_code") {
		return
	}
	if (b.Code == "") == (b.Recovery == "") {
		problem(w, http.StatusBadRequest, "invalid_record", "give code or recovery_code", 0)
		return
	}
	c, ok := m.reauth(w, r, "mfa-remove", p, tokenID, b.Current)
	if !ok {
		return
	}
	ids, ok := m.gateIDs(w, r, "mfa", c.id, true)
	if !ok {
		return
	}
	ctx := r.Context()
	var judgment *judged // nil until a code was judged
	removed := m.factorTx(w, r, c, true, func(dtx z0.Tx) (*factorNo, error) {
		tx := dtx.SQL()
		j, err := m.secondFactor(ctx, tx, c.id, b.Code, b.Recovery)
		judgment = &j
		switch {
		case err != nil:
			return nil, err
		case j.locked:
			return factorLocked, nil
		case !j.ok:
			no := *factorBadCode
			no.tell = j.tell
			return &no, nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM identity.recovery WHERE user_id = $1`, c.id); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM identity.mfa WHERE user_id = $1`, c.id); err != nil {
			return nil, err
		}
		return nil, m.markFactor(ctx, dtx, c.id, false)
	})
	if judgment != nil && (removed || !judgment.ok) { // an accepted code whose transaction did not commit is no event
		o := "refused"
		switch {
		case judgment.ok:
			o = "ok"
		case judgment.locked:
			o = "locked"
		}
		m.event(r, "second_factor", o, "user", c.id, "factor", factorName(b.Recovery))
	}
	if !removed {
		return
	}
	m.thr.forgive(ctx, ids)
	m.tell(r, c.email, PurposeFactorRemoved)
	m.tell(r, judgment.used, PurposeRecoveryCodeUsed)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// ErrNoSecondFactor is what [ResetSecondFactor] returns when no live user of the address has a factor.
var ErrNoSecondFactor = errors.New("identity: no user of this address has a second factor")

// ResetSecondFactor deletes the factor and the recovery codes of the user of an address, for a person who lost both: the next login needs
// no second step. It returns the user's id. It writes as the operator, as [AddUser] does (the command z0identity mfa reset, which logs who
// did): the codes and the factor are the module's own tables, in the Do of the patch that clears mfa_confirmed_at of the user, which the
// rows of the application judge (a row for the operator on a patch of a user: docs/identity.md) and which leaves its outbox rows, naming the
// operator. A refusal is the error of the call and nothing changed. The Do is the one of [AddUser]: the module's resources over pool.
func ResetSecondFactor(ctx context.Context, pool *pgxpool.Pool, email string) (userID string, err error) {
	key, err := EmailKey(email)
	if err != nil {
		return "", err
	}
	err = operate(ctx, pool, writeReset, func(tx z0.Tx) error {
		userID = ""
		users, e := tx.List("user", 1, z0.Eq("email_key", key))
		if e != nil {
			return e
		}
		if len(users) == 0 {
			return ErrNoSecondFactor
		}
		id, _ := users[0]["id"].(string)
		sql := tx.SQL()
		if _, e := sql.Exec(tx.Context(), `DELETE FROM identity.recovery WHERE user_id = $1`, id); e != nil {
			return e
		}
		tag, e := sql.Exec(tx.Context(), `DELETE FROM identity.mfa WHERE user_id = $1`, id)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return ErrNoSecondFactor
		}
		userID = id
		if users[0]["mfa_confirmed_at"] == nil {
			return nil
		}
		return patchUser(tx, id, map[string]any{"mfa_confirmed_at": nil})
	})
	return userID, err
}
