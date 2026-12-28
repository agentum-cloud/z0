// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// Logout: the sign-out of the pages (POST /logout) and OpenID Connect RP-Initiated Logout 1.0 (GET and POST /end_session). Both end the BROWSER
// session of the request and nothing else: no token of a client is revoked, because a client holds a refresh token only with offline_access,
// which Back-Channel Logout 2.7 says a logout keeps. The end of the session's record tells each client listed in it that has a
// backchannel_logout_uri (identity.session_ended, backchannel.go).
const endSessionPath = "/end_session"

// logoutParams are the members of a logout request this module reads (logout_hint and ui_locales are accepted and ignored).
var logoutParams = []string{"id_token_hint", "client_id", "post_logout_redirect_uri", "state"}

// logoutReq is a logout request once it is checked.
type logoutReq struct {
	sub     string // the subject of the hint; empty without one
	sid     string // the sid of the hint
	to      string // the registered address the request asks for, state included
	trusted bool   // the client of to is the operator's own or trusted
}

// of says the hint names this very session: its user and its session record (the sid of its ID tokens).
func (l logoutReq) of(bs bsession) bool {
	return l.sub == bs.actor && l.sid != "" && l.sid == bs.session
}

// dest is where the logout of this request may send the browser, empty for the module's own page: THE rule of every redirect of a logout.
// The operator's own or trusted client is followed. Anybody may register another client and hold an ID token of it, so it is followed only
// when the user signed in here is the one the hint names: the issuer is not an open redirector (RFC 9700 4.11.2), neither for a visitor
// who is nobody nor for a user a stranger sends the link to.
func (l logoutReq) dest(bs bsession, live bool) string {
	if l.trusted || live && l.sub == bs.actor {
		return l.to
	}
	return ""
}

// readLogout checks a logout request. On ok false it has answered: an error of the request is a page, never a redirect, and nothing was ended
// (RP-Initiated Logout 4). post_logout_redirect_uri without an id_token_hint is not an error and is not followed (section 3).
func (m *Identity) readLogout(w http.ResponseWriter, r *http.Request, q url.Values) (l logoutReq, ok bool) {
	fail := func(what string) (logoutReq, bool) {
		m.errorPage(w, http.StatusBadRequest, "the application's logout request is not valid: "+what)
		return logoutReq{}, false
	}
	for _, p := range logoutParams {
		if len(q[p]) > 1 {
			return fail(p + " is sent more than once")
		}
	}
	token := q.Get("id_token_hint")
	if token == "" {
		return l, true
	}
	keys, err := m.Keys(r.Context())
	if err != nil {
		m.busyPage(w, err)
		return l, false
	}
	set, err := jose.NewSet(keys...)
	if err != nil {
		m.busyPage(w, err)
		return l, false
	}
	h, valid := parseHint(set, token, m.cfg.Issuer, m.algs())
	if !valid || len(h.aud) != 1 {
		return fail("id_token_hint is not an ID token of this server")
	}
	if id := q.Get("client_id"); id != "" && id != h.aud[0] {
		return fail("client_id is not the client of id_token_hint")
	}
	l.sub, l.sid = h.sub, h.sid
	to := q.Get("post_logout_redirect_uri")
	if to == "" {
		return l, true
	}
	if err := m.refreshClient(r.Context(), r, h.aud[0]); err != nil {
		if isTransient(err) {
			m.errorPage(w, http.StatusServiceUnavailable, "the client's description could not be read now: try again later")
			return l, false
		}
		if fe := (*fetchError)(nil); !errors.As(err, &fe) { // not the document's own failure: the database's, or rows that kept it from being stored
			m.busyPage(w, err) // logged; the page says only to try again
			return l, false
		}
		return fail("the client is unknown")
	}
	c, found, err := m.client(r.Context(), m.pool, h.aud[0])
	if err != nil {
		m.busyPage(w, err)
		return l, false
	}
	if !found || !slices.Contains(c.postLogout, to) { // exact match, no port or query leeway
		return fail("post_logout_redirect_uri is not one the client registered")
	}
	l.to, l.trusted = to, c.source == sourceStatic || c.trusted
	if state := q.Get("state"); state != "" {
		sep := "?"
		if strings.Contains(to, "?") {
			sep = "&"
		}
		l.to += sep + url.Values{"state": {state}}.Encode()
	}
	return l, true
}

