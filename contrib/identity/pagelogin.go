// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// A login begun by a page of the application (contrib/ui, z0.Plugin.Pages), with no OAuth client: a browser that opens a page with no session comes to
// GET /login?return=<the page>, signs in by the same forms as an authorization request's, and lands on that page. The return is kept nowhere on the
// server: the field request of the forms carries it, and it is judged again each time it is used ([Identity.land]).

// defaultPagesPrefix is where the pages of the application are unless [WithPagesPrefix] says another: the prefix of contrib/ui.
const defaultPagesPrefix = "/app"

// maxReturn is the longest return address: the forms carry it escaped, at most three times as long, inside the size of a form (maxBody).
const maxReturn = maxAuthorizeQuery

// WithPagesPrefix sets the path the pages of the application are under, "/app" by default: a login begun by a page returns there and nowhere else. It is
// the prefix given to ui.WithPrefix (the PagesPrefix of the [z0.Plugin] that serves the pages).
func WithPagesPrefix(prefix string) Option { return func(o *options) { o.prefix = prefix } }

// WithPagesClient names the client, by its client_id, that a person comes through who signs in at the application's own pages: its sign-up mode says whether
// a visitor may make an account there. While it is open, the sign-in page has "Create an account"; while it is not, or with no such client, or without this
// option, there is no page to sign up at (404). Give it the client that [Identity.MailText] is given. A sign-in for an authorization request goes by the
// client of that request.
func WithPagesClient(clientID string) Option {
	return func(o *options) { o.pagesClient, o.ownClient = clientID, false }
}

// Session is the session of the application's pages, for the plugin that serves them (ui.WithSession; [z0.Plugin.Session]): the cookie of a sign-in at the
// module's login page, the verifier that admits it, and that page. It needs Config.Issuer, which turns the login pages on: without it the application
// does not start, since /login is no route of it. Calling it opens the login to the pages (GET /login?return=); an application that never calls it has
// a login for authorization requests only.
//
// The verifier admits the cookie of a live browser session and no other token of the module: not an access token, a refresh token or a key. Its
// Principal is the person, with no scope and none checked (the tables alone judge a person's own login), for Config.Resource, and the claims
// "token_kind" ("session"), "token_id" (the id of the row), "sid", "auth_time" (Unix seconds), "amr", "email", and "name" when the application's User has
// a field of that name. A session last used a minute ago or more is admitted only after the table of session allows it now, with the methods and the
// age of its login: a table that refuses it cuts it within a minute, and nothing is ended by that. A question or a write that fails is an error,
// answered 503: never an admission, and never "not signed in".
//
// Law: PageLogin.page_call_needs_live
func (m *Identity) Session() z0.Session {
	m.paged.Store(true)
	return z0.Session{Cookie: cookieSession, Verify: m.verifySession, Login: loginPath}
}

// verifySession is the [z0.Verifier] of [Identity.Session]. The four outcomes of the question of a session last used a minute ago or more are told apart:
// allowed is admitted; refused, or decided by no row, is not signed in; a failure of the question or of the write is that failure; a write that finds
// the session dead is not signed in.
//
// Law: PageLogin.ask_told_apart
// The control, a failure taken for a yes: PageLogin.failed_ask_let_through_opens.
func (m *Identity) verifySession(ctx context.Context, token string) (z0.Principal, error) {
	if !shaped(token, prefixBrowser) { //mutant:equivalent drop-cond any other token is no row of kind browser (browserSQL): this only saves the query
		return z0.Principal{}, invalidToken()
	}
	bs, stale, live, err := m.readBrowser(ctx, z0.DigestOf(token))
	switch {
	case err != nil:
		return z0.Principal{}, err
	case !live || bs.kind != z0.KindPerson:
		return z0.Principal{}, invalidToken()
	}
	if stale {
		// Law: PageLogin.page_call_was_asked
		switch used, e := m.useBrowser(ctx, bs); {
		case errors.Is(e, errSessionRefused):
			return z0.Principal{}, invalidToken()
		case e != nil:
			return z0.Principal{}, e
		case !used:
			return z0.Principal{}, invalidToken()
		}
	}
	claims := map[string]any{"token_kind": tokenKindSession, "token_id": bs.id, "sid": bs.session, "auth_time": bs.authTime.Unix(), "amr": bs.amr, "email": bs.email}
	if bs.name != "" {
		claims["name"] = bs.name
	}
	return z0.Principal{Actor: bs.actor, Kind: bs.kind, Audience: []string{m.cfg.Resource}, Claims: claims}, nil
}

