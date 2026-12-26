// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

// image is what a browser sends for the icon of the tab.
var image = map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Dest": "image"}

func encoding(said string) map[string]string { return map[string]string{"Accept-Encoding": said} }

func unzipped(t *testing.T, body string) string {
	t.Helper()
	z, err := gzip.NewReader(strings.NewReader(body))
	if err != nil {
		t.Fatalf("no gzip: %v", err)
	}
	text, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// The scripts, the stylesheets and the theme go out in gzip to who reads it, and as they are to who does not; both say that the answer is by the encoding, so
// that a cache in between keeps the two apart. What is of the person, the page and the API, is never compressed: its size would tell a secret of it, letter by
// letter, to a site that chose what stands beside it.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheTextsOfTheBundleGoOutInGzipAndTheAPIDoesNot(t *testing.T) {
	own := bytes.Repeat([]byte("start('a page of an application')\n"), 200)
	embedded, app := newSite(t), newSite(t, ui.Bundle(built(map[string][]byte{"main-1a.js": own})))
	files, err := filepath.Glob("dist/index-*.*s")
	if err != nil || len(files) != 2 {
		t.Fatalf("the bundle has %v (%v); want a script and a stylesheet", files, err)
	}
	type file struct {
		site               *site
		target, want, kind string
	}
	all := []file{
		{embedded, "/app/theme.css", writerCSS(theme.Theme{}), "text/css; charset=utf-8"},
		{app, "/app-assets/main-1a.js", string(own), "text/javascript; charset=utf-8"},
	}
	for _, name := range files {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, file{embedded, "/app-assets/" + path.Base(name), string(text), map[string]string{".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8"}[path.Ext(name)]})
	}
	for _, f := range all {
		for _, method := range []string{"GET", "HEAD"} {
			for said, packed := range map[string]bool{"gzip, deflate, br": true, "gzip;q=0": false, "identity": false} {
				a := f.site.do(method, f.target, signedIn, stylesheet, encoding(said))
				name := method + " " + f.target + " of who says " + said
				if got := a.header.Get("Content-Encoding"); a.status != 200 || (got == "gzip") != packed || (got != "" && got != "gzip") {
					t.Errorf("%s = %d, Content-Encoding %q", name, a.status, got)
				}
				if !slices.Contains(a.header.Values("Vary"), "Accept-Encoding") || a.header.Get("Content-Type") != f.kind || a.header.Get("ETag") != "" {
					t.Errorf("%s: Vary %q, Content-Type %q, ETag %q", name, a.header.Values("Vary"), a.header.Get("Content-Type"), a.header.Get("ETag"))
				}
				length, err := strconv.Atoi(a.header.Get("Content-Length"))
				if err != nil || (method == "GET" && length != len(a.body)) || (packed && length*2 > len(f.want)) || (!packed && length != len(f.want)) {
					t.Errorf("%s: Content-Length %q of %d bytes (%d as they are)", name, a.header.Get("Content-Length"), len(a.body), len(f.want))
				}
				if method == "HEAD" {
					continue
				}
				if packed {
					a.body = unzipped(t, a.body)
				}
				if a.body != f.want {
					t.Errorf("%s: another text", name)
				}
			}
		}
	}
	// a part of a file is a part of the form it is sent in, and says how long it is
	if a := embedded.do("GET", all[2].target, "", encoding("gzip"), map[string]string{"Range": "bytes=0-9"}); a.status != 206 || len(a.body) != 10 || a.header.Get("Content-Length") != "10" {
		t.Errorf("a range = %d with %d bytes, Content-Length %q", a.status, len(a.body), a.header.Get("Content-Length"))
	}
	// a condition that fails has no body, and does not say that one comes
	for _, header := range []string{"If-Match", "If-Unmodified-Since"} {
		for _, f := range all[1:] {
			a := f.site.do("GET", f.target, "", encoding("gzip"), map[string]string{header: `"x"`})
			if length := a.header.Get("Content-Length"); (a.status == 412) != (header == "If-Match") || a.status == 412 && (a.body != "" || length != "" && length != "0") || a.status == 200 && unzipped(t, a.body) != f.want {
				t.Errorf("GET %s with %s = %d, %d bytes, Content-Length %q", f.target, header, a.status, len(a.body), length)
			}
		}
	}
	for target, headers := range map[string]map[string]string{"/app": navigation, "/app/api/ui_themes": fetch, "/app/api/": fetch} {
		if a := embedded.do("GET", target, signedIn, headers, encoding("gzip")); a.status != 200 || a.header.Get("Content-Encoding") != "" {
			t.Errorf("GET %s = %d, Content-Encoding %q; want none", target, a.status, a.header.Get("Content-Encoding"))
		}
	}
}

