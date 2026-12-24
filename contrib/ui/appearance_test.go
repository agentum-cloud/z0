// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

// stylesheet is what a browser sends for the link of a stylesheet in a page of the same origin.
var stylesheet = map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Dest": "style"}

// light is a person who chose the light mode (the stylesheet is the same for every mode).
const light = signedIn + "; z0_mode=light"

func (s *site) post(target, body string) (int, string) {
	s.t.Helper()
	req, err := http.NewRequest("POST", s.srv.URL+target, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Host = "localhost"
	req.Header.Set("Cookie", signedIn)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range fetch {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func writerCSS(stored theme.Theme) string {
	return theme.CSS(theme.Merge(stored, theme.Theme{}, theme.Default()))
}

// The stylesheet is the default while no theme is stored, and the stored theme's values once the pointer names one; the ETag is that of the
// text, a matching If-None-Match is a 304, and a stale one is answered with the new text.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheThemeStylesheetIsTheDefaultThenTheStoredThemeWithItsETag(t *testing.T) {
	s := newSite(t)
	a := s.do("GET", "/app/theme.css", light, stylesheet)
	if a.status != 200 || a.body != writerCSS(theme.Theme{}) {
		t.Fatalf("GET /app/theme.css with no theme stored = %d, %d bytes; want the default, %d bytes", a.status, len(a.body), len(writerCSS(theme.Theme{})))
	}
	// (the Cache-Control is z0's: every answer under the prefix of the pages is no-store; the handler's own is tried in appearance_internal_test.go)
	if ct := a.header.Get("Content-Type"); ct != "text/css; charset=utf-8" || a.header.Get("X-Content-Type-Options") != "nosniff" || !slices.Contains(a.header.Values("Vary"), "Cookie") {
		t.Errorf("Content-Type %q, nosniff %q, Vary %q", ct, a.header.Get("X-Content-Type-Options"), a.header.Values("Vary"))
	}
	old := a.header.Get("ETag")
	if old == "" {
		t.Fatal("no ETag")
	}
	if n := s.do("GET", "/app/theme.css", light, mergeHeaders(stylesheet, map[string]string{"If-None-Match": old})); n.status != 304 || n.body != "" {
		t.Errorf("GET with the ETag of the text = %d with %d bytes; want 304 and none", n.status, len(n.body))
	}

	code, body := s.post("/app/api/ui_themes", `{"name":"wine","tokens":{"light":{"primary":"#7a1f3d"}}}`)
	var rec struct {
		ID string `json:"id"`
	}
	if code != 201 || json.Unmarshal([]byte(body), &rec) != nil || rec.ID == "" {
		t.Fatalf("POST a theme = %d %s", code, body)
	}
	if code, body := s.post("/app/api/ui_appearances", `{"theme_id":"`+rec.ID+`"}`); code != 201 {
		t.Fatalf("POST the pointer = %d %s", code, body)
	}
	clean, problems := theme.Check(theme.Theme{Light: theme.Tokens{"primary": "#7a1f3d"}})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	b := s.do("GET", "/app/theme.css", light, mergeHeaders(stylesheet, map[string]string{"If-None-Match": old}))
	if b.status != 200 || b.body != writerCSS(clean) || b.body == a.body || b.header.Get("ETag") == old {
		t.Fatalf("GET with the stale ETag = %d, ETag %q; want the stored theme's text (200) and a new ETag\n%s", b.status, b.header.Get("ETag"), b.body)
	}
	if n := s.do("GET", "/app/theme.css", light, mergeHeaders(stylesheet, map[string]string{"If-None-Match": b.header.Get("ETag")})); n.status != 304 {
		t.Errorf("GET with the new ETag = %d; want 304", n.status)
	}
	if h := s.do("HEAD", "/app/theme.css", light, stylesheet); h.status != 200 || h.body != "" {
		t.Errorf("HEAD = %d with %d bytes", h.status, len(h.body))
	}
	if p := s.do("POST", "/app/theme.css", signedIn, fetch); p.status != 405 {
		t.Errorf("POST /app/theme.css = %d; want 405", p.status)
	}
}

func mergeHeaders(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range []map[string]string{a, b} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// A browser with no session gets no theme: a navigation is sent to the login as for the page, the link of a page is refused.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheThemeStylesheetNeedsASession(t *testing.T) {
	s := newSite(t)
	if a := s.do("GET", "/app/theme.css", "", navigation); a.status != 303 || a.header.Get("Location") != "/login?return=%2Fapp%2Ftheme.css" || a.body != "" {
		t.Errorf("a navigation with no session = %d to %q with %d bytes; want 303 to the login", a.status, a.header.Get("Location"), len(a.body))
	}
	if a := s.do("GET", "/app/theme.css", "", stylesheet); a.status != 401 || strings.Contains(a.body, "--primary") {
		t.Errorf("a stylesheet with no session = %d; want 401 and no theme", a.status)
	}
	if a := s.do("GET", "/app/theme.css", "__Host-z0_session=unknown; z0_mode=light", stylesheet); a.status != 401 || strings.Contains(a.body, "--primary") {
		t.Errorf("a stylesheet with a session nobody knows = %d; want 401", a.status)
	}
	// the cookie of another site's request is no credential: the theme is not for a frame of another site
	if a := s.do("GET", "/app/theme.css", light, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Dest": "style"}); a.status != 401 {
		t.Errorf("from another site = %d; want 401", a.status)
	}
}

// The page links the theme as the last thing of the head, after the stylesheet of the bundle, so the stored (unlayered) values win.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestThePageLinksTheThemeAfterTheBundleStylesheet(t *testing.T) {
	s := newSite(t, ui.WithPrefix("/console"))
	a := s.do("GET", "/console/x", signedIn, navigation)
	const link = `<link rel="stylesheet" href="/console/theme.css" /></head>`
	bundle := strings.Index(a.body, `.css"`)
	if a.status != 200 || strings.Count(a.body, "/console/theme.css") != 1 || !strings.Contains(a.body, link) || bundle < 0 || bundle > strings.Index(a.body, link) {
		t.Errorf("GET /console/x = %d: the link of the theme is not the last of the head, after the bundle's stylesheet\n%s", a.status, a.body)
	}
	if strings.Contains(a.body, "<style") || strings.Contains(a.body, " style=") {
		t.Errorf("the page holds an inline style:\n%s", a.body)
	}
	if d := s.do("GET", "/console/theme.css", signedIn, stylesheet); d.status != 200 {
		t.Errorf("the theme is served under the prefix: %d", d.status)
	}
}

// The server reads the mode: dark and light are the class of the page, system is none (the script of the head gives it before the first paint),
// and a value that is none of the three is system. Whatever the cookie holds, its text is never written into the page.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheModeCookieSetsTheClassOfThePage(t *testing.T) {
	s := newSite(t)
	for cookie, class := range map[string]string{
		"z0_mode=dark": "dark", "z0_mode=light": "light", "z0_mode=system": "", "": "",
		"z0_mode=Dark": "", "z0_mode=dark x": "", `z0_mode=%22%3E%3Cscript%3Ealert(1)%3C/script%3E`: "", "z0_mode=" + strings.Repeat("dark", 2000): "", "z0_mode=evil": "",
	} {
		a := s.do("GET", "/app", signedIn+"; "+cookie, navigation)
		if want := `<html lang="en" class="` + class + `">`; a.status != 200 || !strings.Contains(a.body, want) {
			t.Errorf("the cookie %.40q: the page has no %s (status %d)", cookie, want, a.status)
		}
		if strings.Contains(a.body, "evil") || strings.Contains(a.body, "alert(1)") || strings.Contains(a.body, strings.Repeat("dark", 100)) {
			t.Errorf("the cookie %.40q: its text is in the page", cookie)
		}
	}
}

