// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// token is POST /token (and POST {Prefix}/token): ONE endpoint for the code, refresh and client credentials grants, with one form reader and one OAuth
// error writer. A client authenticates as its row says; a request that names no client is a login's refresh (a family with no client).
func (m *Identity) token(w http.ResponseWriter, r *http.Request) {
	f, ok := form(w, r)
	if !ok || !checkForm(w, f, tokenForm) {
		return
	}
	c, ok := m.authenticate(w, r, f, "token")
	if !ok {
		return
	}
	if len(f["grant_type"]) > 1 { // RFC 6749 3.2: a parameter is not sent twice
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	switch f.Get("grant_type") {
	case "": // RFC 6749 3.2: a parameter sent without a value is as if it were omitted
		oauthError(w, http.StatusBadRequest, "invalid_request")
	case "authorization_code":
		if c == nil {
			oauthError(w, http.StatusUnauthorized, "invalid_client")
			return
		}
		m.codeGrant(w, r, *c, f)
	case "refresh_token":
		m.refreshGrant(w, r, c, f)
	case "client_credentials":
		switch {
		case !m.provider(): // without the provider there are no clients
			oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
		case c == nil:
			w.Header().Set("WWW-Authenticate", `Basic realm="token"`)
			oauthError(w, http.StatusUnauthorized, "invalid_client")
		default:
			m.clientGrant(w, r, *c, f)
		}
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

// authenticate is the client authentication of /token and /revoke, the same code: it answers the refusal itself and returns false, else the
// authenticated client (nil when the request names none). realm is the one of the Basic challenge.
func (m *Identity) authenticate(w http.ResponseWriter, r *http.Request, f url.Values, realm string) (*client, bool) {
	var failure error // the cause of clientErr: to the log, never into the answer
	c, st, wait := m.authClient(r, f, &failure)
	switch st {
	case clientThrottled:
		w.Header().Set("Retry-After", retryAfter(wait))
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable")
	case clientBad:
		if len(r.Header.Values("Authorization")) > 0 { // RFC 6749 5.2: a failed header attempt; Basic is the one scheme served here
			w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`"`)
		}
		oauthError(w, http.StatusUnauthorized, "invalid_client")
	case clientErr:
		unavailable(w, failure)
	case clientUnavailable:
		w.Header().Set("Retry-After", "30") // the client's own host did not answer: z0 cannot know when it will, so a fixed wait longer than a fetch
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	case clientMalformed:
		oauthError(w, http.StatusBadRequest, "invalid_request")
	default:
		return c, true
	}
	return nil, false
}

type clientStatus int

const (
	clientOK          clientStatus = iota // c is the authenticated client, or nil when the request names none
	clientBad                             // unknown, or a secret that does not match, or the wrong method
	clientErr                             // the database could not answer
	clientMalformed                       // two methods at once, or a repeated parameter
	clientThrottled                       // too many failed secrets for this client from this address (RFC 6749 2.3.1)
	clientUnavailable                     // the document of a client could not be fetched now: 503 (CIMD 6.1)
)

// authClient authenticates the client of a token request as its row says (RFC 6749 2.3, 6.1): client_secret_basic by the Basic header,
// client_secret_post by the form, none by the id alone (and then PKCE is needed by the grant). The secret is compared by constant-time
// comparison of digests, and an unknown id costs the same comparison. A failure writes only its throttle row (see clientFailed). With clientErr,
// failure holds the error.
func (m *Identity) authClient(r *http.Request, f url.Values, failure *error) (*client, clientStatus, time.Duration) {
	if len(f["client_id"]) > 1 || len(f["client_secret"]) > 1 {
		return nil, clientMalformed, 0
	}
	auth := r.Header.Values("Authorization")
	if len(auth) > 1 {
		return nil, clientMalformed, 0
	}
	id, secret, basic := r.BasicAuth()
	// a header is an attempt to authenticate: another scheme, a Basic that cannot be read or one that names no client is a failed one, not none
	if len(auth) == 1 && (!basic || id == "") {
		return nil, clientBad, 0
	}
	if basic {
		var e1, e2 error
		id, e1 = url.QueryUnescape(id)
		secret, e2 = url.QueryUnescape(secret)
		if e1 != nil || e2 != nil { // not the form encoding of RFC 6749 2.3.1: a failed authentication (5.2)
			return nil, clientBad, 0
		}
		if f.Has("client_secret") || (f.Has("client_id") && f.Get("client_id") != id) {
			return nil, clientMalformed, 0
		}
	} else {
		id, secret = f.Get("client_id"), f.Get("client_secret")
	}
	if id == "" {
		if secret != "" {
			return nil, clientMalformed, 0
		}
		return nil, clientOK, 0
	}
	if err := m.refreshClient(r.Context(), r, id); err != nil { // a client identifier URL: its document (CIMD 6.1: invalid_client, or 503 when the failure is transient)
		var fe *fetchError
		switch {
		case isTransient(err):
			return nil, clientUnavailable, 0
		case !errors.As(err, &fe):
			*failure = err
			return nil, clientErr, 0
		}
	}
	c, found, err := m.client(r.Context(), m.pool, id)
	if err != nil {
		*failure = err
		return nil, clientErr, 0
	}
	if !found {
		_ = (client{}).secretOK(secret) // the same work for an id that is not one
		return m.clientFailed(r, id, failure)
	}
	var ok bool
	switch c.method {
	case authNone: // a secret is a method a public client does not have, an empty one is none (RFC 6749 2.3.1, 2.3.2); CIMD 5 takes no Basic at all
		if secret != "" || (c.source == sourceCIMD && basic) {
			return m.clientFailed(r, c.id, failure)
		}
		return &c, clientOK, 0
	case authBasic:
		ok = basic && c.secretOK(secret)
	case authPost:
		ok = !basic && c.secretOK(secret)
	}
	if ok { // a correct secret is accepted whatever the counters say: only failures are counted, so a stranger cannot lock the client out
		return &c, clientOK, 0
	}
	return m.clientFailed(r, c.id, failure)
}

// clientFailed counts one failed authentication (RFC 6749 2.3.1) by the pair (client_id, address) and by the address, NEVER by the client
// alone (a counter of the client would let a stranger lock it out), and answers clientThrottled when either is over its limit. It writes
// only the throttle row. With clientErr, failure holds the error.
func (m *Identity) clientFailed(r *http.Request, id string, failure *error) (*client, clientStatus, time.Duration) {
	ok, retry, _, err := m.thr.attempt(r.Context(), "client", id, m.addr(r), false)
	switch {
	case err != nil:
		*failure = err
		return nil, clientErr, 0
	case !ok:
		return nil, clientThrottled, retry
	}
	return nil, clientBad, 0
}

// The rows a token endpoint (and /revoke) looks for before any write. A presented token, code or key that is no row at all (a guess: 256 bits) must not
// begin a SERIALIZABLE transaction: a stranger needs no client, no account and no secret to send them, and each committed one stays tracked by
// PostgreSQL's SSI while an older transaction is open (the flood of the throttle's attempts, 18.8-P1b). One plain point read on the pool settles it, and
// answers a miss as today's transaction did. A hit goes on into the transaction, which reads the row itself: the point read is only a filter, so a row
// that was there at the read and is gone or changed in the transaction is handled by the transaction as before. A rotated, used or ended token is a row
// still (core's erase takes it only after erase_after), so a reuse is a hit and ends its family.
//
// The statement starts with a constant SELECT and is built from these constants only, so that z0vet's txonly sees a plain read on the pool.
type rowRead struct{ table, cond string }

var (
	refreshRead = rowRead{"token", ` AND kind = 'refresh'`}
	redeemRead  = rowRead{"token", ` AND kind = 'code'`}
	tokenRead   = rowRead{"token", ""} // revoke: the kind is the prefix's, any row of that digest is the token
	keyRead     = rowRead{"api_keys", ""}
)

// hasRow runs the point read q (one of the rows above) for digest.
func (m *Identity) hasRow(ctx context.Context, q rowRead, digest string) (found bool, err error) {
	err = m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+q.table+` WHERE digest = $1`+q.cond+`)`, digest).Scan(&found) // #nosec G202 -- the constants above only
	return found, err
}

// filterMiss is the filter of /token: true when the row q names exists, so the request goes on into its transaction. A miss is answered here, 400
// invalid_grant, as the transaction answered it, and counted ([Identity.countMiss]); false is returned after the answer.
func (m *Identity) filterMiss(w http.ResponseWriter, r *http.Request, c *client, q rowRead, digest string) bool {
	switch ok, err := m.hasRow(r.Context(), q, digest); {
	case err != nil:
		unavailable(w, err)
	case !ok:
		if m.countMiss(w, r, c) {
			oauthError(w, http.StatusBadRequest, "invalid_grant")
		}
	default:
		return true
	}
	return false
}

// countMiss counts a token or a code that is no row at all, when the presenter holds no secret of its own: a login's family (no client) and a public
// client's (its id is public, so any stranger may name it) by the address alone, in the bucket of identity.token.ip_rate ([Identity.countNothing]).
// A miss is no failed authentication of the client: counted by the pair (client, address), five a window as a password's, a stranger behind the
// same address could turn a real user's miss (a refresh token that was erased) into a 429 that a client library backs off on, where invalid_grant
// starts a new login. A confidential client proved a secret and is not counted, as before. It answers 429 over the limit and 503 when it cannot
// count, and returns false then. A hit is never counted: a real redemption or rotation is never refused for throttling.
func (m *Identity) countMiss(w http.ResponseWriter, r *http.Request, c *client) bool {
	if c != nil && c.method != authNone {
		return true
	}
	return m.countNothing(w, r, "")
}

func (m *Identity) refreshGrant(w http.ResponseWriter, r *http.Request, c *client, f url.Values) {
	if len(f["refresh_token"]) != 1 || len(f["resource"]) > 1 || len(f["scope"]) > 1 {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	rt := f.Get("refresh_token")
	if rt == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if !shaped(rt, prefixRefresh) { // an access token or a key here is not a refresh token
		if c == nil && !m.countNothing(w, r, "") {
			return
		}
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if !m.filterMiss(w, r, c, refreshRead, z0.DigestOf(rt)) {
		return
	}
	clientID := ""
	if c != nil {
		clientID = c.id
	}
	ctx := r.Context()
	p, refused, err := m.rotate(ctx, rt, normalResource(f.Get("resource")), clientID, strings.Fields(f.Get("scope")), c != nil && c.method != authNone)
	switch {
	case err != nil:
		unavailable(w, err)
	case refused != "" && c == nil && !m.countNothing(w, r, ""): // answered
	case refused != "":
		oauthError(w, http.StatusBadRequest, refused)
	default:
		out := p.json()
		if p.id.sub != "" {
			p.id.access = p.access
			idt, err := m.issueID(ctx, p.id)
			if err != nil { // the token is rotated and nothing was delivered: end the family, as a redemption does
				_ = m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := tx.Exec(ctx, revokeFamily, p.family); return e })
				unavailable(w, err)
				return
			}
			out["id_token"] = idt
		}
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, out)
	}
}

