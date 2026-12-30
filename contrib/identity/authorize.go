// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/idna"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

const (
	prefixCode = "z0cd_"
	// maxAuthorizeQuery is the most /authorize reads of a request (4 KiB: a login, a state, a nonce and a challenge fit many times over), and
	// maxOpaque the most of a state or a nonce. Beyond them the answer is an error page or invalid_request, and nothing is stored.
	maxAuthorizeQuery = 4096
	maxOpaque         = 512
)

var (
	errRequestGone = errors.New("identity: the authorization request is gone")
	errNoGrant     = errors.New("identity: the user has not consented to this")
	errReauth      = errors.New("identity: the request needs a newer login or another user")
)

// areq is an authorization request as /authorize stored it.
type areq struct {
	client, redirect        string
	scopes, audience        []string
	challenge, state, nonce string
	none, reconsent         bool       // prompt=none, prompt=consent
	notBefore               *time.Time // a login older than this is not used (prompt=login, max_age)
	maxAge                  *int64     // max_age in seconds, judged again when the code is issued (never 0: that is prompt=login)
	hintSub                 string     // the subject an id_token_hint names
	mfa                     bool       // acr_values asks a multi-factor login (acrMFA)
	unknownACR              bool       // acr_values asks only values this server never meets (openidReq.unknownACR)
	reqErr                  string     // the error of a request stored with it (requestError, nobody signed in): it is answered after the login, never a code
}

// validB64 says s is n base64url characters, as a SHA-256 or a random id is.
func validB64(s string, n int) bool {
	_, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(s) == n
}

// answerAddress is the redirect address with the parameters added and iss (RFC 9207) always. The registered query is kept as it was written
// (RFC 6749 3.1.2: its order, its encoding, a parameter with no value) and the parameters follow it.
func (m *Identity) answerAddress(redirect string, params url.Values) (string, error) {
	u, err := url.Parse(redirect)
	if err != nil {
		return "", err
	}
	p := url.Values{"iss": {m.cfg.Issuer}}
	for k, v := range params {
		p[k] = v
	}
	if u.RawQuery != "" {
		u.RawQuery += "&"
	}
	u.RawQuery += p.Encode()
	return u.String(), nil
}

// redirectWith answers 303 to the redirect address with the parameters added.
func (m *Identity) redirectWith(w http.ResponseWriter, redirect string, params url.Values) {
	loc, err := m.answerAddress(redirect, params)
	if err != nil {
		m.errorPage(w, http.StatusBadRequest, "the client's redirect address is not valid")
		return
	}
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusSeeOther) // never 307 (it would send the POST body, the password, on): RFC 9700 4.12
}

// authorize is GET /authorize: the request of a client for a code (RFC 6749 3.1, PKCE RFC 7636, resource indicators RFC 8707). What fails
// before the client and its redirect address are known good is shown to the user and never redirected.
func (m *Identity) authorize(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.RawQuery) > maxAuthorizeQuery { // every stored parameter is inside this: a request is a row of at most this size
		m.errorPage(w, http.StatusRequestURITooLong, "the request is too long")
		return
	}
	q := r.URL.Query()
	for k, v := range q { // RFC 6749 3.1: a parameter with an empty value is treated as omitted
		q[k] = slices.DeleteFunc(v, func(s string) bool { return s == "" })
	}
	for _, k := range []string{"client_id", "redirect_uri"} {
		if len(q[k]) != 1 {
			m.errorPage(w, http.StatusBadRequest, "the request names no client or no redirect address, or names one twice")
			return
		}
	}
	c, ok := m.requestClient(w, r, q)
	if !ok {
		return
	}
	bs, live, err := m.browser(r)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	// The throttle comes before every error of the request too: requestError stores the request of a visitor at a static or trusted client.
	ok, retry, _, err := m.thr.passIDs(r.Context(), keyed{keyOf("authorize", m.addr(r)), rule{int(m.prov.rate.Get(r.Context())), m.thrSet.window.Get(r.Context())}})
	switch {
	case err != nil:
		m.busyPage(w, err)
		return
	case !ok:
		w.Header().Set("Retry-After", retryAfter(retry))
		m.errorPage(w, http.StatusTooManyRequests, "too many requests: try again later")
		return
	}
	ru, state := q.Get("redirect_uri"), q.Get("state")
	// An error of the request goes back to the client only when requestError says so (a client the operator made or trusts, after a login);
	// otherwise it is a PAGE for the user: the issuer never sends an error to an address a registrant chose (RFC 9700 4.11.2).
	fail := func(code, desc string) { m.requestError(w, r, c, live, q, code, desc) }
	for _, k := range []string{"response_type", "scope", "state", "code_challenge", "code_challenge_method", "nonce", "resource"} {
		if len(q[k]) > 1 && k != "resource" {
			fail("invalid_request", k+" is sent twice")
			return
		}
	}
	chal := q.Get("code_challenge")
	switch {
	case q.Get("request_uri") != "": // OpenID Connect Core 6.2: never fetched
		fail("request_uri_not_supported", "")
		return
	case q.Get("request") != "":
		fail("request_not_supported", "")
		return
	case q.Get("response_type") == "": // RFC 6749 4.1.2.1: a missing parameter is invalid_request
		fail("invalid_request", "response_type is missing")
		return
	case q.Get("response_type") != "code":
		fail("unsupported_response_type", "")
		return
	case len(q.Get("state")) > maxOpaque || len(q.Get("nonce")) > maxOpaque:
		fail("invalid_request", "state and nonce are at most 512 bytes")
		return
	case chal == "" && (c.pkce || c.method == authNone), chal != "" && (q.Get("code_challenge_method") != "S256" || !validB64(chal, 43)): // plain is refused for every client
		fail("invalid_request", "PKCE with code_challenge_method S256 is required")
		return
	case len(q["resource"]) > 1:
		fail("invalid_target", "the resource is not one of this server")
		return
	}
	if len(q["resource"]) == 1 {
		q.Set("resource", normalResource(q.Get("resource")))
		known, err := m.issuable(r.Context(), m.pool, q.Get("resource"))
		switch {
		case err != nil:
			m.busyPage(w, err)
			return
		case !known:
			fail("invalid_target", "the resource is not one of this server")
			return
		}
	}
	aud := []string{m.cfg.Resource} // no resource: the API of this server (the account routes refuse a client's token whatever it names)
	if res := q.Get("resource"); res != "" {
		aud = []string{res}
	}
	scopes := m.grantable(c, strings.Fields(q.Get("scope")))
	if len(scopes) == 0 {
		fail("invalid_scope", "")
		return
	}
	o, ok := m.openIDParams(w, r, q, c, live)
	if !ok {
		return
	}
	id, err := m.storeRequest(r.Context(), areq{client: c.id, redirect: ru, scopes: scopes, audience: aud, challenge: chal, state: state, nonce: q.Get("nonce"),
		none: o.none, reconsent: o.consent, maxAge: o.maxAge, hintSub: o.hintSub, mfa: o.mfa, unknownACR: o.unknownACR}, o.window)
	switch {
	case err != nil:
		m.busyPage(w, err)
	case !live:
		redirectTo(w, loginPath, id)
	default:
		m.proceed(w, r, id, bs, func() { redirectTo(w, consentPath, id) })
	}
}