var preloads = regexp.MustCompile(`<link rel="preload" as="font" type="font/woff2" crossorigin href="(/app-assets/inter-latin-wght-normal-[^"]+\.woff2)" />`)

// The head tells the browser what it would else learn too late: the font, the ground of the mode, and that its text may grow.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheHeadOfThePage(t *testing.T) {
	s := newSite(t)
	for cookie, scheme := range map[string]string{"": "light dark", "; z0_mode=dark": "dark", "; z0_mode=light": "light", "; z0_mode=red": "light dark"} {
		a := s.do("GET", "/app", signedIn+cookie, navigation)
		head, _, _ := strings.Cut(a.body, "</head>")
		for _, want := range []string{`<meta name="color-scheme" content="` + scheme + `" />`, `<meta name="text-scale" content="scale" />`, `<link rel="icon" type="image/svg+xml" href="/app/icon.svg" />`} {
			if strings.Count(head, want) != 1 {
				t.Errorf("with the cookie %q the head has not one %s\n%s", cookie, want, head)
			}
		}
		if got := a.header.Get("Cross-Origin-Opener-Policy"); got != "" {
			t.Errorf("Cross-Origin-Opener-Policy %q: the way from here to the login hangs in WebKit (pages.go)", got)
		}
		fonts := preloads.FindAllStringSubmatch(head, -1)
		if len(fonts) != 1 {
			t.Fatalf("the head asks for %d fonts at once; want the latin one\n%s", len(fonts), head)
		}
		if f := s.do("GET", fonts[0][1], ""); f.status != 200 || f.header.Get("Content-Type") != "font/woff2" {
			t.Errorf("GET %s = %d %s", fonts[0][1], f.status, f.header.Get("Content-Type"))
		}
	}
	// a build of an application with no such file asks for none
	if a := newSite(t, ui.Bundle(built(nil))).do("GET", "/app", signedIn, navigation); a.status != 200 || strings.Contains(a.body, `rel="preload"`) {
		t.Errorf("GET /app of a build with another font = %d\n%s", a.status, a.body)
	}
}

// The icon has the letters of the application in the colours of the theme, by the mode of the person. Who is not signed in learns no letter of it.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheIconIsTheApplicationsAndForWhoIsSignedIn(t *testing.T) {
	s := newSite(t, ui.WithName("<Quarry &Sons"))
	all := theme.Merge(theme.Theme{}, theme.Theme{}, theme.Default())
	for cookie, tokens := range map[string]theme.Tokens{"": all.Light, "; z0_mode=light": all.Light, "; z0_mode=dark": all.Dark} {
		a := s.do("GET", "/app/icon.svg", signedIn+cookie, image)
		if a.status != 200 || a.header.Get("Content-Type") != "image/svg+xml" || a.header.Get("Cache-Control") != "no-store" || a.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET the icon = %d %v", a.status, a.header)
		}
		if !strings.Contains(a.body, `fill="`+tokens["sidebar-primary"]+`"/>`) || !strings.Contains(a.body, `fill="`+tokens["sidebar-primary-foreground"]+`">&lt;&amp;</text>`) {
			t.Errorf("with the cookie %q the icon is %s", cookie, a.body)
		}
	}
	for name, a := range map[string]answer{"with no session": s.do("GET", "/app/icon.svg", "", image), "with one that nobody knows": s.do("GET", "/app/icon.svg", "__Host-z0_session=unknown", image)} {
		if a.status == 200 || strings.Contains(a.body, "&lt;") || strings.Contains(a.body, "Quarry") {
			t.Errorf("GET the icon %s = %d %s", name, a.status, a.body)
		}
	}
	if a := s.do("POST", "/app/icon.svg", signedIn, fetch); a.status != 405 {
		t.Errorf("POST the icon = %d; want 405", a.status)
	}
}