// returnOK says a browser may be sent to the address to after a login: it is a path of this site under prefix, the one core gives to the pages. The TEXT is
// judged, never the path of a parsed address (//evil.example/app parses to the path /app of another host): every byte is printable ASCII with no
// backslash, the query included, and the part before the first ? or # is, percent-decoded, clean and under the prefix as core reads both.
//
// Law: PageLogin.return_lands_under_prefix
// The control, the path of a parsed address: PageLogin.parsed_path_rule_leaves.
func returnOK(prefix, to string) bool {
	if len(to) > maxReturn || !strings.HasPrefix(to, "/") || strings.ContainsFunc(to, func(r rune) bool { return r < 0x21 || r > 0x7e || r == '\\' }) {
		return false
	}
	if i := strings.IndexAny(to, "?#"); i >= 0 {
		to = to[:i]
	}
	p, err := url.PathUnescape(to)
	clean := path.Clean(p)
	return err == nil && (p == prefix || strings.HasPrefix(p, prefix+"/")) && (p == clean || p == clean+"/")
}

// land is where a login that was given the return address to sends the browser: to when it is right ([returnOK]) under the prefix of the application's
// pages or under the module's own page of the account, else the first page of the application. Every redirect to a return calls it on the value it
// sends, whatever judged that value before.
//
// Law: PageLogin.used_return_judged
func (m *Identity) land(to string) string {
	if returnOK(m.opt.prefix, to) || returnOK(accountPath, to) {
		return to
	}
	return (&url.URL{Path: m.opt.prefix}).EscapedPath()
}

// isReturn says the field request of a form holds a return address and not the id of an authorization request, which has no slash (base64url).
func (m *Identity) isReturn(request string) bool {
	return m.paged.Load() && strings.HasPrefix(request, "/")
}

// loginReturningTo is the address of the login that returns to the address to.
func loginReturningTo(to string) string { return loginPath + "?return=" + url.QueryEscape(to) }

// pageLogin is GET /login?return=: the login form, always, a live session too, so that a session the rows refuse meets no loop and a person who must sign
// in again can. acr is what the page asks of the login (acr_values, RFC 9470), read for one thing: a person signed in here with no second factor, whose
// page asks for one, is told so and offered to set one up, or told to sign in again first when the login is too old for that ([Identity.beginEnrol]);
// nothing is forced, and nothing is written.
func (m *Identity) pageLogin(w http.ResponseWriter, r *http.Request, to, acr string) {
	p := Page{Name: "login", Status: http.StatusOK, Request: to}
	p.welcome(r)
	if slices.Contains(strings.Fields(acr), acrMFA) {
		bs, live, err := m.browser(r)
		if err == nil && live {
			err = m.pool.QueryRow(r.Context(), `SELECT NOT identity.factor_on($4), NOT (`+freshBrowser+`)`, bs.digest, m.idle(r.Context()), reauthWindow.Seconds(), bs.actor).Scan(&p.NoFactor, &p.OldLogin) // #nosec G202 -- constants only
			p.OldLogin = p.OldLogin && p.NoFactor
		}
		if err != nil {
			m.busyPage(w, err)
			return
		}
	}
	p.CSRF = csrf(w, r)
	m.page(w, r, p)
}

