// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

const (
	themePath  = "/theme.css" // under the prefix: the stylesheet of the theme in force, for the person who opened the page
	iconPath   = "/icon.svg"  // under the prefix: the icon of the tab
	modeCookie = "z0_mode"    // the person's choice of colour mode, written by the page's own script and read here (not a credential)
	maxAnswer  = 1 << 20      // the most of an answer of the API this handler reads
)

// The values of the mode cookie; a cookie of any other value is [modeSystem].
const (
	modeLight  = "light"
	modeDark   = "dark"
	modeSystem = "system"
)

// modeOf is the mode the request's cookie asks for: light, dark, or system (the device decides), which is also what any other value, and no
// cookie, mean. The value is never written anywhere: only one of the three constants above is ever used.
func modeOf(r *http.Request) string {
	if c, err := r.Cookie(modeCookie); err == nil && (c.Value == modeLight || c.Value == modeDark) {
		return c.Value
	}
	return modeSystem
}

// serveTheme writes the stylesheet of the theme in force for the person of the request: the stored theme the pointer names, read through the
// API as that person, merged over the application's and z0's own (see [UI.resolve]), and the default on any fault, so the page never loses its
// colours. It is private to the person (their rules decide what they may read), so no cache keeps it, and it has no ETag: whoever keeps no copy
// has none to ask about. It goes out in gzip to who reads it, because nothing in it is a secret or a word of the request. It
// holds both modes (`:root` and `.dark`) whatever the mode of the person: the class of the page decides which applies.
func (u *UI) serveTheme(w http.ResponseWriter, r *http.Request, api http.Handler) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	res, fonts := u.resolve(r, api)
	css := text{plain: []byte(theme.CSS(res, fonts...))}
	if takesGzip(r) {
		if last := u.styled.Load(); last != nil && bytes.Equal(last.plain, css.plain) {
			css = *last
		} else if packed, err := newText(css.plain); err == nil { // (else it goes out as it is)
			u.styled.Store(&packed)
			css = packed
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/css; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Add("Vary", "Cookie")
	h.Set("X-Content-Type-Options", "nosniff")
	css.serve(w, r, "")
}

// initials are the letters of the mark of an application: the first of the first word of its name and of the last ("Northwind Orders" is "NO"), in capitals.
// The mark at the head of the menu has the same (web/src/shell/menu.ts), but for what does not print: it is passed over here, for one such character makes an
// image that no browser draws.
func initials(name string) string {
	name, _, _ = strings.Cut(name, "@")
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) || r == ' ' || strings.ContainsRune("._-", r) })
	if len(words) > 2 {
		words = []string{words[0], words[len(words)-1]}
	}
	var letters strings.Builder
	for _, word := range words {
		first, _ := utf8.DecodeRuneInString(word)
		letters.WriteRune(unicode.ToUpper(first))
	}
	return letters.String()
}

// serveIcon draws the icon of the tab: the letters of the application on the colour of the mark at the head of the menu, by the theme in force and the mode of
// the person. It says the name of the application, so it needs the session as the page does, and no cache keeps it.
func (u *UI) serveIcon(w http.ResponseWriter, r *http.Request, api http.Handler) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// ponytail: each load of a page reads the theme twice, for its stylesheet and here; keep what was read for a person a moment when that is measured to matter
	res, _ := u.resolve(r, api)
	mode := theme.Light
	if modeOf(r) == modeDark {
		mode = theme.Dark
	}
	colour := func(key string) string {
		v, err := theme.CheckToken(string(mode), key, res.Of(mode)[key]) // the form the grammar builds, never the text that was stored
		if err != nil {
			return "currentColor"
		}
		return v
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	h.Set("Cache-Control", "no-store")
	h.Add("Vary", "Cookie")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Add("Content-Security-Policy", "default-src 'none'")
	_, _ = fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="8" fill="%s"/><text x="16" y="16" dy=".36em" text-anchor="middle" font-family="Inter, system-ui, sans-serif" font-weight="600" font-size="16" fill="%s">%s</text></svg>`,
		colour("sidebar-primary"), colour("sidebar-primary-foreground"), html.EscapeString(initials(u.name)))
}

// ownTheme is the theme the application gave its schemas, and the font families it hosts; nothing while it is unfit, which every write of a theme then says.
func (u *UI) ownTheme() (theme.Theme, []string) {
	clean, err := u.base.checkBase()
	if err != nil {
		return theme.Theme{}, nil
	}
	return clean, u.base.Fonts
}

// resolve is the effective tokens for the request and the font families a stack may name: the stored theme over the application's own over z0's
// default. The application's own tokens are checked as at the write of a theme; while they are unfit, z0's default alone is served. A stored
// theme that cannot be read, is not in the closed grammar or falls under the contrast floor is not served: the theme of the application is.
func (u *UI) resolve(r *http.Request, api http.Handler) (theme.Resolved, []string) {
	base, fonts := u.ownTheme()
	fallback := theme.Merge(theme.Theme{}, base, theme.Default())
	stored, ok := u.stored(r, api, fonts)
	if !ok {
		return fallback, fonts
	}
	merged := theme.Merge(stored, base, theme.Default())
	if slices.ContainsFunc(theme.Contrast(merged), func(f theme.Finding) bool { return f.Level == theme.Refuse }) {
		slog.WarnContext(r.Context(), "ui: the stored theme is under the contrast floor, so the application's theme is served")
		return fallback, fonts
	}
	return merged, fonts
}

// stored is the theme the pointer names, as the person of r may read it: false when there is none, the person may not read it or the API
// fails, and when what is stored is not in the closed grammar of package theme (no value is logged: it is the client's text).
func (u *UI) stored(r *http.Request, api http.Handler, fonts []string) (theme.Theme, bool) {
	var pointer struct {
		Items []struct {
			ThemeID string `json:"theme_id"`
		} `json:"items"`
	}
	if !readAs(r, api, "/ui_appearances", "application/json", &pointer) || len(pointer.Items) == 0 || pointer.Items[0].ThemeID == "" {
		return theme.Theme{}, false
	}
	var rec struct {
		Tokens any `json:"tokens"`
	}
	if !readAs(r, api, "/ui_themes/"+url.PathEscape(pointer.Items[0].ThemeID), "application/json", &rec) {
		return theme.Theme{}, false
	}
	tokens, errs := readTokens(rec.Tokens)
	clean, problems := theme.Check(tokens, fonts...)
	if len(errs) > 0 || len(problems) > 0 {
		slog.WarnContext(r.Context(), "ui: the stored theme is not in the grammar of the tokens, so the application's theme is served")
		return theme.Theme{}, false
	}
	return clean, true
}

// readAs asks api, as the person of r (the context of r holds them), to GET target in the media type accept and reads a 200 answer of JSON into
// into. Anything else, and an answer longer than maxAnswer, is false.
func readAs(r *http.Request, api http.Handler, target, accept string, into any) bool {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", accept)
	c := &capture{h: http.Header{}, code: http.StatusOK}
	api.ServeHTTP(c, req)
	return c.code == http.StatusOK && !c.over && json.Unmarshal(c.buf.Bytes(), into) == nil
}

// capture is the ResponseWriter of a call made in this process: the status and the body, to a limit.
type capture struct {
	h    http.Header
	code int
	buf  bytes.Buffer
	over bool
}

func (c *capture) Header() http.Header  { return c.h }
func (c *capture) WriteHeader(code int) { c.code = code }
func (c *capture) Write(b []byte) (int, error) {
	if c.buf.Len()+len(b) > maxAnswer {
		c.over = true
		return 0, http.ErrBodyNotAllowed
	}
	return c.buf.Write(b)
}
