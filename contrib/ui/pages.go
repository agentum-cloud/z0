// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

// What the build leaves in index.html for the handler to write on each request (web/vite.config.ts, web/index.html).
const (
	nonceMark = "__Z0_NONCE__" // the nonce of the request, on every script and link the build wrote
	langMark  = "__Z0_LANG__"  // the language of the page, in <html lang>
	modeMark  = "__Z0_MODE__"  // the class of <html> the mode of the person gives: "dark", "light", or nothing for system (see modeOf)
	// the content of <meta name="color-scheme"> by the same mode: the browser draws the first ground by it, before a stylesheet has come
	schemeMark = "__Z0_SCHEME__"
	slotOpen   = `<script type="application/json" id="z0-ui"`
	slotClose  = "</script>"
)

// csp is the policy of the page: a script runs only with the nonce of the request (never because it is of the same origin, which serves what
// people stored: a file field's download is a same-origin URL) and the scripts it loads may load others; no plugin, no style attribute, a
// <style> element only with the nonce (the lock of the scroll behind an open sheet or menu makes one: web/src/lib/nonce.ts), no frame, no form
// to another site, and a font only from the bundle's own files (Inter is hosted). z0 adds frame-ancestors 'none' beside it.
const csp = "default-src 'self'; script-src 'nonce-%[1]s' 'strict-dynamic'; object-src 'none'; style-src 'self' 'nonce-%[1]s'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'"

// pageTemplate is index.html cut where the config goes: the config is data written between the two halves, never searched for the marks.
type pageTemplate struct{ before, after string }

// newPageTemplate cuts the page at the content of the element of the config, which must be empty (`{}`), and checks that it holds every mark.
func newPageTemplate(index string) (pageTemplate, error) {
	open := strings.Index(index, slotOpen)
	if open < 0 {
		return pageTemplate{}, errors.New("ui: the index.html of the bundle has no config element (" + slotOpen + ")")
	}
	start := strings.IndexByte(index[open:], '>')
	if start < 0 {
		return pageTemplate{}, errors.New("ui: the config element of the index.html of the bundle is not closed")
	}
	start += open + 1
	end := strings.Index(index[start:], slotClose)
	if end < 0 || strings.TrimSpace(index[start:start+end]) != "{}" {
		return pageTemplate{}, errors.New("ui: the config element of the index.html of the bundle must hold {} and end with " + slotClose)
	}
	p := pageTemplate{before: index[:start], after: index[start+end:]}
	for _, mark := range []string{nonceMark, langMark, modeMark, schemeMark} {
		if !strings.Contains(p.before+p.after, mark) {
			return pageTemplate{}, fmt.Errorf("ui: the index.html of the bundle does not hold %s", mark)
		}
	}
	return p, nil
}

// links are the elements that the page of this application has in its head beside those of the build. The stylesheet of the theme is the last, after that of
// the bundle, so that the stored theme (unlayered) wins over the default the bundle ships (in a layer); a style-src 'self' policy allows a link, and no
// inline style is needed. The font is asked for at once, and not when the stylesheet that names it has come, where the application's own theme draws in it.
// (Which theme is stored is not known here: one that names another font costs this file, once.)
func (u *UI) links() string {
	links := `<link rel="icon" type="image/svg+xml" href="` + html.EscapeString(u.prefix+iconPath) + `" />`
	base, _ := u.ownTheme()
	stack := theme.Merge(theme.Theme{}, base, theme.Default()).Light["font-sans"]
	if font := u.bundle.font(); font != "" && strings.Contains(stack, "Inter") {
		links += `<link rel="preload" as="font" type="font/woff2" crossorigin href="` + html.EscapeString(font) + `" />`
	}
	return links + `<link rel="stylesheet" href="` + html.EscapeString(u.prefix+themePath) + `" />`
}

