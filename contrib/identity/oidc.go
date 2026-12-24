// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// OpenID Connect on top of the code grant: the ID token, /userinfo and the parameters of the authorization request that only OpenID defines
// (prompt, max_age, id_token_hint, nonce). The ID token is made at the token endpoint when the scope openid was granted: at the redemption of a
// code and at each refresh of its family (OpenID Core 12.2).
const (
	userinfoPath       = "/userinfo"
	openidMetadataName = "/.well-known/openid-configuration"
	rs256              = "RS256"
	// jwtTyp is the header typ of an ID token: JWT, the one OpenID Connect gives it and relying parties expect (a library that checks the typ
	// of an ID token accepts JWT or none). No other JWT the module signs has it: Sign refuses it, so an id_token_hint (read only with this typ and
	// the claims at_hash and auth_time that every ID token here has) is never a token an application made (RFC 8725 3.12, mutually exclusive kinds).
	jwtTyp = "JWT"
	// acrMFA is the one acr the module says and meets (RFC 9470 5, OpenID PAPE): the login had two factors, its amr holds mfa.
	acrMFA = "http://schemas.openid.net/pape/policies/2007/06/multi-factor"
)

// idToken is the claim set of an ID token: no claim of the user beyond sub (email and the rest are at /userinfo: RFC 7519 12), no azp (the
// token has one audience), amr only what the login really did (RFC 8176 values, and email for a code of a mail), acr only for a login of two factors (acrMFA).
type idToken struct {
	Iss      string   `json:"iss"`
	Sub      string   `json:"sub"`
	Aud      string   `json:"aud"`
	Exp      int64    `json:"exp"`
	Iat      int64    `json:"iat"`
	AuthTime int64    `json:"auth_time"`
	Nonce    string   `json:"nonce,omitempty"`
	AtHash   string   `json:"at_hash"`
	AMR      []string `json:"amr,omitempty"`
	ACR      string   `json:"acr,omitempty"`
	Sid      string   `json:"sid,omitempty"`
}

// acrOf is the acr of a login whose methods are amr: acrMFA when it was multi-factor, none otherwise.
func acrOf(amr []string) string {
	if slices.Contains(amr, amrMFA) {
		return acrMFA
	}
	return ""
}

// idInput is what the redemption of a code, or a refresh of its family, knows. iat is the database clock of the transaction that issued, the
// same clock as auth_time. sid is the id of the session record of the browser session the code was made from, listed with the client in that
// transaction (Logout.issued_sid_listed); "" for a refresh after that session ended, whose token carries no sid (Logout.refresh_after_end_no_sid).
type idInput struct {
	sub, client, nonce, access, alg, sid string
	authTime, iat                        time.Time
	amr                                  []string
}

// atHash is OpenID Core 3.1.3.6: the left half of the SHA-256 of the access token (RS256 and ES256 both hash with SHA-256), base64url.
func atHash(access string) string {
	h := sha256.Sum256([]byte(access))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}

// idClaims makes the claims of the ID token of in. ttl is its lifetime.
func idClaims(issuer string, in idInput, ttl time.Duration) ([]byte, error) {
	return json.Marshal(idToken{Iss: issuer, Sub: in.sub, Aud: in.client, Exp: in.iat.Add(ttl).Unix(), Iat: in.iat.Unix(), AuthTime: in.authTime.Unix(),
		Nonce: in.nonce, AtHash: atHash(in.access), AMR: in.amr, ACR: acrOf(in.amr), Sid: in.sid})
}

// issueID signs the ID token of a code redemption or a refresh with the algorithm of the client (RS256 when it registered none).
func (m *Identity) issueID(ctx context.Context, in idInput) (string, error) {
	claims, err := idClaims(m.cfg.Issuer, in, m.prov.idToken.Get(ctx))
	if err != nil {
		return "", err
	}
	return m.signWith(ctx, cmp.Or(in.alg, rs256), claims, jwtTyp)
}

// hintClaims is what an id_token_hint says once it is verified.
type hintClaims struct {
	sub, sid string
	aud      []string
}

