// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package oidc makes a [z0.Verifier] of the tokens of an OpenID Connect provider (Keycloak, Auth0, Entra, Google, ZITADEL, Dex ...):
// the signature is checked against the key set of the provider, then the issuer, the expiry and the subject. It lives in a module of
// its own so that z0 does not depend on a JOSE library. The audience is not its business: z0 compares the Principal.Audience it
// returns with the audience of the path (see [z0.WithAuth]); [WithAudience] asks for one more.
//
// Deprecated: use github.com/agentum-cloud/z0/contrib/identity/oidc.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
	goidc "github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
)

const (
	maxToken = 16 << 10 // bytes; z0 itself refuses a header over 8 KiB
	maxBody  = 1 << 20  // bytes of one discovery document or key set
)

// An Option changes how [New] verifies.
type Option func(*config)

type config struct {
	jwks     string
	algs     []string
	skew     time.Duration
	refresh  time.Duration
	client   *http.Client
	audience string
	prefix   string
	typ      string
	typSet   bool
	idTokens bool
	claims   func(map[string]any, z0.Principal) (z0.Principal, error)
	kindName string
	now      func() time.Time
}

// WithJWKS gives the address of the key set of a provider that has no discovery document: New then makes no request.
func WithJWKS(url string) Option { return func(c *config) { c.jwks = url } }

// WithAlgorithms replaces the signature algorithms a token may use (default RS256, ES256 and EdDSA). Only the asymmetric ones of
// RFC 7518 are known: RS256 RS384 RS512 ES256 ES384 ES512 PS256 PS384 PS512 EdDSA. "none" and HS256 ... are refused by New.
func WithAlgorithms(algs ...string) Option { return func(c *config) { c.algs = algs } }

// WithClockSkew is how much the clock of the provider may differ from this one for exp and nbf (default 30 s, at most 5 minutes).
func WithClockSkew(d time.Duration) Option { return func(c *config) { c.skew = d } }

// WithKeyRefresh is the least time between two requests for the key set (default 10 s; 0 asks for no limit). A token of a key
// that is not in the set makes one request, and a client that sends random key ids must not make one per request; a key that
// rotates in is found at the first token after this time.
func WithKeyRefresh(d time.Duration) Option { return func(c *config) { c.refresh = d } }

// WithHTTPClient is the client that fetches the discovery document and the key set (default: a timeout of 10 s). Its Transport is
// wrapped, never changed; a response over 1 MiB is an error.
func WithHTTPClient(hc *http.Client) Option { return func(c *config) { c.client = hc } }

// WithAudience also refuses a token whose aud does not hold audience. Optional: z0 compares the audience of the path anyway.
func WithAudience(audience string) Option { return func(c *config) { c.audience = audience } }

// WithActorPrefix puts prefix before the sub in Principal.Actor, so that the sub of two issuers cannot clash: the first issuer of an
// application keeps the bare sub, the others get a prefix such as "google:".
func WithActorPrefix(prefix string) Option { return func(c *config) { c.prefix = prefix } }

// WithRequireTokenType refuses a token whose JWS header typ is not typ (case-insensitive, "application/" optional, an absent typ refused):
// WithRequireTokenType("at+jwt") is the check of RFC 9068 section 4, for a provider that issues its access tokens that way (Auth0 with the
// RFC 9068 profile, Keycloak with "Use at+jwt as access token header type", ZITADEL). Without it a token whose typ is absent, JWT or
// at+jwt passes, and one of logout+jwt, secevent+jwt, refresh+jwt, dpop+jwt and id_token+jwt is refused.
func WithRequireTokenType(typ string) Option { return func(c *config) { c.typ, c.typSet = typ, true } }

