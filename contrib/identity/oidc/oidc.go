// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package oidc makes a [z0.Verifier] of the tokens of an OpenID Connect provider (Keycloak, Auth0, Entra, Google, ZITADEL, Dex ...):
// the signature is checked against the key set of the provider, then the issuer, the expiry and the subject. It uses the standard
// library and the JOSE reader of contrib/identity, no third party. The audience is not its business: z0 compares the Principal.Audience it
// returns with the audience of the path (see [z0.WithAuth]); [WithAudience] asks for one more.
package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

const maxBody = 1 << 20 // bytes of one discovery document or key set

// An Option changes how [New] verifies.
type Option func(*config)

type config struct {
	jwks     string
	algs     []string
	skew     time.Duration
	refresh  time.Duration
	maxAge   time.Duration
	client   *http.Client
	audience string
	typ      string
	typSet   bool
	idTokens bool
	claims   func(map[string]any, z0.Principal) (z0.Principal, error)
	kindName string
	now      func() time.Time
	login    *loginClient // WithLoginClient: nil without it
}

// loginClient is the app's login client at the issuer (WithLoginClient): its id and the claim that names it there, "" for azp and client_id only.
type loginClient struct {
	id     string
	claims []string
}

// WithJWKS gives the address of the key set of a provider that has no discovery document: New then makes no request.
func WithJWKS(url string) Option { return func(c *config) { c.jwks = url } }

// WithAlgorithms replaces the signature algorithms a token may use (default RS256, ES256 and EdDSA). Only the asymmetric ones of
// RFC 7518 are known: RS256 RS384 RS512 ES256 ES384 ES512 PS256 PS384 PS512 EdDSA. "none" and HS256 ... are refused by New.
func WithAlgorithms(algs ...string) Option { return func(c *config) { c.algs = algs } }

// MaxClockSkew is the most [WithClockSkew] allows: a token is taken until its exp plus the skew.
const MaxClockSkew = 5 * time.Minute

// WithClockSkew is how much the clock of the provider may differ from this one for exp and nbf (default 30 s, at most [MaxClockSkew]: 5 minutes).
func WithClockSkew(d time.Duration) Option { return func(c *config) { c.skew = d } }

// WithKeyRefresh is the least time between two requests for the key set (default 10 s; 0 asks for no limit). A token of a key
// that is not in the set makes one request, and a client that sends random key ids must not make one per request; a key that
// rotates in is found at the first token after this time.
func WithKeyRefresh(d time.Duration) Option { return func(c *config) { c.refresh = d } }

// WithKeyMaxAge is how long a key set that was read is trusted without being read again (default 1 hour; zero or less is refused). A
// token a cached key verifies is accepted at once, so a key the provider removed would be accepted until a token with an unknown key id
// came; when the set is older than this the next token makes the request first (under the limit of [WithKeyRefresh]). A request that
// fails leaves the old set in use and is tried again at the refresh interval: the window of a removed key is the max age, and an
// outage of the provider does not refuse tokens.
func WithKeyMaxAge(d time.Duration) Option { return func(c *config) { c.maxAge = d } }

// WithHTTPClient is the client that fetches the discovery document and the key set (default: a timeout of 10 s). It is
// copied, never changed; a response over 1 MiB is an error.
func WithHTTPClient(hc *http.Client) Option { return func(c *config) { c.client = hc } }

// WithAudience also refuses a token whose aud does not hold audience. Optional: z0 compares the audience of the path anyway.
func WithAudience(audience string) Option { return func(c *config) { c.audience = audience } }

// WithRequireTokenType refuses a token whose JWS header typ is not typ (case-insensitive, "application/" optional, an absent typ refused):
// WithRequireTokenType("at+jwt") is the check of RFC 9068 section 4, for a provider that issues its access tokens that way (Auth0 with the
// RFC 9068 profile, Keycloak with "Use at+jwt as access token header type", ZITADEL). Without it a token whose typ is absent, JWT or
// at+jwt passes, and one of logout+jwt, secevent+jwt, refresh+jwt, dpop+jwt and id_token+jwt is refused.
func WithRequireTokenType(typ string) Option { return func(c *config) { c.typ, c.typSet = typ, true } }