// parseHint reads an id_token_hint (OpenID Core 3.1.2.1, RFC 8725 3.8, 3.9 and 3.12): the header typ is JWT (which Sign refuses, so no application
// token has it), the claims at_hash and auth_time are there (every ID token this module makes has both), the signature is one of this server's keys (the active, the next
// and the retired ones whose window has not ended) with an algorithm this server signs with and the issuer is this server. The expiry is
// ignored: Core 3.1.2.2 and RP-Initiated Logout 2 let a server accept an expired hint. The caller judges the audience.
func parseHint(set jose.Set, token, issuer string, algs []string) (h hintClaims, ok bool) {
	header, payload, err := set.Verify(token, algs...)
	if err != nil {
		return h, false
	}
	var hd struct {
		Typ string `json:"typ"`
	}
	if json.Unmarshal(header, &hd) != nil || hd.Typ != jwtTyp {
		return h, false
	}
	var c struct {
		Iss string          `json:"iss"`
		Sub string          `json:"sub"`
		Aud json.RawMessage `json:"aud"`
		// an ID token of the code flow always has these two: a JWT without them is not one this module issued as such
		AtHash   string   `json:"at_hash"`
		AuthTime *float64 `json:"auth_time"`
		Sid      string   `json:"sid"`
	}
	if json.Unmarshal(payload, &c) != nil || c.Iss != issuer || c.Sub == "" || len(c.Sub) > 255 || c.AtHash == "" || c.AuthTime == nil {
		return h, false
	}
	var one string
	switch {
	case json.Unmarshal(c.Aud, &one) == nil:
		h.aud = []string{one}
	case json.Unmarshal(c.Aud, &h.aud) != nil:
		return h, false
	}
	h.sub, h.sid = c.Sub, c.Sid
	return h, true
}

// readHint is parseHint for the request of a client: the audience holds it. It returns the subject the hint names.
func readHint(set jose.Set, token, issuer, client string, algs []string) (sub string, ok bool) {
	h, ok := parseHint(set, token, issuer, algs)
	return h.sub, ok && slices.Contains(h.aud, client)
}

// openidReq is what the OpenID parameters of an authorization request ask for.
type openidReq struct {
	none, consent bool
	window        *float64 // seconds: a login older than now minus this is not used (prompt=login and select_account: 0)
	maxAge        *int64   // max_age in seconds, when it is more than 0 (0 is prompt=login: the window says it)
	hintSub       string
	// mfa: acr_values holds acrMFA. unknownACR: acr_values holds values and none of them is acrMFA, values this server can never meet. Under
	// openid both are voluntary (OpenID Core 3.1.2.1); without it they are necessary (RFC 9470 5): see [areq.weak].
	mfa, unknownACR bool
}

