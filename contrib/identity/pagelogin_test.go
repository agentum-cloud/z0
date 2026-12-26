// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The lists of the witness of the law: what core sends and an escaped name are right, another host in each of its spellings, a path outside the prefix, a
// dot segment however it is written, a control character and an address that does not decode are not.
var (
	goodReturns = []string{"/app", "/app/", "/app/invoices", "/app/invoices?status=open&q=%2F%2Fx", "/app/t%C3%BAi/7#lines", "/app/x?y=1", "/app#/.."}
	badReturns  = []string{"", "//evil.example", "//evil.example/app", "//@/app", "//app/app", `/\evil.example`, `\\evil.example`, "https://evil.example/app/", "javascript:alert(1)",
		"/orders", "/apple", "/", "/app/../orders", "/app/%2e%2E/orders", "/app/.%2e/orders", "/app/x%2f..%2f..%2forders", "/app//evil.example", "/app/\nx", "/app/\tx", "/app/%zz",
		"%2fapp/x", " /app", "/app/x?q=\\", "/app/x?q=\u00fa", "/app/x\\..\\..\\orders", "/app/x?q=\xff", "/app/?q=" + strings.Repeat("a", maxReturn)}
)

// Law: PageLogin.return_witness
// The control, the path of a parsed address: PageLogin.parsed_path_rule_leaves.
func TestAReturnIsJudgedOnItsText(t *testing.T) {
	t.Parallel()
	for _, s := range goodReturns {
		if !returnOK("/app", s) {
			t.Errorf("%q is refused", s)
		}
	}
	for _, s := range badReturns {
		if returnOK("/app", s) {
			t.Errorf("%.60q is accepted", s)
		}
	}
	// a prefix with a letter beyond ASCII is written escaped, and that address passes the guard
	m := &Identity{opt: options{prefix: "/b\u00e0n"}}
	if to := m.land("//evil.example"); to != "/b%C3%A0n" || m.land(to) != to || !returnOK("/b\u00e0n", to+"/x") {
		t.Errorf("a refused return lands on %q", to)
	}
	for _, p := range []string{"", "/", "app", "/app/", "/a/../b", "/a?b", "/a#b", "/a%20b", `/a\b`} {
		if checkPagesPrefix(p) == nil {
			t.Errorf("the prefix %q is accepted", p)
		}
	}
}

// The values of the tokens of the module's pages are those of the default theme of z0 UI, light and dark: the theme is written in one place
// (contrib/ui/theme/default.json, from which theme.default.css is generated), and a value that differs here fails.
func TestThePagesHaveTheTokensOfTheDefaultTheme(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../ui/web/src/theme.default.css")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("the module outside its repository: there is no theme to compare with")
	}
	if err != nil {
		t.Fatal(err)
	}
	token := regexp.MustCompile(`(--[a-z0-9-]+): ([^;]+);`)
	read := func(css, from string) map[string]string {
		_, css, ok := strings.Cut(css, from)
		if !ok {
			t.Fatalf("no %q in the stylesheet", from)
		}
		css, _, _ = strings.Cut(css, "}")
		out := map[string]string{}
		for _, m := range token.FindAllStringSubmatch(css, -1) {
			out[m[1]] = m[2]
		}
		return out
	}
	for name, at := range map[string][2]string{"light": {":root {", ":root {"}, "dark": {".dark {", "dark) {\n  :root {"}} {
		theme, own := read(string(b), at[0]), read(pageStyle, at[1])
		if len(own) < 15 {
			t.Fatalf("%s: the pages have %d tokens: nothing was compared", name, len(own))
		}
		for k, v := range own {
			if theme[k] != v {
				t.Errorf("%s: %s is %q here and %q in the theme", name, k, v, theme[k])
			}
		}
	}
}

// Every page carries the one stylesheet and nothing else of a style, and the policy allows its very bytes by their hash: html/template changes none.
func TestThePolicyOfAPageAllowsItsOwnStyleAlone(t *testing.T) {
	t.Parallel()
	m := &Identity{cfg: Config{Prefix: "/auth", Issuer: "https://id.example.com"}, opt: options{prefix: "/app", appName: `Notes & <b>co</b>`}}
	m.tmpl = m.templates()
	for _, paged := range []bool{false, true} {
		m.paged.Store(paged)
		for name, data := range map[string]any{"login": Page{NoFactor: true, Failed: true}, "mfa": Page{Failed: true, Locked: true}, "mfa_enrol": Page{}, "recovery_codes": Page{}, "consent": Page{},
			"enrolled": "/account", "passkey": newPasskey{}, "form": formView{Once: true}, "account": accountPage{}, "logout": map[string]any{}, "stayed": nil, "signedout": nil, "error": errorText{Message: "gone"}} {
			w := httptest.NewRecorder()
			m.render(w, http.StatusOK, name, data)
			body := w.Body.String()
			style := regexp.MustCompile(`(?s)<style>(.*)</style>`).FindStringSubmatch(body)
			if style == nil || !strings.Contains(baseCSP, hashSource(style[1])) || !strings.Contains(pageCSP, hashSource(style[1])) || strings.Contains(body, "style=") {
				t.Errorf("%s: the style of the page is not the one the policy allows", name)
			}
			script := regexp.MustCompile(`(?s)<script>(.*)</script>`).FindStringSubmatch(body)
			want := map[string]string{"login": pageCSP, "mfa": pageCSP, "recovery_codes": accountCSP, "passkey": accountCSP, "form": accountCSP, "account": accountCSP}[name]
			if (script != nil) != (want != "") || script != nil && !strings.Contains(want, "script-src "+hashSource(script[1])+";") {
				t.Errorf("%s: the script of the page is not the one its policy allows", name)
			}
			if !strings.HasSuffix(strings.TrimSpace(body), "</html>") || !strings.Contains(body, "Notes &amp; &lt;b&gt;co&lt;/b&gt;") {
				t.Errorf("%s: the page is not whole, or does not name the application: %s", name, body)
			}
			if link := strings.Contains(body, `href="/login?return=%2Fapp"`) || strings.Contains(body, `href="/app"`); link != (paged && (name == "error" || name == "signedout" || name == "stayed" || name == "account")) {
				t.Errorf("%s, with pages %v: a link to the application's pages: %v", name, paged, link)
			}
		}
	}
	if m.opt.appName = ""; m.appName() != "id.example.com" {
		t.Errorf("with no name the pages say %q", m.appName())
	}
}
