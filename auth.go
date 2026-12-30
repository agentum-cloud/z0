// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// Principal is who a verified token says is acting. Actor is what [WithActor] gets: never empty, valid text. When an AI agent acts for
// a person, Actor is the person and Via names the agent: a resource that keeps its writers records both. Scopes are the scopes
// of the token, which z0 carries: a row of a permission table reads them as $request.scopes and denies when the scope it needs is missing, and z0
// checks them itself against the names of the schema ([Scopes]) whenever the token holds at least one name of the catalogue (the names the
// schemas derive and the ones they declare with Scopes()) or CheckScopes is true, after the table and only for a
// request that has a Principal: such a token was issued for this API, so notes:read never deletes. A token whose names are all outside the
// catalogue (openid, profile) and with no CheckScopes is judged by the table alone; contrib/identity/oidc sets CheckScopes on every token of an
// outside IdP except one issued to the app's login client. A name is derived by this release of this app: a verifier whose
// tokens outlive a schema change, or whose tokens must always be held to their scopes (as the identity module's keys are), sets CheckScopes
// on each Principal it returns. Audience is what the token was issued for; z0 requires its own
// address in it. Claims is what else the verifier keeps, except the claims of a flow's run, which the engine alone sets: z0 drops a token_kind
// run and the claims run_id, key, node and trigger_key from what a verifier returns. Kind says whether the token is a person's, an agent's or a service's: the
// issuer of the token sets it, and a verifier that leaves it empty gives [KindUnknown], which is never a person.
type Principal struct {
	Actor       string
	Via         string // the agent that acts for Actor, "" when none
	Kind        Kind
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

// Kind is what kind of caller a [Principal] is. z0 only ever lowers a kind: a person ranks above an agent, an agent above
// a service, a service above unknown. A row of a permission table reads it as $request.kind and decides who may do what; z0 knows only the kind the token
// declares: it cannot tell a person from an AI client that holds the person's own token. No request is z0 itself: a handler's write-back
// without [WithAuthority] has no actor and the kind unknown, and a row tells it by $request.handler.
type Kind = model.Kind

const (
	KindUnknown Kind = model.KindUnknown // the zero value: z0 cannot tell who calls, and nothing here is a person
	KindPerson  Kind = model.KindPerson
	KindAgent   Kind = model.KindAgent
	KindService Kind = model.KindService
)

// ParseKind is the one reading of a kind from text, for a verifier that takes it from a claim or a column: "person",
// "agent" and "service" give their kinds, any other word is [KindUnknown]. It never fails and never widens.
func ParseKind(s string) Kind { return model.ParseKind(s) }

// NarrowKind is k, or ceiling when ceiling ranks lower: the one order of the kinds, for a module that lowers one (the kind of
// a token to its client's ceiling). A word that is not person, agent or service, on either side, gives [KindUnknown]. It grants nothing.
func NarrowKind(k, ceiling Kind) Kind { return model.NarrowKind(k, ceiling) }

// PrincipalFrom returns the [Principal] that the verifier of [WithAuth] gave the request ctx belongs to; false on a public path, in an App
// without WithAuth, and under a [WithActor] given after it (a new actor has no token). Its Scopes, Audience and Claims are deep copies (every
// slice and map in them, a claim's value included): changing them changes nothing of the request.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	a := model.ActorFrom(ctx)
	p := principal(a)
	p.Scopes, p.Audience, p.Claims = deepCopy(p.Scopes), deepCopy(p.Audience), deepCopy(p.Claims)
	return p, a.Token != nil
}

// deepCopy is v with every slice and map it holds copied, at any depth (a pointer, a struct and a cycle are not followed: a verifier's claims
// are JSON's values).
func deepCopy[T any](v T) T {
	return copyValue(reflect.ValueOf(&v).Elem()).Interface().(T)
}

func copyValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			return copyValue(v.Elem())
		}
	case reflect.Slice:
		if !v.IsNil() {
			c := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			for i := range v.Len() {
				c.Index(i).Set(copyValue(v.Index(i)))
			}
			return c
		}
	case reflect.Map:
		if !v.IsNil() {
			c := reflect.MakeMapWithSize(v.Type(), v.Len())
			for it := v.MapRange(); it.Next(); {
				c.SetMapIndex(it.Key(), copyValue(it.Value()))
			}
			return c
		}
	}
	return v
}

// principal is the Principal of a: its token's part when it has one.
func principal(a model.Actor) Principal {
	p := Principal{Actor: a.ID, Via: a.Via, Kind: a.Kind}
	if t := a.Token; t != nil {
		p.Scopes, p.Audience, p.Claims, p.CheckScopes = t.Scopes, t.Audience, t.Claims, t.Check
	}
	return p
}