// beginEnrol is POST /mfa/enrol with no challenge, the button of [Identity.pageLogin]: a person signed in here, with no factor on, sets up a second one. It
// makes the challenge of an enrolment and shows its page, whose first right code turns the factor on and replaces the session by one of two factors
// ([Identity.enrolSubmit]), as a forced enrolment does. A login older than reauthWindow is no ground for it: the person signs in again first. The button
// of the account page is the same one: that person asked for a factor and for nothing else, so the login they are sent to says that, and leads back.
//
// One Do as the module's handler for the person (SERIALIZABLE): the session, its age, the factor and the address are read in the transaction that writes
// the challenge, and the rows judge the action enrol_authenticator there, as they judge the API's. Anomaly ruled out: a challenge made beside a cut or a
// factor turned on meanwhile. Admitted: one written just after a sign-out it did not see (READ COMMITTED); it is dead at its first read (liveEnrol).
func (m *Identity) beginEnrol(w http.ResponseWriter, r *http.Request, to string) {
	back := loginReturningTo(to) + "&acr_values=" + url.QueryEscape(acrMFA) // the login says why the person is there
	if returnOK(accountPath, to) {
		back = loginReturningTo(to) + "&notice=enrol"
	}
	bs, live, err := m.browser(r)
	switch {
	case err != nil:
		m.busyPage(w, err)
		return
	case !live:
		redirectSeeOther(w, back)
		return
	}
	ctx, ttl := r.Context(), m.acct.loginTTL.Get(r.Context())
	switch ok, retry, _, err := m.thr.attempt(ctx, "mfa-enrol", bs.actor, m.addr(r), true); { // the one count of the API's enrol_authenticator
	case err != nil:
		m.busyPage(w, err)
		return
	case !ok:
		w.Header().Set("Retry-After", retryAfter(retry))
		m.errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
		return
	}
	var challenge string
	var again bool
	err = z0.Do(ctx, z0.AsHandlerFor(m.self, m.who(bs)), func(dtx z0.Tx) error {
		challenge, again = "", false
		tx, idle := platform.SQL(dtx), m.idle(ctx)
		if e := lockUser(ctx, tx, bs.actor); e != nil {
			return e
		}
		now, ok, e := browserLive(ctx, tx, bs.digest, idle)
		if e != nil {
			return e
		}
		var fresh, on bool
		if e = tx.QueryRow(ctx, freshBrowser, bs.digest, idle, reauthWindow.Seconds()).Scan(&fresh); e == nil {
			e = tx.QueryRow(ctx, factorOnSQL, bs.actor).Scan(&on)
		}
		if again = !ok || !fresh || on; e != nil || again {
			return e
		}
		if e = unverified(ctx, tx, bs.actor); e != nil {
			return e
		}
		if e = actUser(dtx, bs.actor, userActionEnrolAuthenticator, nil); e != nil {
			return e
		}
		challenge, e = enrolRow(ctx, tx, bs.actor, now.amr, now.session, ttl)
		return e
	})
	switch {
	case errors.Is(err, errUnverified):
		m.errorPage(w, http.StatusForbidden, unverifiedDetail)
	case errors.Is(err, z0.ErrForbidden), errors.Is(err, z0.ErrNotFound):
		m.errorPage(w, http.StatusForbidden, "the rules of this application do not let you set up a second factor")
	case errors.Is(err, errCannotAct):
		redirectSeeOther(w, back)
	case err != nil:
		m.busyPage(w, err)
	case again: // an old login, an ended one, or a factor that is on by now: the login is the way on for each
		redirectSeeOther(w, back)
	default:
		m.enrolPage(w, r, to, challenge, http.StatusOK, false)
	}
}

// checkPagesPrefix refuses a prefix core would refuse for the pages.
func checkPagesPrefix(p string) error {
	if !strings.HasPrefix(p, "/") || p == "/" || path.Clean(p) != p || strings.ContainsAny(p, "?#%\\") {
		return errors.New("identity: WithPagesPrefix: the prefix is a clean path with no ?, #, % or backslash, that starts with / and is not /, such as " + defaultPagesPrefix)
	}
	return nil
}

// readBrowser reads the browser session of a digest: live, and whether its last use is a minute old (stale: the next use asks the rows of session and is
// written, [Identity.useBrowser]).
// Law: IdentityPredicates.browser_sites_agree
func (m *Identity) readBrowser(ctx context.Context, digest string) (bs bsession, stale, live bool, err error) {
	if m.pool == nil {
		return bs, false, false, errNotOpen
	}
	// Law: IdentityPredicates.idle_raise_revives
	return scanBrowser(m.pool.QueryRow(ctx, browserSQL, digest, m.idle(ctx)), digest)
}

// useBrowser writes the use of the browser session bs, after the table of session allows it: the question of an issue, with the session's own methods and
// login time and no client, so a table that refuses it now stops the session from being used, though it ends nothing. The error is the
// refusal (errSessionRefused) or a failure of the question or of the write; used is false for a session that is dead at the write.
//
// Two transactions: the question in a REPEATABLE READ READ ONLY one (it decides what a read shows; [allowedIn]), then the write (touchSQL) at READ
// COMMITTED. Anomaly ruled out at the write: a use that revives a session an end has just ended (touchSQL waits for the row and checks it again at its
// latest version). Anomaly admitted, and bounded: a table that takes the allowance away between the two is met at the next question, within a minute.
//
// Law: PageLogin.table_cuts_page_session
// The control, a use that asks nothing: PageLogin.touch_unasked_outlives.
func (m *Identity) useBrowser(ctx context.Context, bs bsession) (used bool, err error) {
	if err = m.serializable(ctx, true, func(tx pgx.Tx) error {
		return m.askSession(ctx, tx, sessionAsk{actor: bs.actor, user: bs.actor, kind: bs.kind, amr: bs.amr, authTime: &bs.authTime})
	}); err != nil {
		return false, err
	}
	err = m.readCommitted(ctx, func(tx pgx.Tx) error {
		tag, e := tx.Exec(ctx, touchSQL, bs.digest, m.idle(ctx))
		used = tag.RowsAffected() == 1
		return e
	})
	return used, err
}