// requestClient is the client of an authorization request with a redirect address it registered: a client identifier URL is read first (the
// document, from the cache or the network). It answers itself, with a page and never a redirect, and returns false when it cannot.
func (m *Identity) requestClient(w http.ResponseWriter, r *http.Request, q url.Values) (c client, ok bool) {
	if err := m.refreshClient(r.Context(), r, q.Get("client_id")); err != nil {
		switch {
		case isTransient(err):
			m.errorPage(w, http.StatusServiceUnavailable, "the client's description could not be read now: try again later")
		case errors.As(err, new(*fetchError)):
			m.errorPage(w, http.StatusBadRequest, "the client is unknown or its description is not valid")
		default:
			m.busyPage(w, err)
		}
		return c, false
	}
	c, found, err := m.client(r.Context(), m.pool, q.Get("client_id"))
	switch {
	case err != nil:
		m.busyPage(w, err)
		return c, false
	case !found || !redirectMatch(c.redirects, q.Get("redirect_uri")): // exact string match; only a loopback address may differ by its port (RFC 8252 7.3)
		m.errorPage(w, http.StatusBadRequest, "the client is unknown or the redirect address is not one it registered")
		return c, false
	}
	return c, true
}

// grantable is what the client may carry out of what it asked: the scopes it asked for that it is allowed (all it is allowed when it asked
// for none).
func (m *Identity) grantable(c client, asked []string) []string {
	if len(asked) == 0 {
		asked = c.scopes
	}
	return slices.Compact(slices.Sorted(slices.Values(m.keptScopes(c, asked))))
}

// keptScopes is what of scopes a grant or a token of the client may carry: the ones the client is allowed and the application declares. The one
// rule of every place that narrows scopes: the request, the consent, the code, the redemption and the refresh.
func (m *Identity) keptScopes(c client, scopes []string) []string {
	declared := m.declaredScopes()
	return slices.DeleteFunc(slices.Clone(scopes), func(s string) bool {
		return !slices.Contains(c.scopes, s) || !slices.Contains(declared, s)
	})
}

func redirectTo(w http.ResponseWriter, path, id string) {
	w.Header().Set("Location", path+"?request="+url.QueryEscape(id))
	w.WriteHeader(http.StatusSeeOther)
}

func (m *Identity) busyPage(w http.ResponseWriter, err error) {
	slog.Error("identity: the provider could not decide", "error", err)
	w.Header().Set("Retry-After", "5") // a database that could not answer: no setting knows when it will, so a short fixed wait
	m.errorPage(w, http.StatusServiceUnavailable, "try again later")
}

// storeRequest keeps the request. window, when not nil, is the age in seconds past which a login does not answer it (not_before is now minus it).
// A blind INSERT of a fresh digest at READ COMMITTED: it reads nothing, so there is no read-then-write anomaly to rule out (the request was checked
// before, and issueCode reads the client and the redirect address again in its own transaction). No SERIALIZABLE transaction reads auth_request
// but by its digest or by the prune's expires_at <= now(), which a fresh row never matches (TestAuthRequestIsReadByDigestOrByThePruneOnly).
func (m *Identity) storeRequest(ctx context.Context, a areq, window *float64) (id string, err error) {
	id = randomID(32)
	err = m.readCommitted(ctx, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `INSERT INTO auth_request (digest, client_id, redirect_uri, scopes, audience, code_challenge, state, nonce, expires_at,
				prompt_none, reconsent, not_before, max_age, hint_sub, acr_mfa, acr_unknown, request_error)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''), now() + $9::float8 * interval '1 second',
				$10, $11, CASE WHEN $12::float8 IS NULL THEN NULL ELSE now() - $12::float8 * interval '1 second' END, $13, NULLIF($14, ''), $15, $16, NULLIF($17, ''))`,
			z0.DigestOf(id), a.client, a.redirect, list(a.scopes), list(a.audience), a.challenge, a.state, a.nonce, m.prov.request.Get(ctx).Seconds(), a.none, a.reconsent, window, a.maxAge, a.hintSub, a.mfa,
			a.unknownACR, a.reqErr)
		return e
	})
	return id, err
}

// reqCols are the columns of a request and dest the places they are read into, for the two statements that read one.
const reqCols = `client_id, redirect_uri, string_to_array(scopes, ' '), string_to_array(audience, ' '), coalesce(code_challenge, ''), coalesce(state, ''), coalesce(nonce, ''), prompt_none, reconsent, not_before, max_age, coalesce(hint_sub, ''), acr_mfa, acr_unknown, coalesce(request_error, '')`

func (a *areq) dest() []any {
	return []any{&a.client, &a.redirect, &a.scopes, &a.audience, &a.challenge, &a.state, &a.nonce, &a.none, &a.reconsent, &a.notBefore, &a.maxAge, &a.hintSub, &a.mfa,
		&a.unknownACR, &a.reqErr}
}