// The page of every mode carries the one inline script of the head, with the nonce of the request (the policy allows a script by that nonce
// and by nothing else), which gives the class of the device when the page has none. It holds nothing of the request.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheHeadScriptCarriesTheNonceOfTheRequest(t *testing.T) {
	s := newSite(t)
	for _, cookie := range []string{"z0_mode=system", "z0_mode=dark", "z0_mode=light", "z0_mode=evil", ""} {
		a := s.do("GET", "/app", signedIn+"; "+cookie, navigation)
		m := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(strings.Join(a.header.Values("Content-Security-Policy"), " "))
		if m == nil {
			t.Fatalf("the cookie %q: no nonce in the policy: %v", cookie, a.header.Values("Content-Security-Policy"))
		}
		head := a.body[:strings.Index(a.body, "</head>")]
		open := `<script nonce="` + m[1] + `">`
		i := strings.Index(head, open)
		if i < 0 || strings.Count(head, "<script") != 2 || !strings.Contains(head[i:strings.Index(head[i:], "</script>")+i], "(prefers-color-scheme: dark)") {
			t.Errorf("the cookie %q: the head has no script with the nonce %s that reads the device (or holds another script)\n%s", cookie, m[1], head)
		}
		if strings.Contains(a.body, "__Z0_") {
			t.Errorf("the cookie %q: a nonce placeholder is left in the page", cookie)
		}
	}
}

// The stylesheet holds both modes and no media query, whatever the cookie: the class of the page decides, the one mechanism.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheStylesheetIsTheSameForEveryMode(t *testing.T) {
	s := newSite(t)
	want := s.do("GET", "/app/theme.css", signedIn, stylesheet)
	if want.status != 200 || !strings.Contains(want.body, ".dark {") || strings.Contains(want.body, "@media") || want.body != writerCSS(theme.Theme{}) {
		t.Fatalf("the stylesheet of the mode system = %d:\n%s", want.status, want.body)
	}
	for _, cookie := range []string{light, signedIn + "; z0_mode=dark", signedIn + "; z0_mode=evil"} {
		if a := s.do("GET", "/app/theme.css", cookie, stylesheet); a.body != want.body || a.header.Get("ETag") != want.header.Get("ETag") {
			t.Errorf("the cookie %q gives another stylesheet or ETag", cookie)
		}
	}
}
