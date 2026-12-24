// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

const (
	themePath  = "/theme.css" // under the prefix: the stylesheet of the theme in force, for the person who opened the page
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
// colours. It is private to the person (their rules decide what they may read), always asked again and answered 304 when it is unchanged. It
// holds both modes (`:root` and `.dark`) whatever the mode of the person: the class of the page decides which applies.
func (u *UI) serveTheme(w http.ResponseWriter, r *http.Request, api http.Handler) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	res, fonts := u.resolve(r, api)
	css := theme.CSS(res, fonts...)
	sum := sha256.Sum256([]byte(css))
	h := w.Header()
	h.Set("Content-Type", "text/css; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	h.Add("Vary", "Cookie")
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader(css))
}

// resolve is the effective tokens for the request and the font families a stack may name: the stored theme over the application's own over z0's
// default. The application's own tokens are checked as at the write of a theme; while they are unfit, z0's default alone is served. A stored
// theme that cannot be read, is not in the closed grammar or falls under the contrast floor is not served: the theme of the application is.
func (u *UI) resolve(r *http.Request, api http.Handler) (theme.Resolved, []string) {
	base, fonts := theme.Theme{}, []string(nil)
	if clean, err := u.base.checkBase(); err == nil {
		base, fonts = clean, u.base.Fonts
	}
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