// peekRequest reads a live request without consuming it.
func (m *Identity) peekRequest(ctx context.Context, id string) (a areq, found bool, err error) {
	if !validB64(id, 43) {
		return a, false, nil
	}
	err = m.pool.QueryRow(ctx, `SELECT `+reqCols+` FROM auth_request WHERE digest = $1 AND consumed_at IS NULL AND expires_at > now()`, z0.DigestOf(id)).Scan(a.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// grantStale is the condition on oauth_grants that a grant was last written (created or widened: updated_at) at or before the user's last credential
// change or factor reset (cutK), or at or before the mark of its client (identity.client_mark: its addresses or scopes, in its document or its record, changed), or that its user is
// disabled: such a grant is dead for every reader, which reads the marks in SQL in its own transaction. Every cut deletes the user's grants in its own
// transaction and a consent at or below the cut is refused, so the first branch is the readers' backstop; the client's mark is raised first and its
// grants are ended after it, a chunk at a time, so the second is what holds them dead meanwhile; a disable deletes nothing, so a disable refuses every
// grant while it lasts and an enable gives it back. updated_at is written by a consent alone: the Hook of oauth_grant refuses every write but the
// handler's create and widen, and every member is Immutable.
// Law: ClientMark.marked_needs_new_consent
// The control, a reader that does not read the mark: ClientMark.unread_mark_keeps_code.
const grantStale = `(oauth_grants.updated_at <= identity.cut('K', oauth_grants.actor_id) OR oauth_grants.updated_at <= identity.client_mark(oauth_grants.client_id)
	OR NOT identity.can_act(oauth_grants.actor_id))`

// consentAtMark says the instant of a consent ($1) is at or below the mark of its client ($2): the consent is refused (errAtMark).
const consentAtMark = `SELECT $1::timestamptz <= identity.client_mark($2)`

// shownMark is the mark of a client ($1) at the time of consent, "" for none.
const shownMark = `SELECT coalesce((SELECT (extract(epoch FROM m.consents_after) * 1000000)::bigint::text FROM identity.client_marks m WHERE m.client_id = $1), '')`

// errOtherMark refuses the yes to a page that was shown before the client changed: the person sees the page of the client as it is.
var errOtherMark = errors.New("identity: the client changed after the page of the consent was shown")

// errAtMark refuses a consent stamped at or below the mark of its client: the grant it wrote would be dead for every reader, and a grant the pass
// still has to end would be widened past the mark. Liveness only: the mark is at most the clock skew ahead of the database's now().
var errAtMark = fmt.Errorf("identity: the consent is at or below the mark of its client: %w", z0.ErrForbidden)

// covers says the live grant of the user for the client and the resource of the request (a grant is for one resource: a scope consented
// for another never counts) holds every scope of the request.
// kind is the kind a token would have now (the lower of the client's ceiling and the session's): a grant consented at a lower kind does not cover it.
func covers(ctx context.Context, q queryer, actor, client string, scopes, aud []string, kind z0.Kind) (bool, error) {
	g, found, err := liveGrant(ctx, q, actor, client, byAudience, strings.Join(aud, " "))
	if err != nil || !found {
		return false, err
	}
	return len(g.within(slices.Clone(scopes))) == len(scopes) && z0.NarrowKind(kind, z0.ParseKind(g.kind)) == kind, nil
}

// grantRow is a live grant as the provider reads it.
type grantRow struct{ id, scopes, audience, kind string }

// within is what of scopes the grant holds (it deletes in place).
func (g grantRow) within(scopes []string) []string {
	held := strings.Fields(g.scopes)
	return slices.DeleteFunc(scopes, func(s string) bool { return !slices.Contains(held, s) })
}

// What liveGrant finds a grant by: the resource it is for (a grant is for one), or its id (a token hangs on it).
const (
	byAudience = "audience = $3"
	byID       = "id = $3::uuid"
)

// liveGrant is the one read of the live grant of actor for client that by names (byAudience or byID, arg its value): not revoked, not deleted, not
// stale (grantStale). found is false when there is none. [Identity.grantTx] keeps its own SELECT: it refuses a consent at or below the cut first.
func liveGrant(ctx context.Context, q queryer, actor, client, by, arg string) (g grantRow, found bool, err error) {
	err = q.QueryRow(ctx, `SELECT id::text, scopes, audience, consent_kind FROM oauth_grants WHERE actor_id = $1 AND client_id = $2 AND `+by+` AND revoked_at IS NULL AND deleted_at IS NULL AND NOT `+grantStale,
		actor, client, arg).Scan(&g.id, &g.scopes, &g.audience, &g.kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, false, nil
	}
	return g, err == nil, err
}

// proceed goes on with a request for the user of a live browser session: a code when a grant covers it (a trusted client gets its grant
// here, with no page), otherwise ask is called, which sends the user to the consent page or shows it. A request stored with its error is
// answered first, before anything else is asked (answerStored).
//
// acr_values: under openid (the scopes the client may hold now, what a code would carry) it is voluntary: a password session of a user with a
// factor is offered the second step (OpenID Core 5.5.1.1 MAY), never for prompt=none, and every other session goes on as a request without
// acr_values, its code saying the acr reached. Without openid it is necessary (RFC 9470 5): values this server never meets are
// unmet_authentication_requirements, before the step and max_age; acrMFA is the step, or that error for a user with no factor.
// Law: Session.authorize_honours_acr
func (m *Identity) proceed(w http.ResponseWriter, r *http.Request, id string, bs bsession, ask func()) {
	ctx := r.Context()
	a, found, err := m.peekRequest(ctx, id)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	c, cfound, err2 := m.client(ctx, m.pool, a.client)
	switch {
	case err2 != nil:
		m.busyPage(w, err2)
		return
	case !found || !cfound || !redirectMatch(c.redirects, a.redirect):
		m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
		return
	case a.reqErr != "":
		m.answerStored(w, r, id, a, c)
		return
	}
	kept := m.keptScopes(c, a.scopes) // the scopes a code would carry: a client narrowed since the request is not asked again for what it lost
	oid := slices.Contains(kept, "openid")
	lax := a
	lax.mfa = false
	switch {
	case a.unknownACR && !oid:
		m.promptError(w, r, a, c, "unmet_authentication_requirements", true)
		return
	case a.mfa && acrOf(bs.amr) == "" && !lax.unfit(bs, kept) && !a.none && slices.Contains(bs.amr, amrPassword): // only the second factor is missing (a mail code never makes mfa)
		unmet := "unmet_authentication_requirements"
		// Law: Session.acr_voluntary_under_openid
		if oid {
			unmet = "" // voluntary: a user with no factor goes on below
		}
		// Law: Session.second_step_only_with_factor
		if m.stepUp(w, r, id, a, c, bs, unmet, false) {
			return
		}
	case a.unfit(bs, kept): // the login is older than max_age or prompt=login allows, not the user of the id_token_hint, or weak
		m.reask(w, r, id, a, c)
		return
	}
	// The rows of session judge a code made from a session that was made before them (RFC 6749 4.1.2.1: access_denied; ASVS 6.3.4). A refusal
	// that a second step lifts sends the user to it, one that nothing lifts is the end of the request; prompt=none cannot ask for the step.
	switch v, err := m.askCode(ctx, c, bs); {
	case err != nil:
		m.busyPage(w, err)
		return
	case v == issueStepUp && a.none:
		m.promptError(w, r, a, c, "interaction_required", true)
		return
	case v == issueStepUp:
		m.stepUp(w, r, id, a, c, bs, "access_denied", true) // a user with no factor is sent to enrol one
		return
	case v == issueDenied:
		m.promptError(w, r, a, c, "access_denied", true)
		return
	}
	if len(kept) == 0 && a.none { // nothing of what was asked is left to give, and no page may ask (OpenID Connect Core 3.1.2.6)
		m.promptError(w, r, a, c, "invalid_scope", true)
		return
	}
	ok, err := covers(ctx, m.pool, bs.actor, c.id, kept, a.audience, consentKind(c, bs.kind))
	if ok && !c.trusted && !identityProven(c, a.redirect) {
		ok = false // RFC 8252 8.6: a public client on a loopback or private-use address could be any program: it is asked every time
	}
	if a.reconsent {
		ok = false // prompt=consent: the page is shown again, a trusted client's included
	}
	if err == nil && !ok && c.trusted && !a.reconsent {
		m.grantAndFinish(w, r, id, bs, c, a, "", ask)
		return
	}
	switch {
	case errors.Is(err, errNotAllowed):
		m.errorPage(w, http.StatusForbidden, "this session is not allowed to give this consent")
	case err != nil:
		m.busyPage(w, err)
	case !ok && a.none:
		m.promptError(w, r, a, c, "consent_required", true)
	case !ok:
		ask()
	default:
		m.finish(w, r, id, bs, ask)
	}
}

// stepUp answers a request that asks a multi-factor login (RFC 9470 5) of a password session: the second-step page, whose answer makes a new
// session (mfaSubmit), or for a user with no factor the error none (unmet_authentication_requirements when acr_values asked) or, when the
// rows of session asked (enrol), the enrolment page, whose answer makes the session (enrolSubmit). For a user with no factor and none empty
// (acr_values under openid: voluntary) it answers nothing and returns false: the caller goes on. Every other case is answered, and true.
//
// The browser session is read first in the step's transaction (browserLive): a session that ended since the request read it (a logout, a cut, a
// timeout) makes no pending row and no enrolment, and is answered as a dead session is (the login page, or login_required for prompt=none); the
// user and the methods the step is made with are the live row's, and the step ends with that session (livePending, liveEnrol).
// Law: CredTx.consent_needs_live
func (m *Identity) stepUp(w http.ResponseWriter, r *http.Request, id string, a areq, c client, bs bsession, none string, enrol bool) (answered bool) {
	var challenge, enrolment string
	var stale, dead bool
	ttl := m.acct.loginTTL.Get(r.Context())
	err := m.serializable(r.Context(), false, func(tx pgx.Tx) (e error) {
		challenge, enrolment, stale, dead = "", "", false, false
		live, ok, e := browserLive(r.Context(), tx, bs.digest, m.idle(r.Context()))
		if e != nil || !ok {
			dead = e == nil
			return e
		}
		if challenge, e = m.pendingStep(r.Context(), tx, live.actor, live.amr, live.session, ttl); e != nil || challenge != "" || !enrol {
			return e
		}
		// Enrolling a factor is a credential change, as a new password is: it needs a live session whose login is of the last reauthWindow
		// (identity.login_fresh, read in this transaction), not an old session's say-so.
		var fresh bool
		if e = tx.QueryRow(r.Context(), freshBrowser, bs.digest, m.idle(r.Context()), reauthWindow.Seconds()).Scan(&fresh); e != nil || !fresh {
			stale = e == nil
			return e
		}
		enrolment, e = m.enrolStep(r.Context(), tx, live.actor, live.amr, live.session, errSessionRefused, ttl) // askCode said a factor lifts the refusal
		return e
	})
	switch {
	case errors.Is(err, errSessionRefused), errors.Is(err, errPasswordLogin): // the rows changed since askCode: nothing a factor lifts
		m.promptError(w, r, a, c, none, true)
	case errors.Is(err, errUnverified):
		m.errorPage(w, http.StatusForbidden, unverifiedDetail)
	case err != nil:
		m.busyPage(w, err)
	case stale, dead: // the person logs in again; that login, being fresh, enrols
		m.reask(w, r, id, a, c)
	case challenge != "":
		m.page(w, r, Page{Name: "mfa", Status: http.StatusOK, Request: id, Challenge: challenge, CSRF: csrf(w, r)})
	case enrolment != "":
		m.enrolPage(w, r, id, enrolment, http.StatusOK, false)
	case none == "":
		return false
	default:
		m.promptError(w, r, a, c, none, true)
	}
	return true
}

// reask answers a request the session cannot answer: the login page, and never a page for prompt=none, which gets login_required (promptError says
// where).
func (m *Identity) reask(w http.ResponseWriter, r *http.Request, id string, a areq, c client) {
	if a.none {
		m.promptError(w, r, a, c, "login_required", true)
		return
	}
	redirectTo(w, loginPath, id)
}

// finish makes the code and redirects to the client. A grant that vanished in between (a revoke) sends the user to ask again.
func (m *Identity) finish(w http.ResponseWriter, r *http.Request, id string, bs bsession, ask func()) {
	loc, err := m.issueCode(r.Context(), id, bs)
	m.finishAnswer(w, r, id, bs, ask, loc, err)
}

func (m *Identity) finishAnswer(w http.ResponseWriter, r *http.Request, id string, bs bsession, ask func(), loc string, err error) {
	switch {
	case errors.Is(err, errOtherMark):
		m.showConsent(w, r, id, bs)
	case errors.Is(err, errNotAllowed):
		m.errorPage(w, http.StatusForbidden, "this session is not allowed to give this consent")
	case errors.Is(err, errNoGrant):
		ask()
	case errors.Is(err, errReauth), errors.Is(err, errSessionRefused): // the request was not consumed: it is read again for the answer
		a, found, e := m.peekRequest(r.Context(), id)
		c, cfound := client{}, false
		if e == nil && found {
			c, cfound, e = m.client(r.Context(), m.pool, a.client)
		}
		switch {
		case e != nil:
			m.busyPage(w, e)
		case !found || !cfound || !redirectMatch(c.redirects, a.redirect):
			m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
		case errors.Is(err, errSessionRefused): // the rows changed since proceed asked
			m.promptError(w, r, a, c, "access_denied", true)
		default:
			m.reask(w, r, id, a, c)
		}
	case errors.Is(err, errRequestGone):
		m.errorPage(w, http.StatusBadRequest, "this request has already been used or has expired: start again from the application")
	case err != nil:
		m.busyPage(w, err)
	default:
		w.Header().Set("Location", loc)
		w.WriteHeader(http.StatusSeeOther) // never 307 (it would send the POST body, the password, on): RFC 9700 4.12
	}
}

// issueCode consumes the request and inserts the code in ONE transaction (a replay of the finished login finds the request consumed and gets
// no second code). It reads the client, the grant and the session again in that transaction, never what /authorize read.
func (m *Identity) issueCode(ctx context.Context, id string, bs bsession) (loc string, err error) {
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		var e error
		loc, e = m.issueIn(ctx, tx, id, bs)
		return e
	})
	return loc, err
}

