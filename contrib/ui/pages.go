// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// What the build leaves in index.html for the handler to write on each request (web/vite.config.ts, web/index.html).
const (
	nonceMark = "__Z0_NONCE__" // the nonce of the request, on every script and link the build wrote
	langMark  = "__Z0_LANG__"  // the language of the page, in <html lang>
	slotOpen  = `<script type="application/json" id="z0-ui"`
	slotClose = "</script>"
)

// csp is the policy of the page: a script runs only with the nonce of the request (never because it is of the same origin, which serves what
// people stored: a file field's download is a same-origin URL) and the scripts it loads may load others; no plugin, no inline style, no
// frame, no form to another site. z0 adds frame-ancestors 'none' beside it.
const csp = "default-src 'self'; script-src 'nonce-%s' 'strict-dynamic'; object-src 'none'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'"

// pageTemplate is index.html cut where the config goes: the config is data written between the two halves, never searched for the marks.
type pageTemplate struct{ before, after string }

// newPageTemplate cuts the page at the content of the element of the config, which must be empty (`{}`), and checks that it holds both marks.
func newPageTemplate(html string) (pageTemplate, error) {
	open := strings.Index(html, slotOpen)
	if open < 0 {
		return pageTemplate{}, errors.New("ui: the index.html of the bundle has no config element (" + slotOpen + ")")
	}
	start := strings.IndexByte(html[open:], '>')
	if start < 0 {
		return pageTemplate{}, errors.New("ui: the config element of the index.html of the bundle is not closed")
	}
	start += open + 1
	end := strings.Index(html[start:], slotClose)
	if end < 0 || strings.TrimSpace(html[start:start+end]) != "{}" {
		return pageTemplate{}, errors.New("ui: the config element of the index.html of the bundle must hold {} and end with " + slotClose)
	}
	p := pageTemplate{before: html[:start], after: html[start+end:]}
	for _, mark := range []string{nonceMark, langMark} {
		if !strings.Contains(p.before+p.after, mark) {
			return pageTemplate{}, fmt.Errorf("ui: the index.html of the bundle does not hold %s", mark)
		}
	}
	return p, nil
}

// pages is the Pages of [z0.Plugin]: the handler of the pages, with api, the handler of the API as the person of the session. One handler with a path
// switch (a mux would meet "/app/{rest...}" and "/app/api/" as a clash): the API under prefix/api, and under prefix every other path is the
// page, which the bundle's own router draws.
func (u *UI) pages(api http.Handler) http.Handler {
	apiPrefix := u.prefix + "/api"
	strip := http.StripPrefix(apiPrefix, api)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasPrefix(p, apiPrefix+"/"):
			strip.ServeHTTP(w, r)
		case p == apiPrefix:
			http.NotFound(w, r)
		default:
			u.serve(w, r)
		}
	})
}

// serve writes index.html: a fresh nonce on every request, the language of the person, the config. It is never cached.
func (u *UI) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	c := u.config // a copy: the menu is this person's, and the next request starts from the same config
	c.Menus = u.menus(r)
	doc, err := marshalConfig(c)
	if err != nil {
		http.Error(w, "the page config cannot be written", http.StatusInternalServerError)
		return
	}
	nonce, lang := rand.Text(), u.language(r)
	marks := strings.NewReplacer(nonceMark, nonce, langMark, lang)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Language", lang)
	h.Add("Vary", "Accept-Language")
	h.Add("Content-Security-Policy", fmt.Sprintf(csp, nonce))
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, marks.Replace(u.page.before)+string(doc)+marks.Replace(u.page.after))
}
