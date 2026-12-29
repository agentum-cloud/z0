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

// The browser session: a cookie holding an opaque id, kept as a row of token of kind browser by its digest (never the id). The
// provider's pages read it, and the pages of the application through [Identity.Session] (z0 reads the cookie under their prefix alone): the API takes a
// bearer token only, so a request that carries the cookie to it is anonymous.
const (
	prefixBrowser = "z0bs_"
	cookieSession = "__Host-z0_session"
	cookieCSRF    = "__Host-z0_csrf"
	cookieReset   = "__Host-z0_reset"   // the code a forgotten password waits for ([waitCookie])
	cookieSignup  = "__Host-z0_signup"  // the code an account to make waits for
	cookieAddress = "__Host-z0_address" // the address of who has just set a password, for the sign-in after it ([Page.welcome])
)

type bsession struct {
	actor    string
	kind     z0.Kind
	authTime time.Time
	amr      []string
	digest   string
	session  string // the id of its session record: the sid of the ID tokens of the codes made from it
	id       string // the id of its row, which is no credential
	email    string // the address of the user
	name     string // the user's field name, "" in an application whose User has none
}

// browserSQL reads a browser session by its digest ($1): live (identity.session_live, $2 the idle limit in seconds), and whether its last use is a
// minute old. The name is read through to_jsonb: the module's own User has none, an application's may.
const browserSQL = `SELECT t.actor_id::text, t.auth_time, t.amr, t.principal_kind, t.used_at IS NULL OR t.used_at < now() - interval '1 minute', coalesce(t.session_id::text, ''),
		t.id::text, u.email, coalesce(to_jsonb(u) ->> 'name', '')
	FROM token t JOIN users u ON u.id = t.actor_id WHERE t.digest = $1 AND t.kind = 'browser' AND identity.session_live(t, $2)`

// scanBrowser reads row, the answer of browserSQL to digest. live is false for no row, and for a row whose kind this release does not know, which is
// nobody's (fails closed).
func scanBrowser(row pgx.Row, digest string) (bs bsession, stale, live bool, err error) {
	var kind, amr string
	err = row.Scan(&bs.actor, &bs.authTime, &amr, &kind, &stale, &bs.session, &bs.id, &bs.email, &bs.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return bsession{}, false, false, nil
	}
	if err != nil {
		return bsession{}, false, false, err
	}
	bs.digest, bs.kind, bs.amr = digest, z0.ParseKind(kind), strings.Fields(amr)
	if bs.kind == z0.KindUnknown {
		slog.Error("identity: a browser session row stores a kind that is not one")
		return bs, stale, false, nil
	}
	return bs, stale, true, nil
}

// touchSQL writes the use of a browser session ($1 its digest) only while it is live under the idle limit ($2) read in the use's own transaction:
// a session that timed out between the read and the write, or whose limit was lowered, is not revived. The trigger identity.session_settle writes the
// record's last use in the same transaction. It runs at READ COMMITTED: session_live reads users at the statement's snapshot, and every writer
// that takes a session's liveness through users (a disable, end_sessions, a reset: users_cut_tokens) also ends its token row, which the touch
// waits for and reads again at its latest version, so a touch blocked by such an end writes nothing.
// Law: IdentityPredicates.touch_rc_check_sound
// The control, a touch that checks nothing: IdentityPredicates.touch_unchecked_revives.
const touchSQL = `UPDATE token t SET used_at = now() WHERE t.digest = $1 AND t.kind = 'browser' AND identity.session_live(t, $2)`

// endBrowserSQL is the ONE end of a browser session by its digest ($1): a logout, and a login that replaces the session of the request.
const endBrowserSQL = `UPDATE token SET ` + endStamp + ` WHERE digest = $1 AND kind = 'browser' AND deleted_at IS NULL`

// browser reads the session of the request's cookie: live (identity.session_live: not revoked, within its absolute end and the idle limit the setting
// says now, of a user who can act, above the user's cut S). The last use is written at most once a minute, by a write that holds only while the session is
// live (touchSQL): a use that finds it dead at its write is no use, and the session is not live. ok is false for no cookie or one that is not live.
//
// It is for the module's own pages. Every use asks the table of session first ([Identity.useBrowser]): one the table refuses is not written, so that no
// visit of a page of the module keeps alive a session the pages of the application may no longer use, and the module's page goes on, by the questions it
// asks itself (askCode, issueCode, the grants). A question or a write that fails is logged and the page goes on too. [Identity.verifySession] is the
// reading that refuses for each.
func (m *Identity) browser(r *http.Request) (bs bsession, ok bool, err error) {
	ck, e := r.Cookie(cookieSession)
	if e != nil || !shaped(ck.Value, prefixBrowser) {
		return bs, false, nil
	}
	bs, stale, ok, err := m.readBrowser(r.Context(), z0.DigestOf(ck.Value))
	if err != nil || !ok || !stale {
		return bs, ok, err
	}
	switch used, e := m.useBrowser(r.Context(), bs); {
	case errors.Is(e, errSessionRefused):
	case e != nil:
		slog.Warn("identity: the last use of a browser session was not written", "error", e)
	case !used:
		return bsession{}, false, nil
	}
	return bs, true, nil
}

