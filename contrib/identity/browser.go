// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The browser session: a cookie holding an opaque id, kept as a row of identity.token of kind browser by its digest (never the id). The
// provider's pages read it and nothing else does: the API takes a bearer token only, so a request that carries the cookie to the API is
// anonymous.
const (
	prefixBrowser = "z0bs_"
	cookieSession = "__Host-z0_session"
	cookieCSRF    = "__Host-z0_csrf"
)

type bsession struct {
	actor    string
	kind     z0.Kind
	authTime time.Time
	amr      []string
	digest   []byte
}

// browser reads the session of the request's cookie: live (not revoked, within both lifetimes), of a user who is neither disabled nor
// deleted. The last use is written at most once a minute. ok is false for no cookie or one that is not live.
func (m *Module) browser(r *http.Request) (bs bsession, ok bool, err error) {
	ck, e := r.Cookie(cookieSession)
	if e != nil || !shaped(ck.Value, prefixBrowser) {
		return bs, false, nil
	}
	ctx := r.Context()
	bs.digest = digestOf(ck.Value)
	var kind string
	var stale bool
	err = m.pool.QueryRow(ctx, `SELECT t.actor::text, t.auth_time, t.amr, t.principal_kind, t.used_at IS NULL OR t.used_at < now() - interval '1 minute'
		FROM identity.token t JOIN users u ON u.id = t.actor
		WHERE t.digest = $1 AND t.kind = 'browser' AND t.revoked_at IS NULL AND t.expires_at > now()
		  AND coalesce(t.used_at, t.created_at) > now() - $2::float8 * interval '1 second' AND u.disabled_at IS NULL AND u.deleted_at IS NULL
			  AND t.created_at > `+cutS("t.actor"),
		bs.digest, m.prov.browserIdle.Get(ctx).Seconds()).Scan(&bs.actor, &bs.authTime, &bs.amr, &kind, &stale)
	if errors.Is(err, pgx.ErrNoRows) {
		return bs, false, nil
	}
	if err != nil {
		return bs, false, err
	}
	if bs.kind = z0.ParseKind(kind); bs.kind == z0.KindUnknown { // fails closed: a kind this release does not know is nobody's
		slog.Error("identity: a browser session row stores a kind that is not one")
		return bs, false, nil
	}
	if stale {
		if e := m.serializable(ctx, false, func(tx pgx.Tx) error {
			_, e := tx.Exec(ctx, `UPDATE identity.token SET used_at = now() WHERE digest = $1`, bs.digest)
			return e
		}); e != nil {
			slog.Warn("identity: the last use of a browser session was not written", "error", e)
		}
	}
	return bs, true, nil
}

// newBrowser makes the id of the session of a login. write inserts its row in tx and ends the old session of the request, if any, in the
// same transaction (a new id at every login: a session id planted before the login is no use after it); set gives the browser the cookie,
// after the commit.
func (m *Module) newBrowser(r *http.Request) (write func(dtx z0.Tx, actor string, amr []string) error, set func(http.ResponseWriter)) {
	ctx := r.Context()
	tok, d := newToken(prefixBrowser)
	fam := newUUID()
	abs := m.prov.browserAbsolute.Get(ctx)
	old, _ := r.Cookie(cookieSession)
	write = func(dtx z0.Tx, actor string, amr []string) error {
		// the Do's context asks the rows in the Do's transaction
		ctx, tx := dtx.Context(), dtx.SQL()
		if e := m.askSession(ctx, tx, personAsk(actor, amr)); e != nil { // the rows of session, in the transaction that issues the session
			return e
		}
		if old != nil && shaped(old.Value, prefixBrowser) {
			if _, e := tx.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE digest = $1 AND kind = 'browser' AND revoked_at IS NULL`, digestOf(old.Value)); e != nil {
				return e
			}
		}
		if e := wrote(tx.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, used_at, principal_kind, created_at)
			SELECT $1, gen_random_uuid(), 'browser', $2, $3, '{}', '{}', now(), $4, now() + $5::float8 * interval '1 second', now(), 'person', $6 WHERE `+canActSQL("$3"),
			d, fam, actor, amr, abs.Seconds(), z0.At(ctx))); e != nil { // created_at is the instant of the request, the one clock of the marks
			return e
		}
		return recordSession(dtx, fam, actor, sessionBrowser)
	}
	set = func(w http.ResponseWriter) {
		http.SetCookie(w, sessionCookie(tok, int(abs/time.Second)))
	}
	return write, set
}

// sessionCookie is the cookie of a browser session with value; a maxAge below 0 deletes it.
func sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: cookieSession, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

// startBrowser makes the session of a login from a first factor and sets its cookie. For a user with a second factor it makes none and
// returns [pendingLogin]; for a user with none whom the rows of session refuse and would let in with one, none and [enrolRequired] (the other
// errors of enrolStep as loginPair has them).
func (m *Module) startBrowser(w http.ResponseWriter, r *http.Request, actor, amr string) error {
	write, set := m.newBrowser(r)
	var challenge, enrol string
	ttl := m.acct.pendingTTL.Get(r.Context())
	err := z0.Do(r.Context(), z0.AsHandler(m.self), func(dtx z0.Tx) (e error) {
		challenge, enrol, e = m.issueLogin(dtx, actor, []string{amr}, ttl, write)
		return e
	})
	switch {
	case err != nil:
		return err
	case challenge != "":
		return pendingLogin{challenge, ttl}
	case enrol != "":
		return enrolRequired{enrol, ttl}
	}
	set(w)
	return nil
}

// browserLive reads the session again inside tx and says whether it is still live (a logout or a reset that committed before is seen). The
// user, the login time, the methods and the kind it returns are the row's of this transaction, never what the request read before it.
func browserLive(ctx context.Context, tx pgx.Tx, digest []byte) (bs bsession, live bool, err error) {
	var kind string
	err = tx.QueryRow(ctx, `SELECT t.actor::text, t.auth_time, t.amr, t.principal_kind FROM identity.token t JOIN users u ON u.id = t.actor
		WHERE t.digest = $1 AND t.kind = 'browser' AND t.revoked_at IS NULL AND t.expires_at > now() AND u.disabled_at IS NULL AND u.deleted_at IS NULL
		AND t.created_at > `+cutS("t.actor"),
		digest).Scan(&bs.actor, &bs.authTime, &bs.amr, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return bs, false, nil
	}
	bs.digest, bs.kind = digest, z0.ParseKind(kind)
	return bs, err == nil && bs.kind != z0.KindUnknown, err
}
