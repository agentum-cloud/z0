// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Principal is who a verified token says is acting. Actor is what [WithActor] gets: never empty, valid text. When an AI agent acts for
// a person, Actor is the person and Claims["via"], a string, names the agent: a resource that keeps its writers records both (Experimental). Scopes are the scopes
// of the token, which z0 carries: a [Rule] reads them with [PrincipalFrom] and must deny when the scope it needs is missing, and z0
// checks them itself against the names of the schema ([Scopes]) only when [WithScopeCheck] is on or CheckScopes is true (Experimental).
// CheckScopes is for a verifier whose tokens carry the names the schema derives, as the identity module's do; a token of an outside IdP
// leaves it false, since its own scope names would refuse every request. Audience is what the token was issued for; z0 requires its own
// address in it. Claims is what else the verifier keeps.
type Principal struct {
	Actor       string
	Scopes      []string
	Audience    []string
	Claims      map[string]any
	CheckScopes bool
}

// A Verifier says who holds token, which is only its text (the request is not given). It returns an error that wraps
// [ErrInvalidToken] for a token it refuses (expired, forged, for another issuer); the request answers 401. Any other error, a
// context error included, means it could not decide (its key set did not answer): the request answers 503 and is never let
// through as anonymous. A panic answers 500. The Principal it returns for a token it accepts must name the audiences of the token:
// see [WithAuth]. It runs on every request and must be safe for concurrent use; it checks the signature, the issuer and the expiry
// itself, z0 keeps no clock for it.
type Verifier func(ctx context.Context, token string) (Principal, error)

// ErrInvalidToken is what a [Verifier] returns, or wraps, for a token it refuses: the request answers 401 invalid_token.
var ErrInvalidToken = errors.New("invalid token")

type principalKey struct{}

// PrincipalFrom returns the [Principal] that the verifier of [WithAuth] gave the request ctx belongs to; false on a public path and
// in an App without WithAuth.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithAuth makes z0 an OAuth resource server: every path but the public ones needs "Authorization: Bearer <token>", which verify
// decides on. It has no login, no user store and no token issuing: an authorization server (an IdP) issues the tokens, issuers are
// the ones that do, and verify checks them.
//
// resource is the public address of the service, such as https://api.example.com: no trailing slash, https (http only on a loopback
// host, for local development). A token must name it in Principal.Audience, or <resource>/mcp for the path /mcp exactly (RFC 8707:
// a token for the API is refused on /mcp and the reverse; the compare is equality, once a trailing slash is cut from each side).
// New and Run refuse (exit 2) an empty resource, one that is not in canonical form (as an IdP writes it in an audience: lower-case
// scheme and host, no :443), an issuer that is not, a nil verify, no issuer and a second WithAuth.
//
// The pipeline runs inside the Host and Origin check and the 30 second deadline, before every [WithMiddleware] function (which
// sees the [Principal], and may call [WithActor] again: then its actor wins). The public paths, compared to the path of the request
// exactly (no prefix, no case folding, no cleaning), are /healthz, /_explorer (the page: what it fetches is not public) and the two
// metadata documents of RFC 9728 at /.well-known/oauth-protected-resource and /.well-known/oauth-protected-resource/mcp, which
// answer from resource and issuers, never from the Host. A public path runs with no verifier call and no Authorization header
// (a token sent to it is ignored). /openapi.json is not public.
//
// The header is read as RFC 6750 says: one Authorization line, the scheme Bearer in any case, one or more spaces, a token of at
// most 8192 bytes made of the characters of a b64token; the URL and cookies are never read. No header, or another scheme, answers
// 401 with WWW-Authenticate: Bearer resource_metadata="...". A header that is not one Bearer token answers 400 invalid_header. A
// token verify refuses, or whose Audience lacks the address of the path, answers 401 invalid_token. A verifier that fails, or is
// not done at the deadline, answers 503 with Retry-After; one that panics, or accepts a token with an empty or invalid actor,
// answers 500, and the log (error level) never holds the token. Every answer is a problem with Cache-Control: no-store; the 401
// ones have the code unauthorized.
//
// On success the handlers see the actor of the principal ([WithActor]), the principal ([PrincipalFrom]) and no Authorization
// header. /mcp keeps no session, so the hop of its tools to the API carries the same actor and principal.
//
// With no [Rule] declared, every holder of a token can read and delete every record: Run warns on stderr.
func WithAuth(resource string, verify Verifier, issuers ...string) Option {
	return func(c *config) {
		c.auth, c.auths = &authConfig{resource: resource, verify: verify, issuers: issuers}, c.auths+1
	}
}

