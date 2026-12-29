// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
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

// ownLogin says the token of p is of a kind a login of the module makes: an access token (fromClient says whether an application holds it), or the
// browser session, which is a Principal only of a request of the application's pages ([Identity.Session]).
// Law: Pages.account_takes_browser_session
func ownLogin(p z0.Principal) bool {
	kind, _ := p.Claims["token_kind"].(string)
	return kind == tokenKindAccess || kind == tokenKindSession
}

// callerWithAccessToken reads the caller of a person's own change (POST /users/{id}/change_password, request_email_change and end_other_sessions): an access token of
// the module, or the browser session of the application's pages. A key never changes a password or an address; a refresh token is no Principal at all.
// It answers 401 or 403 itself and returns false then.
func callerWithAccessToken(w http.ResponseWriter, r *http.Request) (p z0.Principal, tokenID string, ok bool) {
	p, ok = z0.PrincipalFrom(r.Context())
	tokenID, _ = p.Claims["token_id"].(string)
	switch {
	case !ok:
		problem(w, http.StatusUnauthorized, "unauthorized", "a token is needed", 0)
	case !ownLogin(p) || tokenID == "":
		problem(w, http.StatusForbidden, "forbidden", "only an access token makes this change", 0)
	case fromClient(p): // fail closed: a token that does not say it is a login's is not one
		problem(w, http.StatusForbidden, "forbidden", "a token issued to an application does not make this change: sign in", 0)
	default:
		return p, tokenID, true
	}
	return p, "", false
}

// callerOnSelf is [callerWithAccessToken] for the overrides of the action of a user on themselves: the id of the path must be the caller's, else 404 (the same
// answer for another's id and an unknown one), before any body is read.
func callerOnSelf(w http.ResponseWriter, r *http.Request) (p z0.Principal, tokenID string, ok bool) {
	if p, tokenID, ok = callerWithAccessToken(w, r); !ok {
		return p, "", false
	}
	if !strings.EqualFold(r.PathValue("id"), p.Actor) {
		problem(w, http.StatusNotFound, "not_found", "no such user", 0)
		return p, "", false
	}
	return p, tokenID, true
}

// personOnSelf is [callerOnSelf] for the overrides of the second factor: the caller is a person's own login with no Via (the predicate of
// model.Actor.Persons, internal/model/digest.go:111, which a contrib module does not import, by z0's own rule: callerWithAccessToken has refused a key, a client's token and
// a token that is no access token), else 403 with nothing written and nothing answered: the secret and the codes are a person's alone.
func personOnSelf(w http.ResponseWriter, r *http.Request) (p z0.Principal, tokenID string, ok bool) {
	if p, tokenID, ok = callerOnSelf(w, r); !ok {
		return p, "", false
	}
	if p.Kind != z0.KindPerson || p.Via != "" {
		problem(w, http.StatusForbidden, "forbidden", "only a person's own login has a second factor", 0)
		return p, "", false
	}
	return p, tokenID, true
}

// reauthWindow is how recent a login (auth_time) must be for a password or email change without the current password (ASVS 6.2.3).
const reauthWindow = 10 * time.Minute

// tokenRow is the caller's access token as tokenOf reads it: its family, whether its login (auth_time, which a refresh copies and never
// renews) is within reauthWindow, and the methods of that login (amr), read from the same row: the credential-write check takes the login's
// age and methods from the login row, never from the request (law Passkey).
type tokenRow struct {
	family string
	fresh  bool
	amr    []string
}