// withLinks puts links at the end of the head.
func (p pageTemplate) withLinks(links string) (pageTemplate, error) {
	if !strings.Contains(p.before, "</head>") {
		return pageTemplate{}, errors.New("ui: the index.html of the bundle has no </head> before its config element")
	}
	p.before = strings.Replace(p.before, "</head>", links+"</head>", 1)
	return p, nil
}

// pages is the Pages of [z0.Plugin]: the handler of the pages, with api, the handler of the API as the person of the session. One handler with a path
// switch (a mux would meet "/app/{rest...}" and "/app/api/" as a clash): the API under prefix/api, and under prefix every other path is the
// page, which the bundle's own router draws.
func (u *UI) pages(api http.Handler) http.Handler {
	return u.pagesWith(api, func() *serverConfig { return nil })
}
func (u *UI) pagesWith(api http.Handler, server func() *serverConfig) http.Handler {
	apiPrefix := u.prefix + "/api"
	strip := http.StripPrefix(apiPrefix, api)
	rest := u.systemOf(api)
	closed := func(r *http.Request, answer func(need) error) (none, shut map[string]linkConfig) {
		return u.closedFor(r, api, answer)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == apiPrefix+"/_web_key":
			c := server()
			if c == nil || c.key == nil {
				http.NotFound(w, r)
				return
			}
			p, ok := z0.PrincipalFrom(r.Context())
			if !ok || r.Header.Get(personHeader) == "" || anothersPage(r) || r.Header.Get("Z0-Key-Session") == "" || r.Header.Get("Z0-Key-Session") != keySession(p) {
				refuseAnothersPage(w)
				return
			}
			c.key.WebKey(w, r, api)
		case p == apiPrefix+scopePath:
			serveScopeDescriptions(w, r, server())
		case p == apiPrefix+"/_mcp_activity":
			if anothersPage(r) {
				refuseAnothersPage(w)
				return
			}
			if c := server(); c == nil || !c.Mounted {
				http.NotFound(w, r)
				return
			}
			serveMCPReport(w, r)
		case strings.HasPrefix(p, apiPrefix+"/"):
			if anothersPage(r) {
				refuseAnothersPage(w)
				return
			}
			strip.ServeHTTP(w, r)
		case p == apiPrefix:
			http.NotFound(w, r)
		case p == u.prefix+themePath:
			u.serveTheme(w, r, api)
		case p == u.prefix+iconPath:
			u.serveIcon(w, r, api)
		default:
			u.serve(w, r, rest, closed, server())
		}
	})
}