type authConfig struct {
	resource string
	verify   Verifier
	issuers  []string
	check    bool // WithScopeCheck: every token is checked, not only those whose Principal.CheckScopes is true
	anon     bool // WithAnonymous: a request with no Authorization header is a visitor (not on /mcp)
}

const (
	wellKnown = "/.well-known/oauth-protected-resource"
	maxToken  = 8192 // bytes: z0's limit against header abuse, below the 1 MiB of net/http
)

// WithAnonymous lets a request with no Authorization header reach the reads that a resource names in its method Public() []z0.Op
// (OpGet, OpList): the visitor. Both keys are needed, this option and the method; the rule of the resource still decides which
// records, and sees Request.Anonymous true, Actor "" and no [Principal]. It needs [WithAuth]. Everything else answers 401 with the
// challenge of WithAuth: a write, /batch, /mcp, a read of a resource with no Public, include_deleted (400) and Idempotency-Key
// (400). A request WITH an Authorization header is never a visitor: a refused token is 401, a verifier that cannot judge is 503.
// An answer to a request with a header is Cache-Control private, no-cache and Vary: Authorization. Experimental.
func WithAnonymous() Option { return func(c *config) { c.anon = true } }

// anonErr is the declaration error of WithAnonymous, nil when it was not given or is right.
func (c config) anonErr(rs []model.Resource) error {
	switch {
	case !c.anon:
		return nil
	case c.auths == 0:
		return errors.New("WithAnonymous needs WithAuth: a visitor is a request with no token, in an app that asks for one")
	case !slices.ContainsFunc(rs, func(r model.Resource) bool { return len(r.Public) > 0 }):
		return errors.New("WithAnonymous is given and no resource declares Public(): name the reads a visitor may make, or drop the option")
	}
	return nil
}

// authErr is the declaration error of WithAuth, nil when it was not given or is right.
func (c config) authErr() error {
	if c.auths == 0 {
		return nil
	}
	a := c.auth
	switch {
	case c.auths > 1:
		return errors.New("WithAuth is given twice")
	case a.resource == "":
		return errors.New("WithAuth is given an empty resource: give the public address of the service, such as https://api.example.com")
	case strings.HasSuffix(a.resource, "/"):
		return fmt.Errorf("WithAuth: the resource %q ends in a slash: the audience of /mcp would be %q", a.resource, a.resource+"/mcp")
	case !canonicalURL(a.resource):
		return fmt.Errorf("WithAuth: the resource %q is not an absolute https URL in canonical form: lower-case scheme and host, no default port (:443), no query or fragment (http is allowed for localhost, 127.0.0.1 and ::1)", a.resource)
	case a.verify == nil:
		return errors.New("WithAuth is given a nil verifier")
	case len(a.issuers) == 0:
		return errors.New("WithAuth needs at least one issuer, the address of the authorization server that issues the tokens")
	}
	for _, i := range a.issuers {
		if !canonicalURL(i) {
			return fmt.Errorf("WithAuth: the issuer %q is not an absolute https URL in canonical form: lower-case scheme and host, no default port, no query or fragment (http is allowed for localhost, 127.0.0.1 and ::1)", i)
		}
	}
	return nil
}

// canonicalURL says s is an absolute https URL (http on a loopback host) written as an IdP writes it in an audience or an issuer:
// scheme and host in lower case, no default port, no userinfo, query or fragment, only printable ASCII without a quote or backslash.
func canonicalURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(s, "?#") || u.Host != strings.ToLower(u.Host) ||
		strings.IndexFunc(s, func(r rune) bool { return r <= ' ' || r >= 0x7f || r == '"' || r == '\\' }) >= 0 ||
		!strings.HasPrefix(s, u.Scheme+"://") {
		return false
	}
	switch u.Scheme {
	case "https":
		return u.Port() != "443"
	case "http":
		return loopback(u.Hostname()) && u.Port() != "80"
	}
	return false
}

func loopback(host string) bool { return host == "localhost" || net.ParseIP(host).IsLoopback() }

// warnNoPolicy says on w that no resource has a rule while WithAuth is on: a token then opens everything.
func warnNoPolicy(rs []model.Resource, w io.Writer) {
	if !slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Policy != nil }) {
		_, _ = fmt.Fprintln(w, "z0: warning: WithAuth without a policy: every holder of a token can read and delete every record")
	}
}

// header says what the Authorization headers of a request hold.
type header int

const (
	absent    header = iota // none, or another scheme: 401 without an error
	malformed               // 400
	bearer                  // one token
)

