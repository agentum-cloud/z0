// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Session is how a browser proves who it is under the prefix of [WithPages] (Experimental). Cookie is the name of the session cookie, which must
// start with "__Host-". Verify is a [Verifier]: the cookie's value is its token, and it answers as it does for a bearer ([ErrInvalidToken] is
// "not signed in", any other error is 503); it must accept only a token that was made for a browser session, never an access token or a key of
// a client. Login is a [WithPublic] path: a browser that opens a page with no session is sent to Login?return=<the page>.
type Session struct {
	Cookie string
	Verify Verifier
	Login  string
}

// pagesConfig is what WithPages gave.
type pagesConfig struct {
	prefix  string
	build   func(api http.Handler) http.Handler
	session Session
}

// WithPages serves the pages of a user interface under prefix, such as "/app", as the people of [WithAuth] (Experimental). It adds one way to carry
// an identity: under prefix, and only there, a request with no Authorization header is read by its session cookie ([Session]), which goes through
// the same admission as a bearer token (the audience of the service, the kind of the principal lowered to a person at most), so the page sees the
// [Principal] the API would. The API, /mcp and every path outside prefix take a bearer token only and never read the cookie, and what
// runs there sees none; a [WithPublic] path alone gets the request as the browser sent it, for a login and a logout.
//
// pages is called once, with api, the handler of the API: it serves a request made in this process, without the Host check, the deadline and the
// [WithMiddleware] functions, with the context of the page's own request as it is: the principal and its actor, the kind lowered as for a bearer, never
// [Request.Internal] and never a handler's name. The page makes the calls of the person who opened it and no others. api refuses /mcp, and, for
// a page reached by GET or HEAD, every call that is not a read: a page reached from another site by a link therefore never writes. The handler pages
// returns runs inside the [WithMiddleware] chain and sees no Authorization header and no session cookie.
//
// The cookie is read only when the request is from the same origin: Sec-Fetch-Site is same-origin or none, or the method is GET or HEAD and
// Sec-Fetch-Mode is navigate and Sec-Fetch-Dest is document (one line each: a frame of another site never gets the session). Z0_TRUSTED_ORIGINS
// does not widen it. Two cookies of its name, or a value that is no token, are no credential.
// An Authorization header of any scheme under prefix is the API's: a 401 or a 400, never a fall back to the cookie. A request with no credential,
// even with [WithAnonymous] (a visitor never reaches a page), is answered 303 to Login?return=<path> when it is a navigating GET or HEAD, else 401.
// A path under prefix that is not clean ("/app/../orders") is 404. Every answer under prefix is Cache-Control: no-store with Vary: Cookie, Authorization,
// and refuses to be framed: z0 adds a Content-Security-Policy header with frame-ancestors 'none' (beside the policy of the page, never over it) and
// sets X-Frame-Options: DENY.
//
// New and Run refuse (exit 2) a second WithPages, no [WithAuth], a nil pages or Verify, a cookie whose name does not start with "__Host-", a prefix
// that is not a clean path starting with "/" and not ending with one, or that is equal to, under or over a resource, a name of z0, a [WithPublic]
// or [WithCrossOrigin] path, and a Login that is not a WithPublic path.
func WithPages(prefix string, pages func(api http.Handler) http.Handler, s Session) Option {
	return func(c *config) {
		c.pages, c.pagesGiven = &pagesConfig{prefix: prefix, build: pages, session: s}, c.pagesGiven+1
	}
}

// pagesFault is the declaration error of WithPages, nil when it was not given or is right.
func (c config) pagesFault(rs []model.Resource) error {
	if c.pagesGiven == 0 {
		return nil
	}
	p := c.pages
	switch {
	case c.pagesGiven > 1:
		return errors.New("WithPages is given twice")
	case c.auths == 0:
		return errors.New("WithPages needs WithAuth: a page is reached as the person of a session")
	case p.build == nil || p.session.Verify == nil:
		return errors.New("WithPages needs a function that makes the pages and a Session with a Verify")
	case !strings.HasPrefix(p.session.Cookie, "__Host-") || len(p.session.Cookie) == len("__Host-") ||
		strings.IndexFunc(p.session.Cookie, func(r rune) bool { return r <= ' ' || r >= 0x7f || strings.ContainsRune(`()<>@,;:\"/[]?={}`, r) }) >= 0:
		return fmt.Errorf("WithPages: the session cookie %q must be a cookie name that starts with __Host-", p.session.Cookie)
	case !strings.HasPrefix(p.prefix, "/") || p.prefix == "/" || strings.HasSuffix(p.prefix, "/") || path.Clean(p.prefix) != p.prefix || strings.ContainsAny(p.prefix, "?#%"):
		return fmt.Errorf("WithPages: the prefix %q must be a clean path with no ?, # or %%, start with / and not end with one, and not be /", p.prefix)
	}
	reserved := []string{"/openapi.json", "/catalogue.json", "/mcp", "/batch", "/healthz", "/_explorer", "/.well-known"}
	for _, r := range rs {
		reserved = append(reserved, "/"+r.Plural)
	}
	reserved = slices.AppendSeq(reserved, maps.Keys(c.public))
	reserved = slices.AppendSeq(reserved, maps.Keys(c.cross))
	for _, r := range reserved {
		if r == p.prefix || strings.HasPrefix(r, p.prefix+"/") || strings.HasPrefix(p.prefix, r+"/") {
			return fmt.Errorf("WithPages: the prefix %q is equal to, under or over %q, which z0 or another option serves", p.prefix, r)
		}
	}
	if _, ok := c.public[p.session.Login]; !ok {
		return fmt.Errorf("WithPages: the Login %q is not a path given to WithPublic", p.session.Login)
	}
	return nil
}