// tokenOf is the one read, in tx, of the row tokenID of a login of the user actor (an access token, or the browser session of a page), for the routes of a
// caller: a live row (identity.session_live, idle the limit of a browser session in seconds, which an access token has none of),
// whether its login is fresh (identity.login_fresh, at most reauthWindow old) and its methods. found is false for a token that is revoked, expired,
// not the actor's, of a user who is disabled, deleted or no person (identity.can_login: a token a non-person held is never a person's), or at or below
// the user's cut S.
// Law: IdentityPredicates.reauth_boundary
func tokenOf(ctx context.Context, tx pgx.Tx, tokenID, actor string, idle float64) (t tokenRow, found bool, err error) {
	var amr string
	err = tx.QueryRow(ctx, `SELECT t.family, identity.login_fresh(t, $4, $2), t.amr FROM token t
		WHERE t.id = $1 AND t.kind IN ('access', 'browser') AND t.client_id IS NULL AND t.actor_id::text = $3 AND identity.session_live(t, $4) AND identity.can_login(t.actor_id)`,
		tokenID, reauthWindow.Seconds(), actor, idle).Scan(&t.family, &t.fresh, &amr)
	if errors.Is(err, pgx.ErrNoRows) {
		return tokenRow{}, false, nil
	}
	t.amr = strings.Fields(amr)
	return t, err == nil, err
}

// staleLogin is the 401 step-up of RFC 9470 for a login older than reauthWindow.
func staleLogin(w http.ResponseWriter, r *http.Request) {
	z0.WriteStepUp(w, r, "", int(reauthWindow.Seconds()))
}

func tokenGone(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "unauthorized", "the token is no longer valid", 0)
}

// caller is who asks for a sensitive change, once it passed the throttle and proved itself.
type caller struct {
	id, tokenID string
	email       string // the address of the user, as stored
	viaCurrent  bool   // the current password was given and matched: no fresh login is needed
}

// reauth throttles and checks the caller of a sensitive change: the current password (it must match when given), or a fresh login. It
// answers itself and returns false when it refuses. The throttle is counted before a hash; a stale caller with no password costs none.
func (m *Identity) reauth(w http.ResponseWriter, r *http.Request, kind string, p z0.Principal, tokenID, current string) (c caller, ok bool) {
	if len(current) > maxPassword {
		problem(w, http.StatusBadRequest, "invalid_record", passwordSizeRule, 0)
		return c, false
	}
	if !m.gate(w, r, kind, p.Actor, true) {
		return c, false
	}
	ctx := r.Context()
	c = caller{id: p.Actor, tokenID: tokenID}
	var fresh, found bool
	var stored string
	err := m.serializable(ctx, true, func(tx pgx.Tx) error {
		fresh, found, stored = false, false, ""
		var t tokenRow
		var e error
		t, found, e = tokenOf(ctx, tx, tokenID, p.Actor, m.idle(ctx))
		fresh = t.fresh
		if e != nil || !found {
			return e
		}
		return tx.QueryRow(ctx, `SELECT u.email, coalesce(w.hash, '') FROM users u LEFT JOIN password w ON w.user_id = u.id AND w.deleted_at IS NULL WHERE u.id = $1`,
			p.Actor).Scan(&c.email, &stored)
	})
	switch {
	case err != nil:
		busy(w, "the database could not answer", err)
		return c, false
	case !found:
		tokenGone(w)
		return c, false
	case current == "" && !fresh:
		staleLogin(w, r)
		return c, false
	case current == "":
		return c, true
	}
	h := stored
	if h == "" {
		h = m.dummy // the same work whether or not there is a password
	}
	match, _, err := m.hash.check(ctx, current, h)
	switch {
	case errors.Is(err, errBadHash):
		slog.Error("identity: a stored hash is refused", "user", p.Actor)
		match = false
	case err != nil:
		hashFailed(w, err)
		return c, false
	}
	if !match || stored == "" {
		m.event(r, "reauth", "refused", "user", p.Actor, "kind", kind)
		problem(w, http.StatusForbidden, "invalid_credentials", "the current password is wrong", 0)
		return c, false
	}
	m.event(r, "reauth", "ok", "user", p.Actor, "kind", kind)
	c.viaCurrent = true
	return c, true
}