// WithIDTokens lets through what looks like an ID token (a nonce, at_hash or c_hash claim and no scope, or the typ id_token+jwt), which
// is refused by default: for a provider whose tokens for an API are ID tokens, Google's.
func WithIDTokens() Option { return func(c *config) { c.idTokens = true } }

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
	c := config{algs: []string{"RS256", "ES256", "EdDSA"}, skew: 30 * time.Second, refresh: 10 * time.Second, now: time.Now}
	for _, o := range opts {
		o(&c)
	}
	switch {
	case c.skew < 0 || c.skew > 5*time.Minute:
		return nil, errors.New("oidc: the clock skew is from 0 to 5 minutes")
	case c.refresh < 0:
		return nil, errors.New("oidc: the key refresh time is not negative")
	case c.typSet && strings.TrimSpace(c.typ) == "":
		return nil, errors.New("oidc: WithRequireTokenType needs a type, such as at+jwt")
	case len(c.algs) == 0:
		return nil, errors.New("oidc: no signature algorithm")
	}
	known := []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512", "EdDSA"}
	algs := make([]jose.SignatureAlgorithm, len(c.algs))
	for i, a := range c.algs {
		if !slices.Contains(known, a) {
			return nil, fmt.Errorf("oidc: algorithm %q is not allowed (asymmetric ones only: %s)", a, strings.Join(known, " "))
		}
		algs[i] = jose.SignatureAlgorithm(a)
	}
	if err := secure(issuer); err != nil {
		return nil, fmt.Errorf("oidc: issuer: %w", err)
	}

	hc, base := &http.Client{Timeout: 10 * time.Second}, http.DefaultTransport
	if c.client != nil {
		hc = c.client
		if hc.Transport != nil {
			base = hc.Transport
		}
	}
	capped := capBody{base}
	disc, keys := *hc, *hc
	// A redirect would take the address out of the rule of secure (another scheme, another host) and the keys of there would be trusted.
	disc.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("oidc: the discovery address redirects") }
	keys.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("oidc: the key set address redirects") }
	disc.Transport = capped
	g := &gate{base: capped, every: c.refresh, now: c.now, algs: algs}
	keys.Transport = g

	jwks := c.jwks
	if jwks == "" {
		p, err := goidc.NewProvider(goidc.ClientContext(ctx, &disc), issuer)
		if err != nil {
			return nil, fmt.Errorf("oidc: discovery of %s: %w", issuer, clipped{err})
		}
		var doc struct {
			JWKS string `json:"jwks_uri"`
		}
		if err := p.Claims(&doc); err != nil || doc.JWKS == "" {
			return nil, fmt.Errorf("oidc: the discovery document of %s has no jwks_uri", issuer)
		}
		jwks = doc.JWKS
	}
	if err := secure(jwks); err != nil {
		return nil, fmt.Errorf("oidc: key set address: %w", err)
	}
	v := &verifier{c: c, issuer: issuer, algs: algs, gate: g, keys: goidc.NewRemoteKeySet(goidc.ClientContext(ctx, &keys), jwks)}
	return v.verify, nil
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
	algs   []jose.SignatureAlgorithm
	gate   *gate
	keys   goidc.KeySet
}

// clipped is an error of go-oidc whose text may hold up to 1 MiB of what the provider answered: the text is cut, the chain is kept.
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
	if len(raw) > maxToken {
		return bad("too long")
	}
	// The algorithm is checked here, before any key is looked at: the key set of go-oidc knows every asymmetric one.
	jws, err := jose.ParseSignedCompact(raw, v.algs)
	if err != nil {
		return bad("not a JWT, or an algorithm that is not allowed")
	}
	if !v.typeOK(jws.Signatures[0].Header.ExtraHeaders[jose.HeaderType]) {
		return bad("the token type is not an access token")
	}
	payload, err := v.keys.VerifySignature(ctx, raw)
	if errors.Is(err, errThrottled) { // the keys arrived between the cache and the fetch of a request: look again
		payload, err = v.keys.VerifySignature(ctx, raw)
	}
	// go-oidc says "no key verifies" with a plain errors.New and wraps nothing else the same way, so the text is all there is to tell a
	// bad signature from an outage. The version is pinned in go.mod and TestAnOutageIsNotAnInvalidToken and TestUnknownKeyRefreshIsLimited
	// fail when a new text turns the one into the other.
	switch {
	case err == nil:
	case v.gate.failure() != nil && err.Error() == "failed to verify id token signature":
		// the provider's last answer held no key it could sign with: its problem, not the token's
		return z0.Principal{}, fmt.Errorf("oidc: key set: %w", v.gate.failure())
	case errors.Is(err, errThrottled), err.Error() == "failed to verify id token signature":
		return bad("no key of the provider verifies the signature")
	default: // the key set could not be had: not a verdict on the token
		if ctx.Err() == nil {
			v.gate.fail(err)
		}
		return z0.Principal{}, fmt.Errorf("oidc: key set: %w", clipped{err})
	}
	return v.principal(payload)
}

// notAccess are the typ values (lower case, without "application/") of tokens that are not access tokens.
var notAccess = []string{"logout+jwt", "secevent+jwt", "refresh+jwt", "dpop+jwt"}

// typeOK is the typ of the JWS header (nil when absent): with WithRequireTokenType the one asked for, else anything but another kind of token.
func (v *verifier) typeOK(h any) bool {
	typ, isString := h.(string)
	if h != nil && !isString {
		return false
	}
	typ = strings.TrimPrefix(strings.ToLower(typ), "application/")
	if v.c.typ != "" {
		return typ == strings.TrimPrefix(strings.ToLower(v.c.typ), "application/")
	}
	return !slices.Contains(notAccess, typ) && (typ != "id_token+jwt" || v.c.idTokens)
}