// issueIn is also the final step of a consent transaction. A losing consume,
// expiry or refusal rolls the grant back along with the code.
func (m *Identity) issueIn(ctx context.Context, tx pgx.Tx, id string, bs bsession) (string, error) {
	tok, digest := newToken(prefixCode)
	fam := newUUID()
	var a areq
	// a request stored with its error is never a code: answerStored consumes it
	e := tx.QueryRow(ctx, `UPDATE auth_request SET consumed_at = now() WHERE digest = $1 AND consumed_at IS NULL AND expires_at > clock_timestamp() AND request_error IS NULL
			RETURNING `+reqCols, z0.DigestOf(id)).Scan(a.dest()...)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", errRequestGone
	}
	if e != nil {
		return "", e
	}
	idle := m.idle(ctx)
	fresh, live, e := browserLive(ctx, tx, bs.digest, idle)
	if e != nil {
		return "", e
	}
	if live {
		bs = fresh // what this transaction reads, not what the request read: a step-up that changes the row in between is seen
	}
	c, ok, e := m.client(ctx, tx, a.client)
	if e != nil {
		return "", e
	}
	if !live || !ok || !redirectMatch(c.redirects, a.redirect) {
		return "", errRequestGone
	}
	if a.unfit(bs, m.keptScopes(c, a.scopes)) { // rolls the consumption back: the user signs in again
		return "", errReauth
	}
	if a.maxAge != nil { // the login must be young enough NOW (identity.login_fresh, the database clock): a user may have sat on the consent page past max_age
		var young bool
		if e = tx.QueryRow(ctx, freshBrowser, bs.digest, idle, float64(*a.maxAge)).Scan(&young); e != nil {
			return "", e
		}
		if !young {
			return "", errReauth
		}
	}
	gr, found, e := liveGrant(ctx, tx, bs.actor, c.id, byAudience, strings.Join(a.audience, " "))
	if e != nil {
		return "", e
	}
	if !found {
		return "", errNoGrant // rolls the consumption back: the user may consent and go on
	}
	scopes := gr.within(m.keptScopes(c, a.scopes))
	aud := a.audience // the grant is the one of this resource
	kind := consentKind(c, bs.kind)
	if len(scopes) == 0 || len(aud) == 0 || z0.NarrowKind(kind, z0.ParseKind(gr.kind)) != kind { // a ceiling raised since the consent asks the question again
		return "", errNoGrant
	}
	if a.weak(bs, scopes) { // openid judged on what the code carries: a code that lost it is plain OAuth, and acr_values is necessary there
		return "", errReauth
	}
	// the rows of session, in this transaction, at its now(); a refusal rolls the consumption back
	if e = m.askSession(ctx, tx, browserAsk(c, bs, kind)); e != nil {
		return "", e
	}
	// can_act and the cut are a belt: browserLive above already refuses a disabled or cut user in this transaction, so no test reaches them alone;
	// the code names its grant ($11) and its client's row ($16, NULL for a client of a metadata document), read live in the statement, and
	// carries its browser session's record ($17: the sid of its ID token, which the redemption appends the client to)
	e = wrote(tx.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, grant_id,
				oauth_client_id, redirect_uri, code_challenge, nonce, created_at, sid)
			SELECT $1, 'code', $2, $3, $4, $5, $6, $7, now() + $8::float8 * interval '1 second', $9, $10, $11, $16, $12, NULLIF($13, ''), NULLIF($14, ''), $15, NULLIF($17, '')
			WHERE identity.can_login($3::uuid) AND $15::timestamptz > identity.cut('S', $3::uuid)
			  AND EXISTS (SELECT 1 FROM oauth_grants g WHERE g.id = $11::uuid AND g.revoked_at IS NULL AND g.deleted_at IS NULL)
			  AND ($16::uuid IS NULL OR EXISTS (SELECT 1 FROM oauth_clients c WHERE c.id = $16::uuid AND c.deleted_at IS NULL))`,
		digest, fam, bs.actor, list(scopes), list(aud), bs.authTime, list(bs.amr), m.prov.code.Get(ctx).Seconds(), string(kind), c.id, gr.id, a.redirect, a.challenge, a.nonce, z0.At(ctx), orNull(c.row), bs.session))
	if errors.Is(e, errCannotAct) {
		return "", errRequestGone // the user is disabled or gone: the consumption rolls back, nothing is issued
	}
	if e != nil {
		return "", e
	}
	p := url.Values{"code": {tok}}
	if a.state != "" {
		p.Set("state", a.state)
	}
	return m.answerAddress(a.redirect, p)
}

// Law: Review.change
// Both a trusted grant and a reviewed
// decision share the request's commit point. The answer leaves only after commit.
func (m *Identity) grantAndFinish(w http.ResponseWriter, r *http.Request, id string, bs bsession, c client, a areq, mark string, ask func()) {
	// Law: Review.decided
	decision := consentDecision{id: id, mark: mark}
	err := m.grantTx(r.Context(), bs, c, a.scopes, a.audience, &decision)
	m.finishAnswer(w, r, id, bs, ask, decision.location, err)
}

type consentDecision struct {
	id, mark, location string
}

// grantTx records the user's consent: the live grant of (user, client, resource) gains the scopes, or one is made (a grant is for ONE
// resource, as the request is: aud). A revoked grant is never reused: its row stays revoked and a new one is made. EVERY grant is written
// here: a trusted client skips the consent page, never the consent question.
//
// The write is ONE z0.Do by the handler for the person (z0.AsHandlerFor: their kind, narrowed to the client's ceiling; the claims of the session
// are dropped, only a verifier sets them): the engine creates the grant, or widens the scopes and the consent kind of the live one (the action
// widen). What the rows may know of the login is written into the record, by the handler and from the verified browser session: consent_amr (its
// methods, sorted, separated by spaces) and consent_auth_time, on the create and on every widen, so a row reads $new.consent_amr and
// $new.consent_auth_time (they are Immutable, so no request of the API sets them). Both are the handler's
// alone (z0.Handler.Only, grantOnly), so no request of the API makes them, and the row of oauth_grant that admits this write (for the handler
// identity, the person, their own grant) IS the consent question: asked by the write itself, on every run of the transaction, with the
// record it writes, so a question and a write never disagree. A row that refuses, or hides the live grant, is errNotAllowed and is logged:
// the consent fails and nothing is written.
//
// The consent reads, in its transaction, what licenses it: the browser session first (browserLive: one that ended since the request read it, by a
// logout, a cut or a timeout, writes nothing and is errNotAllowed), then the client. The user, amr and auth_time the record holds are the live
// row's, and its kind and scopes are judged by the client read there (cl), never by c, the request's earlier read: c gives only the kind of the
// principal, which must be fixed before the Do, and the write is errNotAllowed unless the live row's user and consentKind(cl, the row's kind) are
// that principal's, so the rows judge the write at the kind the record stores.
// Law: CredTx.consent_reads_own_tx
func (m *Identity) grantTx(ctx context.Context, bs bsession, c client, scopes, aud []string, decision *consentDecision) error {
	clientID, audience := c.id, strings.Join(aud, " ")
	who := m.who(bs)
	who.Kind = consentKind(c, bs.kind)
	op := z0.OpCreate
	err := z0.Do(ctx, z0.AsHandlerFor(m.self, who), func(tx z0.Tx) error {
		live, ok, err := browserLive(tx.Context(), platform.SQL(tx), bs.digest, m.idle(tx.Context()))
		switch {
		case err != nil:
			return err
		case !ok: //mutant:equivalent drop-cond the actor check refuses a row that is not live
			return errNotAllowed
		}
		// the client is read live, in this transaction: a client's row (a Hook-ended record: the delete of the client ends every grant it can see), or
		// a document client's live cache row (the cache's drop erases a row no grant stands on). A consent racing either conflicts with it at
		// SERIALIZABLE (it reads the target, the drop reads the grants) and runs again, finding the client gone: never a grant without its client
		// Law: Reference.step_preserves
		// The control, the same pair below SERIALIZABLE: Reference.write_skew_breaks_inv.
		cl, found, err := m.client(tx.Context(), platform.SQL(tx), clientID)
		switch {
		case err != nil:
			return err
		case !found:
			// Law: Reference.reachable_inv
			return errNotAllowed
		}
		// Law: CredTx.client_change_then_consent
		kind := consentKind(cl, live.kind)
		if live.actor != who.Actor || kind != who.Kind { // a ceiling moved (lowered or raised) since the request read the client: errNotAllowed, the 403 page
			return errNotAllowed
		}
		actor, edge := live.actor, cl.row // edge: "" for a document client, no row of oauth_clients

		if err := refuseAtCut(tx, actor); err != nil { // a create or a widen at or below the cut: it could never act
			return err
		}
		if decision != nil {
			if decision.mark == "" {
				if !cl.trusted {
					return errNotAllowed
				}
			} else if e := checkReview(tx.Context(), platform.SQL(tx), decision.id, live, clientID, audience, decision.mark); e != nil {
				return e
			}
		}
		var at bool // a create or a widen at or below the client's mark: refused, as at the cut
		if err := platform.SQL(tx).QueryRow(tx.Context(), consentAtMark, z0.At(tx.Context()), clientID).Scan(&at); err != nil {
			return err
		}
		if at {
			return errAtMark
		}
		var gid, gs string
		var stale bool
		// the live grant, never a deleted one: a cut deleted every grant of before, so a consent after it makes a new row
		switch err := platform.SQL(tx).QueryRow(tx.Context(), liveOrStale, actor, clientID, audience).Scan(&gid, &gs, &stale); {
		case errors.Is(err, pgx.ErrNoRows):
			gid, gs = "", ""
		case err != nil:
			return err
		}
		// A stale one (at or below the person's cut or the client's mark: a pass has still to end it) is never widened: that would carry a scope
		// consented to before the mark into a usable grant. It is ended here, by the engine's delete as the handler for the person (the rows of
		// oauth_grant judge it as they judge the person's own end; a row that refuses it fails the consent, which goes through once the pass has
		// ended the grant), and the consent makes a new grant with the scopes it asks alone.
		// Law: ClientMark.above_mark_new
		// The control, a stale grant widened: ClientMark.restamp_carries_old_scope.
		if stale {
			if _, err := tx.Delete("oauth_grant", gid); err != nil {
				return err
			}
			gid, gs = "", ""
		}
		written := m.recordScopes(cl, strings.Fields(gs), scopes)
		rec := map[string]any{"scopes": strings.Join(written, " "), "consent_kind": string(kind),
			"consent_amr": strings.Join(slices.Sorted(slices.Values(live.amr)), " "), "consent_auth_time": live.authTime}
		op = z0.OpCreate
		if gid != "" {
			op = grantActionWiden
		} else {
			rec["actor_id"], rec["client_id"], rec["audience"] = actor, clientID, audience
			if edge != "" { // the client row the grant names, so ?expand=oauth_client carries its name; a document client has none
				rec["oauth_client_id"] = edge
			}
		}
		if f := m.spy.Load(); f != nil {
			(*f)(z0.Request{Resource: "oauth_grant", Op: op, New: rec, Actor: who.Actor, Kind: who.Kind}, who)
		}
		if gid != "" {
			_, err = tx.Action("oauth_grant", gid, grantActionWiden, rec)
		} else {
			_, err = tx.Create("oauth_grant", rec)
		}
		if err == nil && decision != nil {
			// Ask about the fresh browser login in the request context. The
			// handler context judges the grant as its owner and strips login
			// claims. AllowedIn still reads the same transaction via SQL(tx).
			decision.location, err = m.issueIn(ctx, platform.SQL(tx), decision.id, bs)
		}
		return err
	})
	if errors.Is(err, errSessionRefused) {
		return err
	}
	if errors.Is(err, z0.ErrForbidden) || errors.Is(err, z0.ErrNotFound) {
		slog.Warn("identity: the rows of oauth_grant refused a consent, so nothing was written", "resource", "oauth_grant", "op", op, "error", err)
		return errors.Join(errNotAllowed, err)
	}
	return err
}

// liveOrStale reads, in the consent's transaction, the live grant of a person ($1) for a client ($2) and a resource ($3) and whether it is stale
// (grantStale): the client's mark and the person's cut read in SQL, so a raise of the mark that commits meanwhile makes a cycle of SERIALIZABLE with
// the consent (the raise reads the stamps of the client's grants, the consent writes one) and one of the two runs again.
const liveOrStale = `SELECT id::text, scopes, ` + grantStale + ` FROM oauth_grants WHERE actor_id = $1 AND client_id = $2 AND audience = $3
	AND revoked_at IS NULL AND deleted_at IS NULL`

// consentKind is the kind a consent is given at: what the client may act as, narrowed to the kind of the session (a browser session's, or the
// one a code carries).
func consentKind(c client, sessionKind z0.Kind) z0.Kind {
	return z0.NarrowKind(z0.ParseKind(c.ceiling), sessionKind)
}

// recordScopes is the scopes of the record a consent writes for a resource: the scopes the live grant of it holds that the client may still
// have, and the new ones the client may have too (a client narrowed since the request loses them), in order and once each.
func (m *Identity) recordScopes(c client, stored, asked []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(m.keptScopes(c, slices.Concat(stored, asked)))))
}

// askedScopes is what the consent page names: the scopes of the request, and, when the kind a token would have now rises above the kind the
// live grant of the resource was consented at, the scopes of the grant too (the ones the client may still have): the higher kind is given to
// all of them or to none, never to scopes the user only consented to at the lower kind.
func (m *Identity) askedScopes(ctx context.Context, bs bsession, c client, scopes, aud []string) (asked, held []string, current grantRow, err error) {
	g, found, err := liveGrant(ctx, m.pool, bs.actor, c.id, byAudience, strings.Join(aud, " "))
	if err != nil {
		return nil, nil, g, err
	}
	asked = m.keptScopes(c, scopes)
	if found {
		previous := m.keptScopes(c, strings.Fields(g.scopes))
		if kind := consentKind(c, bs.kind); z0.NarrowKind(kind, z0.ParseKind(g.kind)) != kind {
			asked = m.recordScopes(c, previous, scopes)
		}
		if m.allowed(ctx, z0.Request{RequireFields: []string{"scopes", "audience", "client_id"}, Resource: "oauth_grant", Op: z0.OpGet, Old: map[string]any{"id": g.id}}, m.who(bs)) == nil {
			held = previous
		}
	}
	return asked, held, g, nil
}

// RevokeGrant withdraws the grants of a user for a client, the one of each resource, and revokes every family hung on them (the code, the access and the refresh tokens
// and every rotation of them) in ONE transaction. A redemption or a rotation racing it conflicts and runs again, so nothing is left live.
// It reports whether a live grant was found. ctx is the app's (a request's, or App.Context's). No end user acts here (the operator or the host
// does), so each grant is deleted by the engine as the handler itself (z0.AsHandler), and the row of the app for $request.handler = identity
// judges it (docs/identity.md "The rows the module needs"). A refusal of the rows or a grant they hide is an ERROR (it matches z0.ErrForbidden
// or z0.ErrNotFound) and is logged: nothing was ended, the grants and their tokens are still live, and the caller must know; it is never found false.
func (m *Identity) RevokeGrant(ctx context.Context, actor, clientID string) (found bool, err error) {
	if clientID == "" {
		return false, nil
	}
	return m.revokeAs(ctx, actor, clientID)
}

// ---- the pages ----

// loginPage is GET /login: the login of an authorization request (request), or of a page of the application (return: [Identity.pageLogin]).
func (m *Identity) loginPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("request")
	if id == "" && q.Has("return") && m.paged.Load() {
		m.pageLogin(w, r, m.land(q.Get("return")), q.Get("acr_values"))
		return
	}
	if _, found, err := m.peekRequest(r.Context(), id); err != nil {
		m.busyPage(w, err)
	} else if !found {
		m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
	} else {
		p := Page{Name: "login", Status: http.StatusOK, Request: id, CSRF: csrf(w, r)}
		p.welcome(r)
		m.page(w, r, p)
	}
}

// postedRequest reads a form of the login pages: its CSRF token and the authorization request it belongs to, or, for a login begun by a page of the
// application, the return address, which is the id then, judged again ([Identity.land]), with no request. It answers the refusal itself.
func (m *Identity) postedRequest(w http.ResponseWriter, r *http.Request) (id string, areqd areq, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !csrfOK(r) {
		m.errorPageOf(w, http.StatusBadRequest, "the form is not valid or has expired: go back and try again", r.PostFormValue("request"))
		return id, areqd, false
	}
	if id = r.PostFormValue("request"); m.isReturn(id) {
		return m.land(id), areqd, true
	}
	areqd, found, err := m.peekRequest(r.Context(), id)
	switch {
	case err != nil:
		m.busyPage(w, err)
	case !found:
		m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
	default:
		return id, areqd, true
	}
	return id, areqd, false
}

func (m *Identity) loginSubmit(w http.ResponseWriter, r *http.Request) {
	id, areqd, ok := m.postedRequest(w, r)
	if !ok {
		return
	}
	email, password := r.PostFormValue("username"), r.PostFormValue("password")
	refused := func() {
		m.page(w, r, Page{Name: "login", Status: http.StatusUnauthorized, Request: id, CSRF: csrf(w, r), Failed: true, Username: email})
	}
	if !passwordSized(password) || len(email) > maxEmail {
		refused()
		return
	}
	user, hash, st, wait := m.checkLogin(r, email, password)
	switch st {
	case loginOK:
		var step pendingLogin
		var enrol enrolRequired
		switch err := m.startBrowser(w, r, user, hash, amrPassword); {
		case errors.Is(err, errCannotAct): // disabled, cut, or the password changed between the check and the issue: nothing was made
			refused()
		case errors.As(err, &step):
			m.page(w, r, Page{Name: "mfa", Status: http.StatusOK, Request: id, Challenge: step.challenge, CSRF: csrf(w, r)})
		case errors.As(err, &enrol): // the rows want a second factor of a user who has none: no session until one is enrolled
			m.event(r, "login", "enrol_required", "user", user, "amr", amrPassword)
			m.enrolPage(w, r, id, enrol.challenge, http.StatusOK, false)
		case errors.Is(err, errPasswordLogin): // never reached by the page (it signs in with the password); a first factor that is not one cannot enrol
			m.errorPage(w, http.StatusForbidden, "the rules of this application need a second factor: sign in with your password")
		case errors.Is(err, errUnverified):
			m.event(r, "login", "denied", "user", user, "amr", amrPassword)
			m.errorPage(w, http.StatusForbidden, unverifiedDetail)
		case errors.Is(err, errSessionRefused):
			m.event(r, "login", "denied", "user", user, "amr", amrPassword)
			m.errorPage(w, http.StatusForbidden, "this application does not let you sign in")
		case err != nil:
			m.busyPage(w, err)
		default:
			m.signedIn(w, r, areqd, id, user)
		}
	case loginThrottled:
		w.Header().Set("Retry-After", retryAfter(wait))
		m.errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
	case loginBusy:
		m.busyPage(w, errors.New("the login could not be decided"))
	default:
		refused()
	}
}

// signedIn goes on after a login at the pages made the browser session of user: to the page the login was begun by, or on with the authorization request.
func (m *Identity) signedIn(w http.ResponseWriter, r *http.Request, areqd areq, id, user string) {
	if m.isReturn(id) {
		redirectSeeOther(w, m.land(id))
		return
	}
	if areqd.hintSub != "" && areqd.hintSub != user { // signed in as another user than the id_token_hint names: an error, never a code for this user
		c, cfound, err := m.client(r.Context(), m.pool, areqd.client)
		switch {
		case err != nil:
			m.busyPage(w, err)
		case !cfound || !redirectMatch(c.redirects, areqd.redirect): // the address is checked again, as every path that redirects for a stored request does
			m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
		default:
			m.promptError(w, r, areqd, c, "login_required", true)
		}
		return
	}
	redirectTo(w, consentPath, id) // the consent route goes on: a code when a grant covers the request, the page otherwise
}

func (m *Identity) consentPage(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("request")
	if m.isReturn(id) || returnOK(accountPath, id) { // the way on from the page of the recovery codes, for a login begun by a page or for the account: there is no consent to ask
		redirectSeeOther(w, m.land(id))
		return
	}
	bs, ok, err := m.browser(r)
	switch {
	case err != nil:
		m.busyPage(w, err)
	case !ok:
		redirectTo(w, loginPath, id)
	default:
		m.proceed(w, r, id, bs, func() { m.showConsent(w, r, id, bs) })
	}
}

// Tabs share both cookies. Bind the decision to the session and request that showed the page.
// This is a freshness check. The session, CSRF and grant checks are still required.
func consentPageMark(id string, bs bsession, clientMark string, g grantRow) string {
	return z0.DigestOf("z0.consent\x00" + id + "\x00" + bs.actor + "\x00" + bs.id + "\x00" + clientMark + "\x00" + g.id + "\x00" + g.scopes + "\x00" + g.kind)
}

// Law: Review.stale
// Absence is part of the decision, including after disconnect.
func checkReview(ctx context.Context, q queryer, id string, bs bsession, clientID, audience, mark string) error {
	var clientMark string
	if err := q.QueryRow(ctx, shownMark, clientID).Scan(&clientMark); err != nil {
		return err
	}
	g, _, err := liveGrant(ctx, q, bs.actor, clientID, byAudience, audience)
	if err != nil {
		return err
	}
	if consentPageMark(id, bs, clientMark, g) != mark {
		return errOtherMark
	}
	return nil
}

func (m *Identity) showConsent(w http.ResponseWriter, r *http.Request, id string, bs bsession) {
	a, found, err := m.peekRequest(r.Context(), id)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	var mark string // read before the client: one that changes in between has another mark than its page, and is shown again
	if err = m.pool.QueryRow(r.Context(), shownMark, a.client).Scan(&mark); err != nil {
		m.busyPage(w, err)
		return
	}
	c, cfound, err := m.client(r.Context(), m.pool, a.client)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	if !found || !cfound {
		m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
		return
	}
	scopes, held, current, err := m.askedScopes(r.Context(), bs, c, a.scopes, a.audience) // a raised kind asks about the scopes consented to before too
	if err != nil {
		m.busyPage(w, err)
		return
	}
	added, acts := m.addedHere(r.Context(), c), kindWords(c.ceiling)
	switch {
	case !added:
	case !slices.ContainsFunc(scopes, func(s string) bool { return s != "openid" && s != "email" }):
		acts = "sign you in"
	default:
		acts = "use your account in " + m.appName()
	}
	may := map[string]bool{}
	says, names := m.inWords(r.Context(), m.who(bs), may, scopes)
	var before, adding string
	if len(held) > 0 {
		before = m.namedScopes(r.Context(), m.who(bs), may, held)
		added := slices.DeleteFunc(slices.Clone(scopes), func(s string) bool { return slices.Contains(held, s) })
		adding = m.namedScopes(r.Context(), m.who(bs), may, added)
	}
	var notice string
	if r.Method == http.MethodPost {
		notice = "Your sign-in or the request has changed. Review the account and access before you decide again."
	}
	m.page(w, r, Page{Name: "consent", Email: bs.email, Notice: notice, Held: before, Adding: adding, Status: http.StatusOK, Request: id, CSRF: csrf(w, r), Client: c.name, Acts: acts, Scopes: says, Names: names, Limit: m.limitWords(r.Context(), bs, scopes), Reaches: slices.ContainsFunc(scopes, func(s string) bool { return scopeWords[s] == "" }), Audience: a.audience, Lifetime: m.lifetimeWords(r.Context(), c, scopes), Kind: string(consentKind(c, bs.kind)), Mark: consentPageMark(id, bs, mark, current),
		Host: clientHost(c), RedirectHost: redirectHost(a.redirect), SelfRegistered: !added && c.source != sourceAPI, Unendorsed: !added && c.source == sourceAPI, LocalOnly: localOnly(c.redirects)})
}

// limitWords says that what the scopes let a program save waits for a person, "" where they let it do more, or save nothing. Only an owner is told that it waits for
// them: anybody else may not be who puts it in force.
func (m *Identity) limitWords(ctx context.Context, bs bsession, scopes []string) string {
	what := m.draftsAlone(scopes)
	if what == "" {
		return ""
	}
	var owner bool
	if err := m.pool.QueryRow(ctx, `SELECT `+ownerIs+`$1)`, bs.actor).Scan(&owner); err != nil {
		slog.Warn("identity: the page of the consent does not know whether an owner reads it", "error", err)
	}
	if owner {
		return "It cannot put " + what + " in force: only you can."
	}
	return "It cannot put " + what + " in force."
}

// addedHere checks current endorsement separately from the recorded registration source.
func (m *Identity) addedHere(ctx context.Context, c client) (yes bool) {
	if c.source != sourceAPI {
		return c.source == sourceStatic
	}
	if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oauth_clients c WHERE c.id = $1::uuid AND c.created_kind = 'person' AND c.created_via IS NULL AND `+ownerIs+`c.created_by))`, c.row).Scan(&yes); err != nil {
		slog.Warn("identity: the page of the consent does not know who made the client", "client_id", c.id, "error", err)
	}
	return yes
}