// readHeader reads the values of the Authorization headers (see WithAuth). The ends of the value are trimmed, so HTTP/1 and
// HTTP/2 agree; the scheme is what precedes the first space, compared in ASCII (no letter of "bearer" has another case
// folding), and the token follows one or more spaces, nothing else.
func readHeader(values []string) (string, header) {
	switch len(values) {
	case 0:
		return "", absent
	case 1:
	default:
		return "", malformed
	}
	scheme, rest, _ := strings.Cut(textproto.TrimString(values[0]), " ")
	if !strings.EqualFold(scheme, "bearer") {
		return "", absent
	}
	token := strings.TrimLeft(rest, " ")
	if !b64token(token) {
		return "", malformed
	}
	return token, bearer
}

// b64token says t is 1*(ALPHA / DIGIT / "-" / "." / "_" / "~" / "+" / "/") *"=" (RFC 6750 §2.1) and at most maxToken long.
func b64token(t string) bool {
	body := strings.TrimRight(t, "=")
	return len(t) <= maxToken && body != "" && strings.IndexFunc(body, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("-._~+/", r)
	}) < 0
}

// errPanic is what call wraps for a verifier that panicked.
var errPanic = errors.New("verifier panic")

// call runs the verifier on a goroutine of its own, so that a panic is caught and a verifier that does not look at ctx cannot hold
// the request past its deadline.
// ponytail: such a verifier keeps its goroutine until it returns; a limit of concurrent verifications when one hangs in practice.
func (a authConfig) call(ctx context.Context, token string) (Principal, error) {
	type result struct {
		p   Principal
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- result{err: fmt.Errorf("%w: %v", errPanic, v)}
			}
		}()
		p, err := a.verify(ctx, token)
		done <- result{p, err}
	}()
	select {
	case r := <-done:
		return r.p, r.err
	case <-ctx.Done():
		return Principal{}, ctx.Err()
	}
}

// admit asks the verifier about token and checks its answer against aud, the audience of the path: the principal and 0 when it is
// accepted, else the status of the refusal (401, 503 or 500). Nothing it logs holds the token.
func (a authConfig) admit(ctx context.Context, token, aud string) (Principal, int) {
	p, err := a.call(ctx, token)
	switch {
	case errors.Is(err, ErrInvalidToken):
		return p, http.StatusUnauthorized
	case err != nil:
		if !errors.Is(err, context.Canceled) { // the client went away, nothing to look into
			slog.ErrorContext(ctx, "z0: verifier failed", "error", strings.ReplaceAll(err.Error(), token, "[token]"))
		}
		if errors.Is(err, errPanic) {
			return p, http.StatusInternalServerError
		}
		return p, http.StatusServiceUnavailable
	case p.Actor == "" || !utf8.ValidString(p.Actor) || strings.ContainsRune(p.Actor, 0):
		slog.ErrorContext(ctx, "z0: the verifier accepted a token and gave no valid actor")
		return p, http.StatusInternalServerError
	case !oauthex.MatchesResource(p.Audience, aud):
		return p, http.StatusUnauthorized
	}
	return p, 0
}

// into is ctx with the principal and its actor, and the scopes to check when the token is to be checked.
func (a authConfig) into(ctx context.Context, p Principal) context.Context {
	via, _ := p.Claims["via"].(string) // the agent that acts for p.Actor, when the verifier says so (Experimental)
	ctx = model.WithActor(ctx, model.Actor{ID: p.Actor, Via: via})
	if a.check || p.CheckScopes {
		ctx = model.WithScopeCheck(ctx, p.Scopes)
	}
	return context.WithValue(ctx, principalKey{}, p)
}

// stdio verifies the Z0_TOKEN of the mcp command, once: the same shape and the same admission as the header of a request, for the
// audience of /mcp.
func (a authConfig) stdio(ctx context.Context, token string) (Principal, error) {
	if !b64token(token) {
		return Principal{}, errors.New("Z0_TOKEN is not set, or is not a bearer token (a space or a newline in it refuses it)")
	}
	p, status := a.admit(ctx, token, a.resource+"/mcp")
	if status != 0 {
		return p, fmt.Errorf("Z0_TOKEN is not accepted (%d)", status)
	}
	return p, nil
}