// WithIDTokens lets through what looks like an ID token (a nonce, at_hash or c_hash claim and no scope, or the typ id_token+jwt), which
// is refused by default. Use it for an IdP whose ID tokens are told so (the typ id_token+jwt, or a nonce, at_hash or c_hash: Google, Apple,
// Microsoft), and only where that IdP gives no JWT access token for the API: OpenID Connect and RFC 9700 advise against an ID token as a
// bearer token. It needs [WithAudience] (the client id), since the aud of an ID token names the client it was issued to and the check runs
// on the token's own aud, before any [WithClaims] mapper can replace it, and [WithLoginClient]: New refuses it without either. Such an ID
// token with no azp, no client_id, no declared claim and no appid or cid, whose one aud is the login client, is taken as issued to the
// login client (judged by the rows alone): turn the option on only for a provider that signs no access token of that shape.
func WithIDTokens() Option { return func(c *config) { c.idTokens = true } }

// WithLoginClient names the app's own login client at this issuer: a token issued to it is the person's own login, judged by the rows
// alone, and every other token of the issuer is held to its scopes (Principal.CheckScopes): it passes an operation only when it holds that
// operation's name. The client a token was issued to is read from its signed claims, before any [WithClaims] mapper runs: claim, when given
// (the one the IdP names the client with, from its documentation: Okta cid, Entra v1 appid), azp and client_id (RFC 9068 2.2). Each of them that
// is present must be a string naming id, and one must be; with none present, only an ID token under [WithIDTokens] whose one aud is id, and
// which carries no appid or cid. A claim that is not a string (null included), two that disagree or none at all: checked. Never aud membership,
// the kind claim or the scopes. claim cannot be a registered or protocol claim (iss, sub, aud, exp, nbf, iat, jti, azp, client_id, scope,
// scp, nonce, at_hash, c_hash) nor the [WithKindClaim] name, and an empty id or claim is refused by New, as is more than one claim.
//
// The exemption assumes every token naming the client came from a person's interactive login, so harden the client at the IdP: a
// confidential one, or a web client with https redirects only; no client_credentials grant (a service account), no device grant, no password
// grant, no token exchange into it, no webOrigins wildcard; never a CLI or an MCP client; one per surface. A native app asks its IdP for the
// API's scopes instead (a custom-scheme redirect proves nothing, RFC 8252 8.6). Without the option every token of the issuer is checked.
func WithLoginClient(id string, claim ...string) Option {
	return func(c *config) { c.login = &loginClient{id: id, claims: claim} }
}

// notClientClaims are the claims [WithLoginClient] cannot declare as the one naming the client: registered and protocol claims. Declaring aud
// would exempt any token whose one aud is the login client.
var notClientClaims = []string{"iss", "sub", "aud", "exp", "nbf", "iat", "jti", "azp", "client_id", "scope", "scp", "nonce", "at_hash", "c_hash"}

// WithKindClaim names the claim that says what kind of caller a token is: its string value "person", "agent" or "service" gives the
// Principal that Kind (z0.ParseKind). Without the option, a missing claim, a value that is not a string or any other word ("system" included), the kind is z0.KindUnknown,
// which is never a person: a rule that needs a person refuses it until the app maps the claim. WithClaims runs after and may set the kind
// as it likes (Experimental).
func WithKindClaim(name string) Option { return func(c *config) { c.kindName = name } }

// WithClaims is the one place for what is specific to a provider: it gets the whole claim set and the Principal that New made of it
// (Actor, Scopes, Audience and Claims) and returns the one to use, for instance Scopes from Keycloak's realm_access.roles. An error
// refuses the token (z0.ErrInvalidToken). It must not change the maps it is given.
func WithClaims(f func(claims map[string]any, p z0.Principal) (z0.Principal, error)) Option {
	return func(c *config) { c.claims = f }
}

