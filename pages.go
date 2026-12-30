// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync/atomic"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Session is how a browser proves who it is under the prefix of [WithPlugin]. Cookie is the name of the session cookie, which must
// start with "__Host-". Verify is a [Verifier]: the cookie's value is its token, and it answers as it does for a bearer ([ErrInvalidToken] is
// "not signed in", any other error is 503); it must accept only a token that was made for a browser session, never an access token or a key of
// a client. Login is a [WithPlugin] path: a browser that opens a page with no session is sent to Login?return=<the page>, both under the prefix
// the app is served at ([WithBasePath], http.StripPrefix).
type Session struct {
	Cookie string
	Verify Verifier
	Login  string
}

// pagesIn is pages with the handler it makes run as the code of the plugin named plugin: each request it serves carries the plugin's code mark. A
// nil function, or one that makes no handler, stays as it is (the declaration check says it).
func pagesIn(plugin string, pages func(api http.Handler) http.Handler) func(api http.Handler) http.Handler {
	if pages == nil {
		return nil
	}
	return func(api http.Handler) http.Handler {
		h := pages(api)
		if h == nil {
			return nil
		}
		return codeHandler(plugin, h)
	}
}

// codeHandler is h with every request's context marked as the code of the plugin named plugin (model.WithCode), set again whatever mark it came with.
func codeHandler(plugin string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(model.WithCode(r.Context(), plugin)))
	})
}

// pagesConfig is what Plugin.Pages gave.
type pagesConfig struct {
	prefix  string
	build   func(api http.Handler) http.Handler
	session Session
	code    string // the plugin whose code the Session's Verify is: its context carries the plugin's code mark
	base    string // WithBasePath, with no slash at its end
}

// pagesAt is what Plugin.Pages gave, with the prefix the app is served at (WithBasePath); nil when it was not given.
func (c config) pagesAt() *pagesConfig {
	if c.pages == nil {
		return nil
	}
	p := *c.pages
	p.base = strings.TrimRight(c.basePath, "/")
	return &p
}

// plugPages: see Plugin.Pages.
func plugPages(prefix string, pages func(api http.Handler) http.Handler, s Session) Option {
	return func(c *config) {
		c.pages, c.pagesGiven = &pagesConfig{prefix: prefix, build: pages, session: s}, c.pagesGiven+1
	}
}

// pagesFault is the declaration error of Plugin.Pages, nil when it was not given or is right.
func (c config) pagesFault(rs []model.Resource) error {
	if c.pagesGiven == 0 {
		return nil
	}
	p := c.pages
	switch {
	case c.pagesGiven > 1:
		return errors.New("Plugin.Pages is given twice")
	case c.auths == 0:
		return errors.New("Plugin.Pages needs WithAuth: a page is reached as the person of a session")
	case p.build == nil || p.session.Verify == nil:
		return errors.New("Plugin.Pages needs a function that makes the pages and a Session with a Verify")
	case !strings.HasPrefix(p.session.Cookie, "__Host-") || len(p.session.Cookie) == len("__Host-") ||
		strings.IndexFunc(p.session.Cookie, func(r rune) bool { return r <= ' ' || r >= 0x7f || strings.ContainsRune(`()<>@,;:\"/[]?={}`, r) }) >= 0:
		return fmt.Errorf("Plugin.Pages: the session cookie %q must be a cookie name that starts with __Host-", p.session.Cookie)
	case !strings.HasPrefix(p.prefix, "/") || p.prefix == "/" || strings.HasSuffix(p.prefix, "/") || path.Clean(p.prefix) != p.prefix || strings.ContainsAny(p.prefix, "?#%"):
		return fmt.Errorf("Plugin.Pages: the prefix %q must be a clean path with no ?, # or %%, start with / and not end with one, and not be /", p.prefix)
	}
	reserved := []string{"/openapi.json", "/catalogue.json", "/mcp", "/batch", "/healthz", "/_explorer", "/.well-known"}
	for _, r := range rs {
		reserved = append(reserved, "/"+r.Plural)
	}
	reserved = append(reserved, c.routePaths()...)
	for _, r := range reserved {
		if r == p.prefix || strings.HasPrefix(r, p.prefix+"/") || strings.HasPrefix(p.prefix, r+"/") {
			return fmt.Errorf("Plugin.Pages: the prefix %q is equal to, under or over %q, which z0 or another option serves", p.prefix, r)
		}
	}
	if _, ok := c.publicSet().at(p.session.Login); !ok {
		return fmt.Errorf("Plugin.Pages: the Login %q is not a public Route", p.session.Login)
	}
	return nil
}