// clientHost is the host a client is known by: the address of a document client; a registered one has none.
func clientHost(c client) string {
	if u, err := url.Parse(c.id); err == nil && c.source == sourceCIMD {
		return u.Host
	}
	return ""
}

// redirectHost is where the user lands: the host of the redirect address, the scheme for a private-use one. A host with letters beyond ASCII is shown
// in its ASCII (punycode) form, as the name that is resolved: shown as it is, a look-alike (a Cyrillic а for the Latin one) would pass for another host
// (CIMD 10.6, MCP-auth-sec-20).
func redirectHost(redirect string) string {
	u, err := url.Parse(redirect)
	switch {
	case err != nil:
		return ""
	case u.Host == "":
		return u.Scheme + ":"
	case strings.IndexFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }) < 0:
		return u.Host
	}
	h, err := idna.Punycode.ToASCII(u.Hostname())
	if err != nil {
		h = strconv.QuoteToASCII(u.Hostname()) // never as it is
	}
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	if p := u.Port(); p != "" {
		h += ":" + p
	}
	return h
}

// localOnly says every redirect address of a client is on the device of the user: a loopback address or a private-use scheme. Another program on the
// device can then take the place of the application, whoever added that, and nothing on the server's side can tell them apart (MCP security
// considerations, "Localhost Redirect URI Risks": MCP-auth-sec-19).
func localOnly(redirects []string) bool {
	return len(redirects) > 0 && !slices.ContainsFunc(redirects, func(r string) bool { return strings.HasPrefix(r, "https://") })
}