// redeemSQL redeems a code by ONE statement, the binding in its WHERE: the code is live, unused, not revoked (a reset voids it), of the client
// that authenticated, for the redirect address sent and for the challenge of S256(verifier). A request that does not match changes no row. Its
// use ends it (as a rotation's does), and the pair it issues names its grant and its client's row.
const redeemSQL = `UPDATE token t SET used_at = now(), ` + endStamp + `
	WHERE t.digest = $1 AND t.kind = 'code' AND t.used_at IS NULL
	  AND t.client_id = $2 AND t.redirect_uri = $3 AND t.code_challenge IS NOT DISTINCT FROM NULLIF($4::text, '')
	  AND identity.session_live(t, NULL) AND identity.can_login(t.actor_id)
	RETURNING t.family, t.actor_id::text, t.scopes, t.audience, t.auth_time, t.amr, t.principal_kind, coalesce(t.grant_id::text, ''),
	  coalesce(t.oauth_client_id::text, ''), coalesce(t.nonce, ''), now(), coalesce(t.sid, '')`

// joinSQL appends the client ($2) to the client_ids of the session record $1, once, in the transaction of the redemption whose ID token names that
// record as its sid, and only while the record is live: not ended, its browser session live (identity.session_live, $3 the idle limit). It answers
// 1 when the record is live (the client is listed now) and 0 when it is not: the redemption is then refused and writes nothing. The append and an
// end write the same row, so under SERIALIZABLE one of them runs again (and a READ COMMITTED end that waited for it reads the client listed).
// Law: Logout.issued_sid_listed
const joinSQL = `WITH s AS (SELECT r.id, coalesce(r.client_ids, '') AS client_ids FROM sessions r WHERE r.id = NULLIF($1, '')::uuid AND r.deleted_at IS NULL
		AND EXISTS (SELECT 1 FROM token b WHERE b.session_id = r.id AND b.kind = 'browser' AND identity.session_live(b, $3))),
	u AS (UPDATE sessions r SET client_ids = ltrim(s.client_ids || ' ' || $2) FROM s WHERE r.id = s.id AND NOT $2 = ANY (string_to_array(s.client_ids, ' ')) RETURNING 1)
	SELECT count(*) FROM s`