// under says path is the prefix or below it, on the path as the request has it (nothing cleaned).
// Law: Pages.cookie_only_under_prefix
func (p *pagesConfig) under(path string) bool {
	return p != nil && (path == p.prefix || strings.HasPrefix(path, p.prefix+"/"))
}

// lead sends a person who opens the bare address of the app to the pages, and says whether it did: "/" is the entry document of the API, which is for programs.
// Nothing of the request is in the answer but the prefix it was reached under. It stands where the API would answer: in place of the 401 to a request with no
// credential, and, for the visitor of WithAnonymous, behind the middleware, which may have a page of its own there.
func (p *pagesConfig) lead(w http.ResponseWriter, r *http.Request) bool {
	if p == nil || r.URL.Path != "/" || !navigates(r) {
		return false
	}
	w.Header().Add("Vary", "Sec-Fetch-Mode, Sec-Fetch-Dest")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", rest.Root(p.base, r)+p.prefix)
	w.WriteHeader(http.StatusSeeOther)
	return true
}

// cleanPage says the path of a page is clean, but for one slash at its end: what path.Clean would change, the pages never see.
func cleanPage(p string) bool {
	c := path.Clean(p)
	return p == c || p == c+"/"
}

type pageKey struct{}

// pageMark is in the context of a request that authenticate passed to the pages: the one thing that routes a request to them.
type pageMark struct{ readOnly bool }

// pageAPI is api as a page gets it (see Plugin.Pages): the context of the page, never Internal and never a handler's, no /mcp, reads only when the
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
			api.ServeHTTP(w, r.WithContext(model.Unmarked(r.Context())))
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

// pageSession answers a request under the prefix of Plugin.Pages that has no Authorization header: the session cookie, when it may be read,
// goes through the admission of the Session; with no credential a navigating GET is sent to the login and anything else is refused. There is
// no visitor here, WithAnonymous or not.
func (a authConfig) pageSession(w http.ResponseWriter, r *http.Request, next http.Handler, meta string, refuse func(status int, param, detail string)) {
	s := a.pages.session
	if token, ok := sessionToken(r.Header, s.Cookie); ok && sameOrigin(r) {
		sa := a
		sa.verify, sa.code = s.Verify, a.pages.code
		p, status := sa.admit(r.Context(), token, a.resource)
		switch status {
		case 0:
			ctx := a.into(rest.WithMetadata(r.Context(), meta), p)
			if r.Method == http.MethodPost && p.Kind == KindPerson && p.Via == "" && p.Claims["token_kind"] == "session" {
				var used atomic.Bool
				ctx = platform.WithConfirmation(ctx, func(c context.Context, access string) (context.Context, bool) {
					if !used.CompareAndSwap(false, true) {
						return c, false
					}
					current, status := sa.admit(c, token, a.resource)
					if status != 0 || current.Actor != p.Actor || current.Via != "" || current.Kind != KindPerson {
						return c, false
					}
					fresh, status := a.admit(c, access, a.resource)
					if status != 0 || fresh.Actor != p.Actor || fresh.Kind != KindPerson || fresh.Via != "" || fresh.Claims["token_kind"] != "access" {
						return c, false
					}
					return a.into(c, fresh), true
				})
			}
			next.ServeHTTP(w, a.pass(r, ctx, true))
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
		root := rest.Root(a.pages.base, r) // where the browser reached the page, and so where the login is
		w.Header().Set("Location", root+s.Login+"?return="+url.QueryEscape(root+r.URL.RequestURI()))
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	refuse(http.StatusUnauthorized, "", "this path needs a session: sign in")
}