func (m *Identity) consentSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !csrfOK(r) {
		m.errorPage(w, http.StatusBadRequest, "the form is not valid: go back and try again")
		return
	}
	id := r.PostFormValue("request")
	bs, ok, err := m.browser(r)
	switch {
	case err != nil:
		m.busyPage(w, err)
		return
	case !ok:
		redirectTo(w, loginPath, id)
		return
	}
	a, found, err := m.peekRequest(r.Context(), id)
	if err != nil {
		m.busyPage(w, err)
		return
	}
	c, cfound, err := m.client(r.Context(), m.pool, a.client)
	switch {
	case err != nil:
		m.busyPage(w, err)
		return
	case !found || !cfound || !redirectMatch(c.redirects, a.redirect):
		m.errorPage(w, http.StatusBadRequest, "this request has expired or is not valid: start again from the application")
		return
	case a.reqErr != "": // no consent page was shown for it: its error is the answer
		m.answerStored(w, r, id, a, c)
		return
	case a.unfit(bs, m.keptScopes(c, a.scopes)):
		m.reask(w, r, id, a, c)
		return
	}
	decision := r.PostFormValue("decision")
	if decision != "approve" && decision != "deny" {
		m.errorPage(w, http.StatusBadRequest, "the form is not valid: go back and try again")
		return
	}
	mark := r.PostFormValue("mark")
	if mark == "" {
		m.showConsent(w, r, id, bs)
		return
	}
	if decision == "deny" {
		// Law: Review.denial
		// Check the same view and consume exactly once.
		ctx := r.Context()
		err = m.serializable(ctx, false, func(tx pgx.Tx) error {
			live, ok, e := browserLive(ctx, tx, bs.digest, m.idle(ctx))
			if e != nil {
				return e
			}
			if !ok {
				return errRequestGone
			}
			if e = checkReview(ctx, tx, id, live, a.client, strings.Join(a.audience, " "), mark); e != nil {
				return e
			}
			tag, e := tx.Exec(ctx, `UPDATE auth_request SET consumed_at = now() WHERE digest = $1 AND consumed_at IS NULL AND expires_at > clock_timestamp()`, z0.DigestOf(id))
			if e == nil && tag.RowsAffected() != 1 {
				return errRequestGone
			}
			return e
		})
		if err != nil {
			m.finishAnswer(w, r, id, bs, func() {}, "", err)
			return
		}
		p := url.Values{"error": {"access_denied"}}
		if a.state != "" {
			p.Set("state", a.state)
		}
		m.redirectWith(w, a.redirect, p)
		return
	}
	// the page named the scopes at the kind it showed (askedScopes): at another kind the person has not seen what the grant would hold, so
	// they see the page again and nothing is written (a form with no kind, one from before the field existed, is shown the page too)
	if r.PostFormValue("kind") != string(consentKind(c, bs.kind)) {
		m.showConsent(w, r, id, bs)
		return
	}
	m.grantAndFinish(w, r, id, bs, c, a, mark, func() {
		m.errorPage(w, http.StatusForbidden, "the consent was withdrawn: start again from the application")
	})
}