// New discovers the provider at issuer (its /.well-known/openid-configuration, whose issuer must be issuer exactly) or, with
// [WithJWKS], takes its key set from the address given, and returns the Verifier. issuer must be what the tokens hold in iss, to the
// last character (a trailing slash too). It is https, or http on localhost. The Verifier is safe for concurrent use.
//
// A token it refuses (a bad signature, algorithm, issuer, expiry, not a JWT) is an error that wraps [z0.ErrInvalidToken]; its text
// never holds the token or a claim. A key set that cannot be fetched is an error that does not, so that z0 answers 503, not 401.
// An opaque access token is not a JWT and is refused: it needs introspection (RFC 7662), which this package does not do.
func New(ctx context.Context, issuer string, opts ...Option) (z0.Verifier, error) {
	c := config{algs: []string{"RS256", "ES256", "EdDSA"}, skew: 30 * time.Second, refresh: 10 * time.Second, maxAge: time.Hour, now: time.Now}
	for _, o := range opts {
		o(&c)
	}
	switch {
	case c.skew < 0 || c.skew > MaxClockSkew:
		return nil, errors.New("oidc: the clock skew is from 0 to 5 minutes")
	case c.refresh < 0:
		return nil, errors.New("oidc: the key refresh time is not negative")
	case c.maxAge <= 0:
		return nil, errors.New("oidc: the key max age is positive")
	case c.typSet && strings.TrimSpace(c.typ) == "":
		return nil, errors.New("oidc: WithRequireTokenType needs a type, such as at+jwt")
	case len(c.algs) == 0:
		return nil, errors.New("oidc: no signature algorithm")
	case c.idTokens && c.audience == "":
		// An ID token's aud is the client it was issued to: with no WithAudience a token minted for ANY client of the provider passes (OIDC Core 3.1.3.7, RFC 8725 3.9).
		return nil, errors.New("oidc: WithIDTokens needs WithAudience(the client id)")
	case c.idTokens && c.login == nil:
		// every token is checked without a login client, and an ID token holds no scope of the API: each call would be refused
		return nil, errors.New("oidc: WithIDTokens needs WithLoginClient(the client id)")
	}
	if err := c.login.check(c.kindName); err != nil {
		return nil, err
	}
	known := []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512", "EdDSA"}
	for _, a := range c.algs {
		if !slices.Contains(known, a) {
			return nil, fmt.Errorf("oidc: algorithm %q is not allowed (asymmetric ones only: %s)", a, strings.Join(known, " "))
		}
	}
	c.algs = slices.Clone(c.algs) // the caller's slice stays the caller's
	if err := secure(issuer); err != nil {
		return nil, fmt.Errorf("oidc: issuer: %w", err)
	}

	hc := &http.Client{Timeout: 10 * time.Second}
	if c.client != nil {
		hc = c.client
	}
	disc, keys := *hc, *hc
	// A redirect would take the address out of the rule of secure (another scheme, another host) and the keys of there would be trusted.
	disc.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("oidc: the discovery address redirects") }
	keys.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("oidc: the key set address redirects") }

	jwks := c.jwks
	if jwks == "" {
		var err error
		if jwks, err = discover(ctx, &disc, issuer); err != nil {
			return nil, fmt.Errorf("oidc: discovery of %s: %w", issuer, err)
		}
	}
	if err := secure(jwks); err != nil {
		return nil, fmt.Errorf("oidc: key set address: %w", clipped{err})
	}
	v := &verifier{c: c, issuer: issuer, keys: &remote{url: jwks, client: &keys, algs: c.algs, every: c.refresh, maxAge: c.maxAge, now: c.now}}
	return v.verify, nil
}

// check refuses a login client with no id, or whose declared claim is empty, one of several, a registered or protocol claim, or the kind
// claim (kind, "" without WithKindClaim). A nil one is no option.
func (l *loginClient) check(kind string) error {
	switch {
	case l == nil:
		return nil
	case l.id == "":
		return errors.New("oidc: WithLoginClient needs the client id")
	case len(l.claims) > 1:
		return errors.New("oidc: WithLoginClient takes one claim that names the client")
	case len(l.claims) == 0:
		return nil
	}
	switch n := l.claims[0]; {
	case n == "":
		return errors.New("oidc: WithLoginClient: the claim that names the client is not empty")
	case slices.Contains(notClientClaims, n) || n == kind:
		return fmt.Errorf("oidc: WithLoginClient: %q is a registered or protocol claim, not one that names the client (Okta cid, Entra v1 appid)", n)
	}
	return nil
}