// endSessionGet is GET /end_session. A live session is ended at once only when the hint names it; otherwise the user is asked first.
func (m *Identity) endSessionGet(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > maxAuthorizeQuery {
		m.errorPage(w, http.StatusBadRequest, "the application's logout request is not valid")
		return
	}
	l, ok := m.readLogout(w, r, q)
	if !ok {
		return
	}
	bs, live, err := m.browser(r)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	if live && !l.of(bs) {
		fields := map[string]string{}
		for _, p := range logoutParams {
			if v := q.Get(p); v != "" {
				fields[p] = v
			}
		}
		host := ""
		if to := l.dest(bs, live); to != "" {
			host = redirectHost(to)
		}
		m.render(w, http.StatusOK, "logout", map[string]any{"CSRF": csrf(w, r), "Fields": fields, "RedirectHost": host})
		return
	}
	m.signOut(w, r, l)
}

// endSessionPost is POST /end_session: the same request as a form. Of a page of the application itself (ownPage: the menu of z0 UI) the press is the
// answer, and the session ends at once. A relying party posts it from its own site, and the browser then holds the SameSite=Lax session cookie back, so any
// other is sent on as the GET, which carries the cookie and asks: such a one changes nothing itself, and its cookie is not read (a sibling host's has it).
func (m *Identity) endSessionPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || len(r.PostForm.Encode()) > maxAuthorizeQuery {
		m.errorPage(w, http.StatusBadRequest, "the application's logout request is not valid")
		return
	}
	if m.ownPage(r) {
		if l, ok := m.readLogout(w, r, r.PostForm); ok {
			m.signOut(w, r, l)
		}
		return
	}
	w.Header().Set("Location", endSessionPath+"?"+r.PostForm.Encode())
	w.WriteHeader(http.StatusSeeOther)
}

// ownPage says that a page of this very application surely sent the POST r, for the browser says so: Sec-Fetch-Site is same-origin, or, of a browser that
// does not send it, Origin is the address of the application (its Issuer: behind a proxy r.Host may be another). Every line of the two that is there has to
// say it. http.CrossOriginProtection asks another question, whether the request may be let through, and lets one with neither pass.
func (m *Identity) ownPage(r *http.Request) bool {
	site, origin := r.Header.Values("Sec-Fetch-Site"), r.Header.Values("Origin")
	return len(site)+len(origin) > 0 &&
		(len(site) == 0 || slices.Equal(site, []string{"same-origin"})) &&
		(len(origin) == 0 || slices.Equal(origin, []string{webOrigin(m.cfg.Issuer)}))
}

// logout is POST /logout: the sign-out button of the consent page, and the answer to the question of /end_session (its form carries the
// logout request again, which is checked again).
func (m *Identity) logout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !csrfOK(r) {
		m.errorPage(w, http.StatusBadRequest, "the form is not valid: go back and try again")
		return
	}
	if d := r.PostForm.Get("decision"); d != "" && d != "yes" {
		m.render(w, http.StatusOK, "stayed", nil)
		return
	}
	l, ok := m.readLogout(w, r, r.PostForm)
	if !ok {
		return
	}
	m.signOut(w, r, l)
}

// signOut ends the browser session of the cookie, if there is one, and answers: a redirect to l.dest, judged against the session as it is
// before it ends, or the module's page. Signing out twice is no error.
//
// The end is one statement at READ COMMITTED (endBrowserSQL by the cookie's digest): an end only ends, so it needs no serial place against an
// issue (SessionAsk.rc_ends_keep_cut, the READ COMMITTED form). Racing another end of the session (end_sessions, a reset, a reuse) it waits on the token row, reads it
// again at its latest version, finds it ended and writes nothing, or ends it first and the other one runs again; identity.session_settle's
// record UPDATE keeps deleted_at IS NULL too, so no record is ended twice. A deadlock with a writer that locks the record first is run again.
// Law: SessionAsk.rc_ends_keep_cut
func (m *Identity) signOut(w http.ResponseWriter, r *http.Request, l logoutReq) {
	bs, live, err := m.browser(r)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	to := l.dest(bs, live)
	if ck, err := r.Cookie(cookieSession); err == nil {
		if shaped(ck.Value, prefixBrowser) {
			if err := m.readCommitted(r.Context(), func(tx pgx.Tx) error {
				_, e := tx.Exec(r.Context(), endBrowserSQL, z0.DigestOf(ck.Value))
				return e
			}); err != nil {
				m.busyPage(w, err)
				return
			}
		}
		http.SetCookie(w, sessionCookie("", -1))
	}
	if to != "" {
		w.Header().Set("Location", to)
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	m.render(w, http.StatusOK, "signedout", nil)
}