// usedCodeSQL finds the family of a code that was used and is presented again with a valid binding, whatever its end mark (its use ended it).
const usedCodeSQL = `SELECT family FROM token
	WHERE digest = $1 AND kind = 'code' AND used_at IS NOT NULL AND client_id = $2 AND redirect_uri = $3 AND code_challenge IS NOT DISTINCT FROM NULLIF($4::text, '')`

func (m *Identity) codeGrant(w http.ResponseWriter, r *http.Request, c client, f url.Values) {
	for _, k := range []string{"code", "redirect_uri", "code_verifier"} {
		if len(f[k]) > 1 {
			oauthError(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	code, verifier, ru := f.Get("code"), f.Get("code_verifier"), f.Get("redirect_uri")
	if code == "" || ru == "" || (verifier == "" && (c.pkce || c.method == authNone)) { // a public client always proves possession
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if !shaped(code, prefixCode) || (verifier != "" && (len(verifier) < 43 || len(verifier) > 128 || strings.Trim(verifier, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~") != "")) {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	chal := ""
	if verifier != "" {
		h := sha256.Sum256([]byte(verifier))
		chal = base64.RawURLEncoding.EncodeToString(h[:])
	}
	ctx := r.Context()
	d := z0.DigestOf(code)
	if !m.filterMiss(w, r, &c, redeemRead, d) {
		return
	}
	var p pair
	won := false
	var in idInput            // what the ID token is made of, kept from the transaction that redeemed the code (signing waits for its commit)
	var family, reused string // reused: the family a used code's second use ended
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		p, won, in, reused = pair{}, false, idInput{}, ""
		g := grant{client: c.id}
		var at time.Time
		var scopes, aud, amr string
		e := tx.QueryRow(ctx, redeemSQL, d, c.id, ru, chal).Scan(&g.family, &g.actor, &scopes, &aud, &at, &amr, &g.kind, &g.grantID, &g.clientRow, &in.nonce, &in.iat, &g.sid)
		g.scopes, g.aud, g.amr = strings.Fields(scopes), strings.Fields(aud), strings.Fields(amr)
		if errors.Is(e, pgx.ErrNoRows) {
			var fam string // a used code presented again with a valid binding: its family was stolen or raced; the revoke commits although the answer is a refusal
			switch e = tx.QueryRow(ctx, usedCodeSQL, d, c.id, ru, chal).Scan(&fam); {
			case e == nil:
				tag, e := tx.Exec(ctx, revokeFamily, fam)
				if tag.RowsAffected() > 0 {
					reused = fam
				}
				return e
			case errors.Is(e, pgx.ErrNoRows):
				return nil
			}
			return e
		}
		if e != nil {
			return e
		}
		// the client and the grant are read HERE, in the transaction: never what /authorize read, so a ceiling lowered or a consent withdrawn
		// since is seen (and one that commits after this read makes this transaction run again)
		// g.kind is the code's (the session's); reconsider lowers it to the ceiling now and the kind consented at
		cur, live, e := m.reconsider(ctx, tx, &g)
		if e != nil {
			return e
		}
		if !live {
			return errRefused // rolls the use of the code back: nothing is issued, nothing is spent
		}
		g.authTime, g.via = &at, c.id
		// A code is an issue: asked at the redemption, with the amr and the auth_time it carries, whatever was asked at /authorize. Refused or
		// undecided: nothing is issued and the code stays spent (RFC 6749 4.1.2).
		if e = m.askSession(ctx, tx, sessionAsk{actor: g.actor, user: g.actor, client: c.id, kind: z0.ParseKind(g.kind), amr: g.amr, authTime: &at}); e != nil {
			if errors.Is(e, errSessionRefused) {
				return nil
			}
			return e
		}
		// OpenID Core 3.1.3.3: an ID token answers a request that held openid; its sid is the code's browser session, which lists the client from
		// this transaction on, or nothing is issued
		openid := slices.Contains(g.scopes, "openid")
		if openid {
			var live int
			if e = tx.QueryRow(ctx, joinSQL, g.sid, c.id, m.idle(ctx)).Scan(&live); e != nil {
				return e
			}
			// Law: Logout.issue_needs_live
			if live == 0 {
				return errRefused // the session ended since the code: rolls the use of the code back, nothing is issued
			}
		}
		p, e = m.insertPair(ctx, tx, g, g.aud)
		won = e == nil
		if won && openid {
			in.sub, in.client, in.alg, in.authTime, in.amr, in.sid, family = g.actor, c.id, cur.idAlg, at, g.amr, g.sid, g.family
		} else {
			in = idInput{}
		}
		return e
	})
	if err == nil && reused != "" {
		slog.Warn("identity: a used authorization code was presented again: its family is ended", "event", "code_reuse", "family", reused, "client_id", c.id)
	}
	switch {
	case errors.Is(err, errRefused) || (err == nil && !won):
		oauthError(w, http.StatusBadRequest, "invalid_grant")
	case err != nil:
		unavailable(w, err)
	default:
		out := p.json()
		if in.sub != "" {
			in.access = p.access
			idt, err := m.issueID(ctx, in)
			if err != nil { // the code is spent and nothing was delivered: end the family, the client starts again
				_ = m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := tx.Exec(ctx, revokeFamily, family); return e })
				unavailable(w, err)
				return
			}
			out["id_token"] = idt
		}
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, out)
	}
}

var errRefused = errors.New("identity: the grant is refused")

// heldAudience is what of aud a new token may have, at a redemption and at a refresh alike: in the grant (granted, separated by spaces) and
// still issuable, so a resource server that is gone gets none.
func (m *Identity) heldAudience(ctx context.Context, q queryer, aud []string, granted string) (held []string, err error) {
	for _, a := range aud {
		if !slices.Contains(strings.Fields(granted), a) {
			continue
		}
		ok, err := m.issuable(ctx, q, a)
		if err != nil {
			return nil, err
		}
		if ok {
			held = append(held, a)
		}
	}
	return held, nil
}

// reconsider re-reads, inside tx, the client and the grant a refresh token hangs on and lowers g to what they allow now: the kind is the
// lower of the client's ceiling now and the stored kind, the scopes are the stored ones the client allows and the grant holds (never the
// keys scope), the audience the stored ones heldAudience keeps. live is false when the client or the grant is gone or revoked, or nothing is left.
func (m *Identity) reconsider(ctx context.Context, tx pgx.Tx, g *grant) (c client, live bool, err error) {
	c, found, err := m.client(ctx, tx, g.client)
	if err != nil || !found {
		return c, false, err
	}
	gr, found, err := liveGrant(ctx, tx, g.actor, c.id, byID, g.grantID)
	if err != nil || !found {
		return c, false, err
	}
	kind := z0.NarrowKind(consentKind(c, z0.ParseKind(g.kind)), z0.ParseKind(gr.kind))
	g.scopes = gr.within(m.keptScopes(c, g.scopes))
	if g.aud, err = m.heldAudience(ctx, tx, g.aud, gr.audience); err != nil {
		return c, false, err
	}
	g.kind, g.public = string(kind), c.method == authNone
	return c, kind != z0.KindUnknown && len(g.scopes) > 0 && len(g.aud) > 0, nil
}