// serve writes index.html: a fresh nonce on every request, the language and the colour mode of the person, the config. It is never cached. The address of a
// [Page] that is not this person's answers 403, and its document does not name the page. system
// gives the places of the menu that are not the application's own, and the pages it added (see [UI.systemOf]), and closed what nobody may use yet (see
// [UI.closedFor]).
func (u *UI) serve(w http.ResponseWriter, r *http.Request, system func(*http.Request) ([]menuEntry, []page), closed func(*http.Request, func(need) error) (none, shut map[string]linkConfig), server *serverConfig) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	c := u.config // a copy: the menu and the resources are this person's, and the next request starts from the same config
	c.Server = server
	c.Resources = map[string]resourceConfig{}
	if p, ok := z0.PrincipalFrom(r.Context()); ok { // a page is never reached without one
		c.User = userOf(p)
		if server != nil {
			public := *server
			if server.key != nil && p.Kind == z0.KindPerson && p.Via == "" && p.Claims["token_kind"] == "session" {
				public.KeySession = keySession(p)
				public.WebKeys = public.KeySession != ""
			}
			public.Activity = server.Mounted && z0.Allowed(r.Context(), z0.Request{Resource: "mcp_activity", Op: z0.OpGet, Old: map[string]any{"transport": "http"}}, p) == nil
			c.Server = &public
		}
		c.User.ID, c.User.Mark, c.User.Kind = p.Actor, markOf(p), cmp.Or(string(p.Kind), "unknown")
		others, pages := system(r)
		answer := answersOf(r.Context(), p, z0.Allowed)
		may := mayOf(answer)
		c.Closed, c.Shut = closed(r, answer)
		shown, more := u.forMenu(shownTo(slices.Concat(pageEntries(pages), u.entries, others), may, c.Closed), may)
		c.Lists = more
		c.Menus, c.Pages, c.Resources = menusOf(shown), pagesOf(shown), u.resourcesFor(may)
		c.Icons = u.iconsOf(c.Menus)
		c.Refused = refused(strings.TrimPrefix(r.URL.Path, u.prefix), pages, c.Pages)
	}
	doc, err := marshalConfig(c)
	if err != nil {
		http.Error(w, "the page config cannot be written", http.StatusInternalServerError)
		return
	}
	nonce, lang := rand.Text(), u.language(r)
	class, scheme := "", "light dark" // the mode system: the script of the head, which carries the nonce, gives the class the device asks for
	if m := modeOf(r); m != modeSystem {
		class, scheme = m, m // "dark" or "light", one of two constants (never the text of the cookie)
	}
	marks := strings.NewReplacer(nonceMark, nonce, langMark, lang, modeMark, class, schemeMark, scheme)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Language", lang)
	h.Add("Vary", "Accept-Language")
	h.Add("Content-Security-Policy", fmt.Sprintf(csp, nonce))
	// No Cross-Origin-Opener-Policy: the pages of the sign-in cannot have one, for a client may open them in a window of its own, and where it differs WebKit gives
	// the next page a process of its own; on Linux one step in thirty from here to the login then never ended.
	h.Set("X-Content-Type-Options", "nosniff")
	if c.Refused {
		w.WriteHeader(http.StatusForbidden)
	}
	_, _ = io.WriteString(w, marks.Replace(u.page.before)+string(doc)+marks.Replace(u.page.after))
}

// A key review belongs to the browser session that opened it, even if
// another tab signs back in as the same person. This is not a credential.
func keySession(p z0.Principal) string {
	id, _ := p.Claims["token_id"].(string)
	if id == "" {
		return ""
	}
	return z0.DigestOf("z0.key-review\x00" + p.Actor + "\x00" + id)
}

// personHeader is the header in which the script of the page sends back the mark of its config (web/src/logic/client.ts), with every call.
const personHeader = "Z0-Person"

// markOf is the mark of the person a page is given to: a digest of the actor, the same at every load. It is no credential and no secret.
func markOf(p z0.Principal) string {
	sum := sha256.Sum256([]byte(p.Actor))
	return hex.EncodeToString(sum[:8])
}

// anothersPage says r is a call of a page that was given to somebody else than the person of the session. The browser has one session for all its tabs:
// when another person signs in from a second tab, the first still shows the records of the one before, and what is pressed there would be done as the new
// one. It keeps a person from a mistake and stops no attack: a call without the header (a page of the application's own, the SDK alone) goes on, and
// what a person may do is judged by the API alone.
func anothersPage(r *http.Request) bool {
	mark := r.Header.Get(personHeader)
	p, ok := z0.PrincipalFrom(r.Context())
	return ok && mark != "" && mark != markOf(p)
}

// refuseAnothersPage answers such a call as the API answers one with no session (401), with a code of its own: the page then loads again as the new person.
func refuseAnothersPage(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "application/problem+json")
	h.Set("Cache-Control", "no-store")
	h.Set("WWW-Authenticate", "Bearer")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = io.WriteString(w, `{"type":"about:blank","title":"Unauthorized","status":401,"code":"another_person","detail":"somebody else has signed in since this page was opened: load it again"}`+"\n")
}

// userOf is what the shell says of who is signed in: the claims name and email of the verifier (OpenID Connect's), else the actor.
func userOf(p z0.Principal) userConfig {
	name, _ := p.Claims["name"].(string)
	email, _ := p.Claims["email"].(string)
	switch {
	case strings.TrimSpace(name) != "":
		return userConfig{Name: name, Detail: email}
	case email != "":
		return userConfig{Name: email}
	}
	return userConfig{Name: p.Actor}
}