type authConfig struct {
	resource string
	verify   Verifier
	code     string // the code mark the verifier runs under: model.NoOwner for WithAuth's, the plugin's for its Session's (set again whatever the request carried)
	issuers  []string
	anon     bool            // WithAnonymous: a request with no Authorization header is a visitor (not on /mcp)
	scopes   []string        // WithResourceScopes: what every 401 asks for and the metadata lists
	pages    *pagesConfig    // Plugin.Pages: the prefix under which the session cookie is read, nil when none
	names    map[string]bool // the catalogue: every scope name z0 derives, plus the ones the schemas and the routes declare; set once by assemble
}

// checks is THE trigger of the automatic check of scopes: the verifier asked for it (CheckScopes), or the token
// holds at least one name of the catalogue. It reads the Principal's CheckScopes and Scopes only: no verifier, audience or token kind.
// Law: ScopeCheck.checked_exact
func (a authConfig) checks(p Principal) bool {
	return p.CheckScopes || slices.ContainsFunc(p.Scopes, func(s string) bool { return a.names[s] })
}

const (
	wellKnown = "/.well-known/oauth-protected-resource"
	maxToken  = 8192 // bytes: z0's limit against header abuse, below the 1 MiB of net/http
)

// anonErr is the declaration error of WithAnonymous, nil when it was not given or is right.
func (c config) anonErr() error {
	switch {
	case !c.anon:
		return nil
	case c.auths == 0:
		return errors.New("WithAnonymous needs WithAuth: a visitor is a request with no token, in an app that asks for one")
	}
	return nil
}

// scopesErr is the declaration error of WithResourceScopes, nil when it was not given or is right.
func (c config) scopesErr() error {
	switch {
	case c.resScopesGiven == 0:
		return nil
	case c.resScopesGiven > 1:
		return errors.New("WithResourceScopes is given twice")
	case c.auths == 0:
		return errors.New("WithResourceScopes needs WithAuth: scopes are asked of a token")
	case len(c.resScopes) == 0:
		return errors.New("WithResourceScopes is given no scope: name some, or drop the option")
	}
	if len(c.resScopes) > model.MaxScopes {
		return fmt.Errorf("WithResourceScopes is given more than %d scopes: a challenge names no more", model.MaxScopes)
	}
	for i, s := range c.resScopes {
		switch {
		case slices.Contains(c.resScopes[:i], s):
			return fmt.Errorf("WithResourceScopes: %q is named twice", s)
		case s == "offline_access" || s == "openid":
			return fmt.Errorf("WithResourceScopes: %q is not a requirement of a resource: a client asks its authorization server for it on its own", s)
		case model.ScopesOf(&model.ScopeError{Scopes: []string{s}}) == nil:
			return fmt.Errorf("WithResourceScopes: %q is not a scope (RFC 6749 section 3.3: printable ASCII with no space, quote or backslash)", s)
		}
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
		return fmt.Errorf("WithAuth: the resource %q ends in a slash: the audience of /mcp would be %q", a.resource, a.resource+mcpPath)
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
				done <- result{err: fmt.Errorf("%w (%T)", errPanic, v)} // the type, never the value, which may hold the token
			}
		}()
		p, err := a.verify(model.WithCode(ctx, a.code), token)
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
	case strings.Contains(p.Actor, model.ViaSep) || strings.Contains(p.Via, model.ViaSep): // the separator of a chain is z0's: no token adds an id to a chain
		slog.ErrorContext(ctx, "z0: the verifier accepted a token and gave an actor or a Via that holds the separator of a chain")
		return p, http.StatusInternalServerError
	case !oauthex.MatchesResource(p.Audience, aud):
		return p, http.StatusUnauthorized
	}
	// The claims of a flow's run are core's own: only the engine puts them on a call (runCall), so a token kind run always has a run behind it and
	// its guard. No token a verifier accepts carries them (docs/flow.md).
	p.Claims = maps.Clone(p.Claims)
	maps.DeleteFunc(p.Claims, func(k string, v any) bool {
		return slices.Contains(runClaims, k) || k == "token_kind" && v == dec.TokenRun
	})
	return p, 0
}

// runClaims are the claims of a flow's run beside its token kind, and the one of the read that starts a run: set by the engine alone.
var runClaims = []string{"run_id", "key", "node", "trigger_key"}

// into is ctx with the actor of p, which holds its token (see principal).
func (a authConfig) into(ctx context.Context, p Principal) context.Context {
	p.Kind = model.NarrowKind(p.Kind, KindPerson) // a word that is not a kind is unknown
	return model.WithActor(ctx, model.Actor{ID: p.Actor, Via: p.Via, Kind: p.Kind, Token: &model.Token{Scopes: p.Scopes, Audience: p.Audience, Claims: p.Claims, Check: a.checks(p)}, Handler: model.InternalFrom(ctx)})
}