// idle is the idle limit of a browser session in seconds, the setting identity.browser.idle_ttl as it is now: every check reads it, both ways (a lowered
// limit ends an unused session at once, a raised one applies to the sessions the hourly prune has not yet removed).
// Law: IdentityPredicates.idle_witness
func (m *Identity) idle(ctx context.Context) float64 { return m.prov.browserIdle.Get(ctx).Seconds() }

// newBrowser makes the id of the session of a login. write inserts its row in tx and ends the old session of the request, if any, in the
// same transaction (a new id at every login: a session id planted before the login is no use after it); set gives the browser the cookie,
// after the commit.
func (m *Identity) newBrowser(r *http.Request) (write func(dtx z0.Tx, actor string, amr []string) error, set func(http.ResponseWriter)) {
	ctx := r.Context()
	tok, d := newToken(prefixBrowser)
	fam := newUUID()
	abs := m.prov.browserAbsolute.Get(ctx)
	old, _ := r.Cookie(cookieSession)
	write = func(dtx z0.Tx, actor string, amr []string) error {
		// the Do's context asks the rows in the Do's transaction
		ctx, tx := dtx.Context(), platform.SQL(dtx)
		if e := m.askSession(ctx, tx, personAsk(actor, amr)); e != nil { // the rows of session, in the transaction that issues the session
			return e
		}
		if old != nil && shaped(old.Value, prefixBrowser) {
			if _, e := tx.Exec(ctx, endBrowserSQL, z0.DigestOf(old.Value)); e != nil {
				return e
			}
		}
		if e := recordSession(dtx, fam, actor, sessionBrowser); e != nil { // the record first: the row names it, and reads it live
			return e
		}
		return wrote(tx.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, session_id, scopes, audience, auth_time, amr, expires_at, used_at, principal_kind, created_at)
			SELECT $1, 'browser', $2::text, $3, $2::text::uuid, '', '', now(), $4, now() + $5::float8 * interval '1 second', now(), 'person', $6
			WHERE identity.can_login($3::uuid) AND $6::timestamptz > identity.cut('S', $3::uuid)
			  AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = $2::text::uuid AND s.deleted_at IS NULL)`,
			d, fam, actor, list(amr), abs.Seconds(), z0.At(ctx))) // created_at is the instant of the request, the one clock of the marks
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
// errors of enrolStep as loginPair has them). hash is the stored hash a password login checked, read again in the Do ([Identity.issueLogin]).
func (m *Identity) startBrowser(w http.ResponseWriter, r *http.Request, actor, hash, amr string) error {
	write, set := m.newBrowser(r)
	var challenge, enrol string
	ttl := m.acct.loginTTL.Get(r.Context())
	err := z0.Do(r.Context(), z0.AsHandler(m.self), func(dtx z0.Tx) (e error) {
		challenge, enrol, e = m.issueLogin(dtx, actor, hash, []string{amr}, ttl, write)
		return e
	})
	if err = loginIssued(challenge, enrol, ttl, err); err != nil {
		return err
	}
	set(w)
	return nil
}

// browserLive reads the session again inside tx and says whether it is still live (identity.session_live, idle the limit in seconds: a logout, a
// reset or a timeout that came before is seen). The user, the login time, the methods and the kind it returns are the row's of this transaction, never
// what the request read before it.
// Law: IdentityPredicates.live_iff
func browserLive(ctx context.Context, tx pgx.Tx, digest string, idle float64) (bs bsession, live bool, err error) {
	bs, _, live, err = scanBrowser(tx.QueryRow(ctx, browserSQL, digest, idle), digest)
	return bs, live, err
}

// freshBrowser reads whether the browser session of a digest ($1) is a live one (identity.session_live, $2 the idle limit) whose login is at most $3
// seconds old (identity.login_fresh): the age a sensitive act asks (reauthWindow) and the consent's max_age.
// Law: IdentityPredicates.reauth_boundary
const freshBrowser = `SELECT EXISTS (SELECT 1 FROM token t WHERE t.digest = $1 AND t.kind = 'browser' AND identity.login_fresh(t, $2, $3))` // #nosec G101 -- a SQL query