// authenticate is the pipeline of WithAuth in front of next. mcp says /mcp exists, so its metadata document does.
func authenticate(next http.Handler, a authConfig, mcp bool) http.Handler {
	u, _ := url.Parse(a.resource) // checked by authErr
	metaURL := func(suffix string) string { return u.Scheme + "://" + u.Host + wellKnown + u.Path + suffix }
	// The metadata is public: the CORS of the SDK's handler (any origin) lets a browser client discover it.
	metadata := func(suffix string) http.Handler {
		h := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{Resource: a.resource + suffix, AuthorizationServers: a.issuers, BearerMethodsSupported: []string{"header"}})
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodOptions:
				h.ServeHTTP(w, r)
			case http.MethodHead: // the SDK's handler takes GET only; the server drops the body
				get := r.Clone(r.Context())
				get.Method = http.MethodGet
				h.ServeHTTP(w, get)
			default:
				w.Header().Set("Allow", "GET, HEAD, OPTIONS")
				rest.Authentication(w, http.StatusMethodNotAllowed, "this path takes GET, HEAD and OPTIONS")
			}
		})
	}
	// The metadata paths follow the path of the resource (RFC 9728 §3.1), which is what metaURL advertises.
	public := map[string]http.Handler{"/healthz": next, "/_explorer": next, wellKnown + u.Path: metadata("")}
	if mcp {
		public[wellKnown+u.Path+"/mcp"] = metadata("/mcp")
	} else {
		public[wellKnown+u.Path+"/mcp"] = next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := public[r.URL.Path]; ok {
			h.ServeHTTP(w, stripped(r, r.Context()))
			return
		}
		aud, meta := a.resource, metaURL("")
		if r.URL.Path == "/mcp" {
			aud, meta = a.resource+"/mcp", metaURL("/mcp")
		}
		// The visitor is decided by the absence of the header and nothing else: another scheme, an empty value and a malformed one
		// are refused below, never let in. The request keeps no Authorization header, so the cache rule is set on the way out.
		headers := r.Header.Values("Authorization")
		w = &cacheWriter{ResponseWriter: w, private: len(headers) > 0}
		if a.anon && len(headers) == 0 && r.URL.Path != "/mcp" {
			ctx := rest.WithMetadata(model.WithActor(r.Context(), model.Actor{Anonymous: true}), meta)
			next.ServeHTTP(w, stripped(r, ctx))
			return
		}
		refuse := func(status int, param, detail string) {
			h := w.Header()
			if status == http.StatusUnauthorized || status == http.StatusBadRequest {
				ch := "Bearer "
				if param != "" {
					ch += `error="` + param + `", `
				}
				h.Set("WWW-Authenticate", ch+`resource_metadata="`+meta+`"`)
			}
			if status == http.StatusServiceUnavailable {
				h.Set("Retry-After", "1")
			}
			h.Set("Cache-Control", "no-store")
			rest.Authentication(w, status, detail)
		}
		token, state := readHeader(r.Header.Values("Authorization"))
		switch state {
		case absent:
			refuse(http.StatusUnauthorized, "", "this path needs an access token: Authorization: Bearer <token>")
			return
		case malformed:
			refuse(http.StatusBadRequest, "invalid_request", "the Authorization header is not one Bearer token of at most 8192 bytes")
			return
		}
		p, status := a.admit(r.Context(), token, aud)
		switch status {
		case 0:
			next.ServeHTTP(w, stripped(r, a.into(rest.WithMetadata(r.Context(), meta), p)))
		case http.StatusUnauthorized:
			refuse(status, "invalid_token", "the access token is not accepted for this path")
		case http.StatusServiceUnavailable:
			refuse(status, "", "the access token cannot be verified now: try again")
		default:
			refuse(status, "", "internal error")
		}
	})
}

// cacheWriter adds Vary: Authorization to every answer of a path that takes a token, and makes the answer to a request that
// carried one Cache-Control private, no-cache (no-store stays), and every error answer no-store: a shared cache never serves it to another reader, whatever a
// middleware set. The answer to a visitor keeps the Cache-Control the handler gave it, private, no-cache by default.
type cacheWriter struct {
	http.ResponseWriter
	private, sent bool
}

func (c *cacheWriter) fix(code int) {
	if c.sent || code < 200 { // a 1xx (103 Early Hints) is not the answer: the headers are fixed at the final one
		return
	}
	c.sent = true
	h := c.Header()
	h.Add("Vary", "Authorization")
	switch {
	case code >= 400: // an error answer is stored by no cache, whoever asked
		h.Set("Cache-Control", "no-store")
	case c.private && !strings.Contains(h.Get("Cache-Control"), "no-store"):
		h.Set("Cache-Control", "private, no-cache")
	}
}

func (c *cacheWriter) WriteHeader(code int) {
	c.fix(code)
	c.ResponseWriter.WriteHeader(code)
}

func (c *cacheWriter) Write(b []byte) (int, error) {
	c.fix(http.StatusOK)
	return c.ResponseWriter.Write(b)
}

func (c *cacheWriter) Flush() {
	c.fix(http.StatusOK)
	_ = http.NewResponseController(c.ResponseWriter).Flush()
}

func (c *cacheWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// stripped is r with ctx and without its Authorization header: what a handler sees.
func stripped(r *http.Request, ctx context.Context) *http.Request {
	r = r.WithContext(ctx)
	r.Header = r.Header.Clone()
	r.Header.Del("Authorization")
	return r
}