// stdio verifies the Z0_TOKEN of the mcp command, once: the same shape and the same admission as the header of a request, for the
// audience of /mcp.
func (a authConfig) stdio(ctx context.Context, token string) (Principal, error) {
	if !b64token(token) {
		return Principal{}, errors.New("Z0_TOKEN is not set, or is not a bearer token (a space or a newline in it refuses it)")
	}
	p, status := a.admit(ctx, token, a.resource+mcpPath)
	if status != 0 {
		return p, fmt.Errorf("Z0_TOKEN is not accepted (%d)", status)
	}
	p.Kind = model.NarrowKind(p.Kind, KindAgent) // a person who approves uses HTTP with a token
	return p, nil
}

// authenticate is the pipeline of WithAuth in front of next. mcp says /mcp exists, so its metadata document does.
func authenticate(next http.Handler, a authConfig, mcp bool) http.Handler {
	u, _ := url.Parse(a.resource) // checked by authErr
	metaURL := func(suffix string) string { return u.Scheme + "://" + u.Host + wellKnown + u.Path + suffix }
	// The metadata is public: the CORS of the SDK's handler (any origin) lets a browser client discover it.
	metadata := func(suffix string) http.Handler {
		h := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{Resource: a.resource + suffix, AuthorizationServers: a.issuers, BearerMethodsSupported: []string{"header"}, ScopesSupported: a.scopes})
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
		public[wellKnown+u.Path+mcpPath] = metadata(mcpPath)
	} else {
		public[wellKnown+u.Path+mcpPath] = next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := public[r.URL.Path]; ok {
			h.ServeHTTP(w, a.pass(r, model.WithActor(r.Context(), model.Actor{}), false))
			return
		}
		aud, meta := a.resource, metaURL("")
		if r.URL.Path == mcpPath {
			aud, meta = a.resource+mcpPath, metaURL(mcpPath)
		}
		// The visitor is decided by the absence of the header and nothing else: another scheme, an empty value and a malformed one
		// are refused below, never let in. The request keeps no Authorization header, so the cache rule is set on the way out.
		// Under the prefix of Plugin.Pages there is no visitor and every answer is no-store; a path that is not clean never reaches the pages.
		headers, page := r.Header.Values("Authorization"), a.pages.under(r.URL.Path)
		w = &cacheWriter{ResponseWriter: w, private: len(headers) > 0, page: page}
		if page && !cleanPage(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		if a.anon && !page && len(headers) == 0 && r.URL.Path != mcpPath {
			ctx := rest.WithMetadata(model.WithActor(r.Context(), model.Actor{Anonymous: true}), meta, a.scopes...)
			next.ServeHTTP(w, a.pass(r, ctx, false))
			return
		}
		refuse := func(status int, param, detail string) {
			h := w.Header()
			if status == http.StatusUnauthorized || status == http.StatusBadRequest {
				var scopes []string
				if status == http.StatusUnauthorized {
					scopes = a.scopes
				}
				h.Set("WWW-Authenticate", rest.BearerChallenge(param, meta, scopes))
			}
			if status == http.StatusServiceUnavailable {
				h.Set("Retry-After", "1")
			}
			h.Set("Cache-Control", "no-store")
			rest.Authentication(w, status, detail)
		}
		if page && len(headers) == 0 { // any Authorization header, whatever its scheme, is the API's (below); only none reads the cookie
			a.pageSession(w, r, next, meta, refuse)
			return
		}
		if len(headers) == 0 && a.pages.lead(w, r) {
			return
		}
		token, state := readHeader(headers)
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
			if r.URL.Path == mcpPath { // an MCP client acts at most as an agent, over HTTP as over stdio: a person who approves uses the API
				p.Kind = model.NarrowKind(p.Kind, KindAgent)
				if caller, ok := r.Context().Value(mcpCallerKey{}).(*mcpCaller); ok {
					caller.actor = p.Actor
					caller.client, _ = p.Claims["client_id"].(string)
				}
			}
			next.ServeHTTP(w, a.pass(r, a.into(rest.WithMetadata(r.Context(), meta), p), page))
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
	page          bool // under the prefix of Plugin.Pages: the identity may ride in the cookie, so every answer is no-store, Vary: Cookie, and refuses framing
}

func (c *cacheWriter) fix(code int) {
	if c.sent || code < 200 { // a 1xx (103 Early Hints) is not the answer: the headers are fixed at the final one
		return
	}
	c.sent = true
	h := c.Header()
	h.Add("Vary", "Authorization")
	switch {
	case c.page:
		h.Add("Vary", "Cookie")
		h.Set("Cache-Control", "no-store")
		// No page is shown inside another site's frame. Add, never Set: a browser applies every Content-Security-Policy header, so the page's
		// own policy stays beside this directive.
		h.Add("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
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