// discover asks the issuer for its discovery document (OpenID Connect Discovery section 4), whose issuer must be issuer exactly, and
// returns its jwks_uri.
func discover(ctx context.Context, hc *http.Client, issuer string) (string, error) {
	b, err := get(ctx, hc, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration")
	if err != nil {
		return "", err
	}
	var doc struct {
		Issuer string `json:"issuer"`
		JWKS   string `json:"jwks_uri"`
	}
	switch err := json.Unmarshal(b, &doc); {
	case err != nil:
		return "", errors.New("the document is not JSON")
	case doc.Issuer != issuer:
		return "", clipped{fmt.Errorf("the document is of the issuer %q", doc.Issuer)}
	case doc.JWKS == "":
		return "", errors.New("the document has no jwks_uri")
	}
	return doc.JWKS, nil
}

// secure refuses an address that is not https, or http on a loopback host (the same rule as the resource of z0.WithAuth).
func secure(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return errors.New("not an address")
	}
	if h := u.Hostname(); u.Scheme != "https" && (u.Scheme != "http" || (h != "localhost" && h != "127.0.0.1" && h != "::1")) {
		return errors.New("must be https (http only on localhost, 127.0.0.1 or ::1)")
	}
	return nil
}

type verifier struct {
	c      config
	issuer string
	keys   *remote
}

// clipped is an error whose text may hold much of what the provider answered: the text is cut, the chain is kept.
type clipped struct{ err error }

func (e clipped) Error() string {
	if s := e.err.Error(); len(s) > 200 {
		return strings.ToValidUTF8(s[:200], "") + "..."
	}
	return e.err.Error()
}
func (e clipped) Unwrap() error { return e.err }

// bad is a token that is refused; reason is a fixed word, never a part of the token.
func bad(reason string) (z0.Principal, error) {
	return z0.Principal{}, fmt.Errorf("%w: %s", z0.ErrInvalidToken, reason)
}

func (v *verifier) verify(ctx context.Context, raw string) (z0.Principal, error) {
	if len(raw) > jose.MaxForeignToken {
		return bad("too long")
	}
	// The algorithm and the type are checked before any key is looked at: what is not a token of ours never makes a request.
	h, err := jose.ParseHeader(raw, v.c.algs)
	if err != nil {
		return bad("not a JWT, or an algorithm that is not allowed")
	}
	// cty JWT says the payload is another token (RFC 7519 section 5.2), which this package does not open.
	if !v.typeOK(h.Typ) || nested(h.Cty) {
		return bad("the token type is not an access token")
	}
	payload, err := v.keys.verify(ctx, raw)
	switch {
	case errors.Is(err, errNoMatch):
		return bad("no key of the provider verifies the signature")
	case err != nil: // the key set could not be had: not a verdict on the token
		return z0.Principal{}, fmt.Errorf("oidc: key set: %w", err)
	}
	return v.principal(payload, typName(h.Typ))
}

// typName is the typ of a JWS header in lower case without "application/", "" when absent or not a string.
func typName(h any) string {
	typ, _ := h.(string)
	return strings.TrimPrefix(strings.ToLower(typ), "application/")
}

// nested is a cty header member that names a JWT, or one that is not a string.
func nested(h any) bool {
	cty, isString := h.(string)
	return h != nil && (!isString || strings.TrimPrefix(strings.ToLower(cty), "application/") == "jwt")
}

// notAccess are the typ values (lower case, without "application/") of tokens that are not access tokens.
var notAccess = []string{"logout+jwt", "secevent+jwt", "refresh+jwt", "dpop+jwt"}

// typeOK is the typ of the JWS header (nil when absent): with WithRequireTokenType the one asked for, else anything but another kind of token.
func (v *verifier) typeOK(h any) bool {
	if _, isString := h.(string); h != nil && !isString {
		return false
	}
	typ := typName(h)
	if v.c.typ != "" {
		return typ == strings.TrimPrefix(strings.ToLower(v.c.typ), "application/")
	}
	return !slices.Contains(notAccess, typ) && (typ != "id_token+jwt" || v.c.idTokens)
}
