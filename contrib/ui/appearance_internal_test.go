// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

type viewerKey struct{}

// themeAPI is the API of a page as a fake: the pointer names theme t1, whose record is rec, and every call must carry the viewer of the page.
func themeAPI(t *testing.T, pointer, rec string, pointerStatus int) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(viewerKey{}) != "ann" {
			t.Errorf("%s was asked with a context that holds no viewer: the theme must be read as the person of the page", r.URL.Path)
		}
		switch r.URL.Path {
		case "/ui_appearances":
			w.WriteHeader(pointerStatus)
			_, _ = io.WriteString(w, pointer)
		case "/ui_themes/t1":
			_, _ = io.WriteString(w, rec)
		default:
			http.NotFound(w, r)
		}
	})
}

func themeCSSFor(t *testing.T, api http.Handler, cookie string) string {
	t.Helper()
	u, err := New([]z0.Interface{UITheme{}, UIAppearance{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/app/theme.css", nil).WithContext(context.WithValue(context.Background(), viewerKey{}, "ann"))
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	w := httptest.NewRecorder()
	u.pages(api).ServeHTTP(w, r)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("GET /app/theme.css = %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" || w.Header().Get("ETag") != "" {
		t.Errorf("Cache-Control %q, ETag %q: the stylesheet of one person is kept nowhere, so nothing is asked about a copy", cc, w.Header().Get("ETag"))
	}
	return w.Body.String()
}

// Whatever the store holds, the answer is a whole stylesheet: the stored theme when it is in the grammar and over the floor, else the default.
func TestAStoredThemeThatCannotBeServedYieldsTheDefault(t *testing.T) {
	t.Parallel()
	const pointer = `{"items":[{"id":"p1","theme_id":"t1"}]}`
	def := theme.CSS(theme.Merge(theme.Theme{}, theme.Theme{}, theme.Default()))
	stored := theme.Theme{Light: theme.Tokens{"primary": "#7a1f3d"}}
	clean, problems := theme.Check(stored)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	good := theme.CSS(theme.Merge(clean, theme.Theme{}, theme.Default()))
	if good == def {
		t.Fatal("the test theme changes nothing")
	}
	const light = "z0_mode=light" // the stylesheet is the same for every mode
	for name, c := range map[string]struct {
		pointer, rec string
		status       int
		want         string
	}{
		"a stored theme":            {pointer, `{"tokens":{"light":{"primary":"#7a1f3d"}}}`, 200, good},
		"no pointer":                {`{"items":[]}`, ``, 200, def},
		"the pointer is refused":    {`{"title":"forbidden"}`, ``, 403, def},
		"the pointer is no JSON":    {`<html>`, ``, 200, def},
		"the theme is not a record": {pointer, `{"title":"not found"}`, 200, def},
		"a value that is no token":  {pointer, `{"tokens":{"light":{"primary":"red;}body{display:none"}}}`, 200, def},
		"a url in a value":          {pointer, `{"tokens":{"light":{"primary":"url(https://evil.test/x)"}}}`, 200, def},
		"a good token beside a bad": {pointer, `{"tokens":{"light":{"primary":"#7a1f3d","ring":"url(https://evil.test/x)"}}}`, 200, def},
		"a good group beside a bad": {pointer, `{"tokens":{"light":{"primary":"#7a1f3d"},"evil":{"primary":"#1f2e44"}}}`, 200, def},
		"a group of no theme":       {pointer, `{"tokens":{"evil":{"primary":"#1f2e44"}}}`, 200, def},
		"tokens that are no map":    {pointer, `{"tokens":["a"]}`, 200, def},
		"no tokens":                 {pointer, `{}`, 200, def},
		"under the contrast floor":  {pointer, `{"tokens":{"light":{"background":"#ffffff","foreground":"#fefefe"}}}`, 200, def},
	} {
		if got := themeCSSFor(t, themeAPI(t, c.pointer, c.rec, c.status), light); got != c.want || !strings.Contains(got, "--primary:") {
			t.Errorf("%s: the stylesheet is not the expected one:\n%s", name, got)
		}
	}
}

// A page asks for the theme's own mode: no cookie, and any cookie that is not light or dark, is the mode of the device.
func TestTheModeIsLightDarkOrSystemAndNothingElse(t *testing.T) {
	t.Parallel()
	for cookie, want := range map[string]string{
		"": modeSystem, "z0_mode=light": modeLight, "z0_mode=dark": modeDark, "z0_mode=system": modeSystem,
		"z0_mode=Dark": modeSystem, "z0_mode=dark x": modeSystem, `z0_mode="dark"`: modeDark, "z0_mode=": modeSystem,
		"z0_mode=dark%22%3E%3Cscript%3E": modeSystem, "z0_mode=" + strings.Repeat("a", 5000): modeSystem, "other=dark": modeSystem,
	} {
		r := httptest.NewRequest("GET", "/app", nil)
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		if got := modeOf(r); got != want {
			t.Errorf("the cookie %.40q is the mode %q; want %q", cookie, got, want)
		}
	}
}