func retryAfter(d time.Duration) string {
	return strconv.Itoa(int((d + time.Second - 1) / time.Second))
}

// lifetimeWords says how long a consent and the tokens of it last (RFC 6749 10.2, ASVS V10.7.2): the consent until it is withdrawn, an access
// token for its lifetime, and with offline_access the refresh tokens for their idle and absolute limits.
func (m *Identity) lifetimeWords(ctx context.Context, c client, scopes []string) string {
	public := c.method == authNone
	out := "This consent lasts until it is withdrawn. Each access it gives lasts " + durWords(m.capped(ctx, m.accessTTL(ctx), public, m.life.publicAccess)) + "."
	if slices.Contains(scopes, "offline_access") {
		out += " The application may renew it while it is used at least every " + durWords(m.capped(ctx, m.refreshIdle(ctx), public, m.life.publicIdle)) +
			", and at most for " + durWords(m.capped(ctx, m.refreshAbsolute(ctx), public, m.life.publicAbsolute)) + " after you signed in."
	}
	return out
}

// durWords is d in the largest whole unit: "5 minutes", "2 hours", "30 days".
func durWords(d time.Duration) string {
	for _, u := range []struct {
		d    time.Duration
		name string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		if d >= u.d && d%u.d == 0 {
			n := int(d / u.d)
			if n == 1 {
				return "1 " + u.name
			}
			return strconv.Itoa(n) + " " + u.name + "s"
		}
	}
	return d.String()
}