// setPassword is the ONE write of a user's password ($1 the user, $2 the hash): a change and a reset, only while the user can act, read in the
// statement; no row written is errCannotAct (wrote). It clears rehashed_from (an insert leaves it NULL): no login that checked a
// hash of before is licensed by the row after it ([passwordHeld]).
// Law: CredTx.cut_leaves_no_old_password_session
const setPassword = `INSERT INTO password AS w (user_id, hash, changed_at) SELECT $1, $2, now() WHERE identity.can_login($1::uuid)
	ON CONFLICT (user_id) DO UPDATE SET hash = EXCLUDED.hash, rehashed_from = NULL, changed_at = now(), version = w.version + 1, updated_at = now()`

// passwordBody is the body of POST /users/{id}/change_password: the route's document and the handler's read are this one declaration. The
// floor of the Body is the least the setting identity.password.min_length can be (the running minimum is [Identity.passwordOK]'s) and the
// ceiling is in characters, below the 1024 bytes [maxPassword] that [Identity.reauth] and the hash keep.
var passwordBody = z0.Body{
	z0.String("current").MaxLen(maxPassword).Optional().Secret(),
	z0.String("new").MinLen(minPassword).MaxLen(maxPassword).Secret(),
}

// changePassword is the override of the action change_password of the user, POST /users/{id}/change_password (an access token of the person's
// own login): the current password or a fresh login, a new password of 8 to 1024 bytes. One transaction reads the token again, makes the action
// (the rows of the app judge it) with the instant of the credential change (credentials_changed_at, as a reset: Accounts.credReset), sets the hash and
// revokes the user's other sessions (the caller's family stays). The keys, the consents and the links to other providers' sign-ins made before the
// instant are deleted in the same transaction ([Identity.cutRows]; a refused delete fails the change whole): a password changed because another held
// it must not leave that one's key or sign-in. The passkeys stay as second factors, as at a reset ([Identity.passwordStamp]): the next sign-in asks for
// one after the new password. The caller's session stays with its methods (it used a factor, if one is on); every pending second step ends, since a
// step does not ask whether the passkey may sign in alone. The same transaction revokes every live token of an application of the person ([revokeClientTokens]), so they
// end at the commit and the person consents again; the deleted grants only tidy (their cascade into token). The address is told through the mail plugin: the notice is a row of `mail` in the same transaction. 204. The password is in no record, event, outbox row or error.
func (m *Identity) changePassword(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := callerOnSelf(w, r)
	if !ok {
		return
	}
	b, ok := passwordBody.Read(w, r)
	if !ok {
		return
	}
	m.newPassword(w, r, p, tokenID, asString(b["current"]), asString(b["new"]))
}