// under says path is the prefix or below it, on the path as the request has it (nothing cleaned).
func (p *pagesConfig) under(path string) bool {
	return p != nil && (path == p.prefix || strings.HasPrefix(path, p.prefix+"/"))
}

// cleanPage says the path of a page is clean, but for one slash at its end: what path.Clean would change, the pages never see.
func cleanPage(p string) bool {
	c := path.Clean(p)
	return p == c || p == c+"/"
}

type pageKey struct{}

// pageMark is in the context of a request that authenticate passed to the pages: the one thing that routes a request to them.
type pageMark struct{ readOnly bool }

// pageAPI is api as a page gets it (see WithPages): the context of the page, never Internal and never a handler's, no /mcp, reads only when the
// page was reached by GET or HEAD. The mark is taken from the method authenticate saw, so a middleware that changes the method of the request
// does not turn a read into a write.
func pageAPI(api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, ok := r.Context().Value(pageKey{}).(pageMark)
		switch {
		case !ok:
			rest.Authentication(w, http.StatusForbidden, "the api of a page serves the requests of a page only")
		case path.Clean(r.URL.Path) == mcpPath:
			rest.Authentication(w, http.StatusForbidden, "a page is no MCP client")
		case m.readOnly && r.Method != http.MethodGet && r.Method != http.MethodHead:
			rest.Authentication(w, http.StatusForbidden, "a page reached by a read makes no write: a write needs a request from the same origin")
		default:
			api.ServeHTTP(w, r.WithContext(model.WithInternal(r.Context(), "")))
		}
	})
}

// sameOrigin says a browser request may carry the session: Sec-Fetch-Site is same-origin or none, or it is a top-level navigating GET or HEAD
// (which never writes). One header line of each, and no trusted origin: another origin is never let in by what the Guard lets through.
func sameOrigin(r *http.Request) bool {
	site, mode := r.Header.Values("Sec-Fetch-Site"), r.Header.Values("Sec-Fetch-Mode")
	if len(site) > 1 || len(mode) > 1 {
		return false
	}
	return len(site) == 1 && (site[0] == "same-origin" || site[0] == "none") || navigates(r)
}

// navigates says r opens a page of its own: GET or HEAD with exactly one Sec-Fetch-Mode, navigate, and exactly one Sec-Fetch-Dest, document.
// A nested navigation (iframe, frame, embed, object) is navigate too, and a site that frames the pages must never get the session.
func navigates(r *http.Request) bool {
	mode, dest := r.Header.Values("Sec-Fetch-Mode"), r.Header.Values("Sec-Fetch-Dest")
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && len(mode) == 1 && mode[0] == "navigate" && len(dest) == 1 && dest[0] == "document"
}

// sessionToken is the value of the one cookie called name (without its double quotes, as net/http reads it): false when there are none or
// several of that name, or the value is not the shape of a token.
func sessionToken(h http.Header, name string) (string, bool) {
	var found []string
	for _, line := range h.Values("Cookie") {
		for _, kv := range strings.Split(line, ";") {
			if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok && k == name {
				found = append(found, v)
			}
		}
	}
	if len(found) != 1 {
		return "", false
	}
	v := found[0]
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
	}
	return v, b64token(v)
}

// dropCookie removes the cookie called name from the Cookie headers of h and keeps the others as they are.
func dropCookie(h http.Header, name string) {
	var keep []string
	for _, line := range h.Values("Cookie") {
		var rest []string
		for _, kv := range strings.Split(line, ";") {
			kv = strings.TrimSpace(kv)
			if k, _, _ := strings.Cut(kv, "="); kv != "" && k != name {
				rest = append(rest, kv)
			}
		}
		if len(rest) > 0 {
			keep = append(keep, strings.Join(rest, "; "))
		}
	}
	if keep == nil {
		h.Del("Cookie")
		return
	}
	h["Cookie"] = keep
}

// pass is r as the handler behind authenticate sees it: with ctx, no Authorization header and no session cookie; and, for a page, the mark
// that sends it to the pages, read only when its method is GET or HEAD.
func (a authConfig) pass(r *http.Request, ctx context.Context, page bool) *http.Request {
	if page {
		ctx = context.WithValue(ctx, pageKey{}, pageMark{readOnly: r.Method == http.MethodGet || r.Method == http.MethodHead})
	}
	r = stripped(r, ctx)
	if a.pages != nil {
		dropCookie(r.Header, a.pages.session.Cookie)
	}
	return r
}

// pageSession answers a request under the prefix of WithPages that has no Authorization header: the session cookie, when it may be read,
// goes through the admission of the Session; with no credential a navigating GET is sent to the login and anything else is refused. There is
// no visitor here, WithAnonymous or not.
func (a authConfig) pageSession(w http.ResponseWriter, r *http.Request, next http.Handler, meta string, refuse func(status int, param, detail string)) {
	s := a.pages.session
	if token, ok := sessionToken(r.Header, s.Cookie); ok && sameOrigin(r) {
		sa := a
		sa.verify = s.Verify
		p, status := sa.admit(r.Context(), token, a.resource)
		switch status {
		case 0:
			next.ServeHTTP(w, a.pass(r, a.into(rest.WithMetadata(r.Context(), meta), p), true))
			return
		case http.StatusServiceUnavailable:
			refuse(status, "", "the session cannot be verified now: try again")
			return
		case http.StatusInternalServerError:
			refuse(status, "", "internal error")
			return
		}
	}
	if navigates(r) {
		w.Header().Set("Location", s.Login+"?return="+url.QueryEscape(r.URL.RequestURI()))
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	refuse(http.StatusUnauthorized, "", "this path needs a session: sign in")
}
