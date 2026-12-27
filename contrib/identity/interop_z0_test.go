// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// consentKind is the hidden field of the consent page that names the kind it shows; the form posts it back.
var consentKind = regexp.MustCompile(`name="kind" value="([^"]*)"`)

// miniClient is a hand-written OAuth client over HTTP: it follows no redirect, keeps the cookies of the provider by hand (they are Secure and the
// test server is plain http) and reads every address from the discovery document, as a client of the MCP authorization flow does.
type miniClient struct {
	t       *testing.T
	base    string
	cookies map[string]string
	http    *http.Client
}

func (c *miniClient) do(method, target, ctype, body string) (int, http.Header, []byte) {
	c.t.Helper()
	target = strings.TrimPrefix(target, "http://localhost") // the addresses of the documents name the issuer: send them to the test server
	if strings.HasPrefix(target, "/") {
		target = c.base + target
	}
	req, _ := http.NewRequest(method, target, strings.NewReader(body))
	req.Host = "localhost"
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range c.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	for _, ck := range res.Cookies() {
		if ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck.Value
		}
	}
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, b
}

func (c *miniClient) form(target string, f url.Values) (int, map[string]any) {
	c.t.Helper()
	st, _, b := c.do("POST", target, "application/x-www-form-urlencoded", f.Encode())
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return st, out
}

// The whole sequence of an MCP-style client with nothing but HTTP: discovery, dynamic registration, authorization code with PKCE (login and consent in
// a browser), token, refresh, revoke. A regression anywhere in the sequence fails here.
func TestAnMCPStyleClientRunsTheWholeSequence_Spec_RFC8414_RFC7591_RFC7636_RFC6749_RFC7009(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 100, 100, visitorRow, grantsTable)
	r.person(t, "ann@example.com")
	c := &miniClient{t: t, base: r.srv.URL, cookies: map[string]string{}, http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}

	// discovery (RFC 8414)
	st, _, b := c.do("GET", "/.well-known/oauth-authorization-server", "", "")
	var meta map[string]any
	if st != 200 || json.Unmarshal(b, &meta) != nil {
		t.Fatalf("discovery: %d %s", st, b)
	}
	addr := func(k string) string {
		s, _ := meta[k].(string)
		if s == "" {
			t.Fatalf("the metadata has no %s: %v", k, meta)
		}
		return s
	}
	// registration (RFC 7591)
	st, _, b = c.do("POST", addr("registration_endpoint"), "application/json",
		`{"redirect_uris":["http://127.0.0.1:8765/cb"],"client_name":"Tool","token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"],"scope":"notes:read offline_access"}`)
	var reg map[string]any
	if st != 201 || json.Unmarshal(b, &reg) != nil || s(reg, "client_id") == "" || reg["client_secret"] != nil {
		t.Fatalf("registration: %d %s", st, b)
	}
	id := s(reg, "client_id")
	// authorization (RFC 6749 4.1, RFC 7636, RFC 8707): the browser goes to login and to the consent page
	verifier := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("v", 32)))
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {"http://127.0.0.1:8765/cb"}, "state": {"xyz"}, "scope": {"notes:read offline_access"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {resource}}
	st, h, _ := c.do("GET", addr("authorization_endpoint")+"?"+q.Encode(), "", "")
	loc := h.Get("Location")
	if st != 303 || !strings.HasPrefix(loc, "/login") {
		t.Fatalf("authorize: %d %v", st, h)
	}
	request := mustQuery(t, loc, "request")
	c.do("GET", loc, "", "")
	st, h, _ = c.do("POST", "/login", "application/x-www-form-urlencoded", url.Values{"request": {request}, "csrf": {c.cookies["__Host-z0_csrf"]}, "username": {"ann@example.com"}, "password": {"correct horse battery"}}.Encode())
	if st != 303 || !strings.HasPrefix(h.Get("Location"), "/consent") {
		t.Fatalf("login: %d %v", st, h)
	}
	if st, _, b = c.do("GET", h.Get("Location"), "", ""); st != 200 || !strings.Contains(string(b), "Tool") {
		t.Fatalf("consent page: %d", st)
	}
	st, h, b = c.do("POST", "/consent", "application/x-www-form-urlencoded", url.Values{"request": {request}, "csrf": {c.cookies["__Host-z0_csrf"]}, "decision": {"approve"}, "kind": {consentKind.FindStringSubmatch(string(b))[1]}, "mark": {consentMark.FindStringSubmatch(string(b))[1]}}.Encode())
	back, _ := url.Parse(h.Get("Location"))
	code := back.Query().Get("code")
	if st != 303 || back.Host != "127.0.0.1:8765" || code == "" || back.Query().Get("state") != "xyz" || back.Query().Get("iss") != addr("issuer") {
		t.Fatalf("consent: %d %v %s", st, h, b)
	}
	// token, refresh (rotation), revoke (RFC 7009)
	refresh := func(rt string) (int, map[string]any) {
		return c.form(addr("token_endpoint"), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {id}})
	}
	revoke := func(token, hint string) int {
		st, _ := c.form(addr("revocation_endpoint"), url.Values{"token": {token}, "token_type_hint": {hint}, "client_id": {id}})
		return st
	}
	alive := func(access string) bool { _, err := r.m.Verify(context.Background(), access); return err == nil }
	st, tok := c.form(addr("token_endpoint"), url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"http://127.0.0.1:8765/cb"}, "code_verifier": {verifier}, "client_id": {id}})
	if st != 200 || s(tok, "access_token") == "" || s(tok, "refresh_token") == "" || tok["token_type"] != "Bearer" || !alive(s(tok, "access_token")) {
		t.Fatalf("token: %d %v", st, tok)
	}
	st, tok2 := refresh(s(tok, "refresh_token"))
	if st != 200 || s(tok2, "refresh_token") == s(tok, "refresh_token") || !alive(s(tok2, "access_token")) {
		t.Fatalf("refresh: %d %v", st, tok2)
	}
	// an access token revoked: that token, with the wrong hint, and the refresh token still works
	if st := revoke(s(tok2, "access_token"), "refresh_token"); st != 200 || alive(s(tok2, "access_token")) {
		t.Fatalf("revoke of the access token: %d", st)
	}
	st, tok3 := refresh(s(tok2, "refresh_token"))
	if st != 200 || !alive(s(tok3, "access_token")) {
		t.Fatalf("refresh after the revoke of an access token: %d %v", st, tok3)
	}
	// a refresh token revoked: its family, the access token made from it, and the refresh itself is refused
	if st := revoke(s(tok3, "refresh_token"), "access_token"); st != 200 || alive(s(tok3, "access_token")) {
		t.Fatalf("revoke of the refresh token: %d", st)
	}
	if st, out := refresh(s(tok3, "refresh_token")); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("refresh after the revoke: %d %v", st, out)
	}
}

func mustQuery(t *testing.T, loc, key string) string {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil || u.Query().Get(key) == "" {
		t.Fatalf("%s: no %s", loc, key)
	}
	return u.Query().Get(key)
}