// newPassword is what POST /users/{id}/change_password does with what it read, for the person p whose login is the row tokenID: the page of the account
// too ([Identity.passwordSubmit]).
func (m *Identity) newPassword(w http.ResponseWriter, r *http.Request, p z0.Principal, tokenID, current, next string) {
	if !m.passwordOK(r.Context(), next, "") { // the address is read by reauth: its word is judged after it
		problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
		return
	}
	c, ok := m.reauth(w, r, "password", p, tokenID, current)
	if !ok {
		return
	}
	if !m.passwordOK(r.Context(), next, c.email) {
		problem(w, http.StatusBadRequest, "invalid_record", m.passwordRule(r.Context()), 0)
		return
	}
	hash, err := m.hash.make(r.Context(), next) // before the transaction: it can run many times
	if err != nil {
		hashFailed(w, err)
		return
	}
	ctx := r.Context()
	if done, _ := m.callerTx(w, r, c, true, "the database could not answer", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		tx := platform.SQL(dtx)
		// the token is read before this lock by a plain SELECT, which takes none: the order of deleteOpenCodes holds
		if _, e := tx.Exec(ctx, `SELECT FROM users WHERE id = $1 FOR NO KEY UPDATE`, c.id); e != nil {
			return nil, e
		}
		if no, e := credentialOK(dtx, c, p, t); no != nil || e != nil { // A.3: a person's own fresh login, with the second factor when one is on
			return no, e
		}
		// ONE patch of the user, as a reset makes it: the instant of the credential change (credentials_changed_at), which at the commit ends the
		// person's keys, consents and links of before (cutK), and above which their passkeys stay second factors; the rows judge the action, and a
		// refused one leaves nothing written (the Do rolls back)
		stamp, e := m.passwordStamp(dtx, c.id)
		if e != nil {
			return nil, e
		}
		if e = actUser(dtx, c.id, userActionChangePassword, map[string]any{"credentials_changed_at": stamp}); e != nil {
			return nil, e
		}
		if e := wrote(tx.Exec(ctx, setPassword, c.id, hash)); e != nil {
			return nil, e
		}
		if _, e := revokeOthers(ctx, tx, c.id, t.family, m.idle(ctx)); e != nil {
			return nil, e
		}
		if e = revokeClientTokens(ctx, tx, c.id); e != nil { // the applications' tokens end at the commit, whatever the deletes after it do
			return nil, e
		}
		if e = deleteOpenCodes(ctx, tx, c.id); e != nil {
			return nil, e
		}
		if e = m.cutRows(dtx, c.id, false); e != nil { // the keys, consents and links of before, deleted at the commit of the stamp
			return nil, e
		}
		return nil, m.notice(dtx, Message{To: c.email, Purpose: PurposePasswordChanged, Locale: locale(r)}) // in the transaction of the change: it is never lost
	}); !done {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// emailBody is the body of POST /users/{id}/request_email_change, read and documented as one declaration; [EmailKey] is the rule of the address.
var emailBody = z0.Body{
	z0.String("email").MaxLen(maxEmail),
	z0.String("current").MaxLen(maxPassword).Optional().Secret(),
}

// requestEmailChange is the override of the action request_email_change of the user, POST /users/{id}/request_email_change (an access token of the person's own
// login): the current password or a fresh login, and the new address. It makes the action (the rows of the app judge it), sends a
// verify code to the NEW address (the challenge keeps the family of the caller's session: it is judged only while that session lives) and answers 202 {challenge, expires_in} whether that address is free or taken (for a taken one the
// challenge belongs to no user). The address changes when the code is verified at POST {Prefix}/otp/verify.
func (m *Identity) requestEmailChange(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := callerOnSelf(w, r)
	if !ok {
		return
	}
	b, ok := emailBody.Read(w, r)
	if !ok {
		return
	}
	address, current := asString(b["email"]), asString(b["current"])
	key, err := EmailKey(address)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid_record", "the email is not accepted", 0)
		return
	}
	c, ok := m.reauth(w, r, "email", p, tokenID, current)
	if !ok || !m.sendGate(w, r, key) {
		return
	}
	ch := m.challenge(r.Context())
	ctx := r.Context()
	var sent bool
	if done, _ := m.callerTx(w, r, c, true, "the database could not answer", z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		sent = false
		if e := actUser(dtx, c.id, userActionRequestEmailChange, nil); e != nil { // the rows judge it first: a refused one has written nothing
			return nil, e
		}
		// the code names the asker only while the asker can act, read in the statement; the new address is kept as core keeps an Email, its key
		// (the mail goes to the address as typed)
		return nil, platform.SQL(dtx).QueryRow(ctx, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, family, expires_at, created_at)
			SELECT $1, $2, CASE WHEN NOT EXISTS (SELECT 1 FROM users WHERE email = $3 AND deleted_at IS NULL) THEN $4::uuid END, $3, 'change', $6,
			  now() + $5::float8 * interval '1 second', $7
			WHERE identity.can_login($4::uuid)
			RETURNING user_id IS NOT NULL`, ch.id, ch.digest, key, c.id, ch.ttl.Seconds(), t.family, z0.At(ctx)).Scan(&sent)
	}); !done {
		return
	}
	if sent {
		m.mail(r.Context(), Message{To: address, Purpose: PurposeChange, Code: ch.code, ExpiresIn: ch.ttl, Locale: locale(r)})
	}
	ch.answer(w)
}