// readOpenID reads max_age and acr_values of every request (RFC 9470 4 registers both for OAuth) and, when openid says the request holds the
// scope openid, prompt, response_mode and id_token_hint too. desc is the reason the request is invalid (invalid_request), empty when it is fine.
// login_hint, ui_locales, claims_locales, display and claims are read by nobody: Core 3.1.2.1 and 15.1 let a server ignore them, and
// claims_parameter_supported is false.
func (m *Identity) readOpenID(ctx context.Context, q url.Values, client string, openid bool) (o openidReq, desc string) {
	for _, k := range []string{"prompt", "max_age", "id_token_hint", "response_mode", "acr_values"} {
		if len(q[k]) > 1 {
			return o, k + " is sent twice"
		}
	}
	if rm := q.Get("response_mode"); openid && rm != "" && rm != "query" {
		return o, "response_mode is query: the code is answered in the query only"
	}
	if p := q.Get("prompt"); openid && p != "" {
		var login, sel bool
		fields := strings.Fields(p)
		for _, f := range fields {
			switch f {
			case "none":
				o.none = true
			case "login":
				login = true
			case "consent":
				o.consent = true
			case "select_account":
				sel = true // one account for each browser session: choosing an account is signing in again, which is what the login page is
			default:
				return o, "prompt holds a value this server does not know"
			}
		}
		if o.none && len(fields) > 1 && slices.ContainsFunc(fields, func(f string) bool { return f != "none" }) {
			return o, "prompt none is not combined with another value (OpenID Core 3.1.2.1)"
		}
		if login || sel {
			zero := 0.0
			o.window = &zero
		}
	}
	if s := q.Get("max_age"); s != "" {
		if len(s) > 10 || strings.Trim(s, "0123456789") != "" {
			return o, "max_age is a number of seconds"
		}
		n, _ := strconv.ParseInt(s, 10, 64)
		if w := float64(n); o.window == nil { // a window from prompt=login is 0, the smallest
			o.window = &w
		}
		if n > 0 {
			o.maxAge = &n
		}
	}
	acr := strings.Fields(q.Get("acr_values"))
	o.mfa = slices.Contains(acr, acrMFA)
	o.unknownACR = len(acr) > 0 && !o.mfa
	if h := q.Get("id_token_hint"); openid && h != "" {
		keys, err := m.Keys(ctx)
		if err != nil {
			return o, "the id_token_hint could not be checked now"
		}
		set, err := jose.NewSet(keys...)
		if err != nil {
			return o, "the id_token_hint could not be checked now"
		}
		sub, ok := readHint(set, h, m.cfg.Issuer, client, m.algs())
		if !ok {
			return o, "the id_token_hint is not an ID token this server issued to this client"
		}
		o.hintSub = sub
	}
	return o, ""
}

// openIDParams reads the parameters of /authorize that say how the user is asked: max_age and acr_values for every request, and the OpenID ones
// for a request that ASKS the scope openid, whether or not this client may be granted it (a request is never quietly turned into a plain OAuth
// request that ignores prompt and id_token_hint: the scope rules decide what is granted, these decide how the user is asked). It answers itself
// and returns false for a request error and for prompt=none with nobody signed in (never a login page for it). acr_values is judged once the user
// is known (proceed): voluntary under openid, unmet_authentication_requirements without it when it cannot be met (RFC 9470 5).
func (m *Identity) openIDParams(w http.ResponseWriter, r *http.Request, q url.Values, c client, live bool) (o openidReq, ok bool) {
	o, desc := m.readOpenID(r.Context(), q, c.id, slices.Contains(strings.Fields(q.Get("scope")), "openid"))
	if desc != "" {
		m.requestError(w, r, c, live, q, "invalid_request", desc)
		return o, false
	}
	if o.none && !live {
		m.promptError(w, r, areq{redirect: q.Get("redirect_uri"), state: q.Get("state")}, c, "login_required", false)
		return o, false
	}
	return o, true
}

// unfit says the browser session cannot answer the request: its login is older than the request allows (prompt=login, max_age), it is not
// the user the id_token_hint names, or its acr does not meet what acr_values asks of a request without openid (weak). Never a code for another
// user than the hint's. scopes are the ones the answer would carry: see weak.
func (a areq) unfit(bs bsession, scopes []string) bool {
	return (a.notBefore != nil && bs.authTime.Before(*a.notBefore)) || (a.hintSub != "" && a.hintSub != bs.actor) || a.weak(bs, scopes)
}

// weak says acr_values asks what the session does not meet, of a request that is plain OAuth: scopes, the ones the answer would carry (what the
// client may hold now, and at the code what the code holds), lack openid. Under openid acr_values is voluntary (OpenID Core 3.1.2.1 and 15.1):
// the code says the acr reached, so nothing is weak. Without it a requested acr is necessary (RFC 9470 5): weak is a session
// that is not multi-factor when acrMFA is asked, and any session when only values this server never meets are asked.
// Law: Session.authorize_honours_acr
func (a areq) weak(bs bsession, scopes []string) bool {
	return !slices.Contains(scopes, "openid") && (a.unknownACR || a.mfa && acrOf(bs.amr) == "")
}

// promptError answers prompt=none (and a hint that names another user) with the error of OpenID Core 3.1.2.6 at the registered address, only for
// a user who is signed in or a client the operator made (a static one) or trusts (RFC 9700 4.11.2: the issuer redirects automatically only to an
// address it trusts, and authenticates the user first). Any other case is a page: the address of an api, dynamic or document client never
// receives a redirect from a visitor who is nobody.
func (m *Identity) promptError(w http.ResponseWriter, r *http.Request, a areq, c client, code string, signedIn bool) {
	if !signedIn && !c.trusted && c.source != sourceStatic {
		m.errorPage(w, http.StatusBadRequest, "the application asked that no sign-in page be shown, and you are not signed in ("+code+")")
		return
	}
	p := url.Values{"error": {code}}
	if a.state != "" {
		p.Set("state", a.state)
	}
	m.redirectWith(w, a.redirect, p)
}

// signWith makes the compact JWS of claims with the active key of alg.
func (m *Identity) signWith(ctx context.Context, alg string, claims []byte, typ string) (string, error) {
	if !m.provider() {
		return "", errNoProvider
	}
	if !slices.Contains(m.algs(), alg) {
		return "", ErrNoSigningKey
	}
	var kid string // the kid alone by SQL: the private key is read through core (readKeys), never by SQL
	err := m.serializable(ctx, true, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kid FROM signing_keys WHERE alg = $1 AND status = 'active' AND deleted_at IS NULL`, alg).Scan(&kid)
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", ErrNoSigningKey
	case err != nil:
		return "", err
	}
	p, ok := m.opened.Load(kid)
	if !ok { // a key another instance made: opened once, through core
		keys, err := m.readKeys(ctx, alg, signingKeyStatusActive)
		if err != nil {
			return "", err
		}
		for _, k := range keys {
			m.opened.Store(k.KID, k)
		}
		if p, ok = m.opened.Load(kid); !ok {
			return "", ErrNoSigningKey // rotated between the two reads: the next call signs with the new one
		}
	}
	return p.(*jose.Private).Sign(claims, typ)
}

// userinfo is GET and POST /userinfo (OpenID Core 5.3): the claims of the user an access token of a client was issued for. The routes
// (userinfo, userinfo_post) are behind the token and their scope, which Verify gives a token that holds openid, so it takes a token that z0 verified:
// the token must be a client's (a login's token is not an OpenID access token) and carry the scope openid. sub is always there and is the sub of
// the ID token; email and email_verified come with the scope email. The module keeps no profile claim, so it grants no scope profile.
func (m *Identity) userinfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := z0.PrincipalFrom(r.Context())
	if ok && fromClient(p) {
		id, _ := p.Claims["client_id"].(string)
		if _, err := m.readable(w, r, id); err != nil { // the answer goes out and no script of another origin reads it; the cause goes to the log only
			slog.Error("identity: the origins of the client could not be read for /userinfo", "client_id", id, "error", err)
		}
	}
	switch {
	case !ok:
		w.Header().Set("WWW-Authenticate", "Bearer") // RFC 6750 3.1: no token, no error code
		problem(w, http.StatusUnauthorized, "unauthorized", "an access token is needed", 0)
		return
	case p.Claims["token_kind"] != tokenKindAccess || !fromClient(p) || !slices.Contains(p.Scopes, "openid"):
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="openid"`)
		problem(w, http.StatusForbidden, "insufficient_scope", "the token was not issued for the scope openid", 0)
		return
	}
	var email string // z0 checked the token, and a token of a disabled or deleted user does not verify: the row is read for its address only
	var verified bool
	err := m.pool.QueryRow(r.Context(), `SELECT email, email_verified_at IS NOT NULL FROM users WHERE id = $1::uuid`, p.Actor).Scan(&email, &verified)
	if err != nil { // a token that verified names a user that exists: no row is a fault, not a refusal
		busy(w, "the user could not be read", err)
		return
	}
	out := map[string]any{"sub": p.Actor}
	if slices.Contains(p.Scopes, "email") {
		out["email"], out["email_verified"] = email, verified
	}
	writeJSON(w, http.StatusOK, out)
}
