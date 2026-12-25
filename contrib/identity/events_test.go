// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// has is a line of log that holds every part.
func has(log string, parts ...string) bool {
next:
	for line := range strings.SplitSeq(log, "\n") {
		for _, p := range parts {
			if !strings.Contains(line, p) {
				continue next
			}
		}
		return true
	}
	return false
}

// A login that fails or passes, a throttled one, a refused and an issued token and a revocation for reuse each write one record, and no
// record holds a password or a token. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestSecurityEventsAreLogged_Spec_ASVS_16_3(t *testing.T) {
	m, pool, _, _, _ := twoClients(t)
	signed(t, m, "bob@example.com", goodPassword, true)
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	req := httptest.NewRequest("POST", "/auth/login", nil)
	const wrong = "not the password at all"
	m.checkLogin(req, "bob@example.com", wrong)
	bob, st, _ := m.checkLogin(req, "bob@example.com", goodPassword)
	if st != loginOK {
		t.Fatal(st)
	}
	p, err := m.loginPair(appCtx(m), bob, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	refresh := func() int {
		return newAgent(t, m).do("POST", "/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {p.refresh}}).Code
	}
	if c := refresh(); c != 200 {
		t.Fatal(c)
	}
	exec(t, pool, `UPDATE identity.token SET used_at = used_at - interval '1 hour' WHERE used_at IS NOT NULL`)
	if c := refresh(); c != 400 {
		t.Fatal(c)
	}
	for range 30 {
		m.checkLogin(req, "bob@example.com", wrong)
	}
	log := buf.String()
	for _, want := range [][]string{
		{"event=login ", "outcome=refused", "user=" + bob, "address=192.0.2.1", "level=WARN"},
		{"event=login ", "outcome=ok", "user=" + bob, "level=INFO"},
		{"event=login ", "outcome=throttled"},
		{"event=token ", "outcome=ok", "path=/token"},
		{"event=token ", "outcome=refused", "status=400"},
		{"event=refresh_reuse", "family=", "level=WARN"},
	} {
		if !has(log, want...) {
			t.Errorf("no record with %v in:\n%s", want, log)
		}
	}
	for _, secret := range []string{wrong, goodPassword, p.refresh, p.access} {
		if strings.Contains(log, secret) {
			t.Errorf("a secret is logged: %q", secret)
		}
	}
}

// The other records of docs/identity.md "Security events", each from the route that writes it. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestEveryOtherSecurityEventIsLogged_Spec_ASVS_16_3(t *testing.T) {
	m, pool, _ := pm(t)
	mailed, box := mailedModule(t, nil)
	signed(t, mailed, "ann@example.com", goodPassword, true)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c, api := newClient(t, pool, nil), rs(t, pool, rsA)
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	// code_reuse
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "notes:read")
	a.token(exchange(code, v, c))
	a.token(exchange(code, v, c))
	// /token, /revoke (a provider's pair is at the root) and /introspect, refused
	for _, path := range []string{"/token", "/revoke"} {
		req := httptest.NewRequest("POST", path, strings.NewReader("grant_type=refresh_token&refresh_token=junk&client_id=nobody&token=junk"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		publicApp(m).ServeHTTP(httptest.NewRecorder(), req)
	}
	if st, _ := askAt(t, m, url.Values{"token": {"junk"}}, basic(api.id, "not the secret")[1]); st != 401 {
		t.Fatal(st)
	}
	// mfa_locked: the failure that reaches the cap
	factorOf(t, m, pool, uid, true)
	exec(t, pool, `UPDATE identity.mfa SET failures = 9`)
	b := newAgent(t, m)
	_, chal = pkce()
	id := reqID(b.do("GET", authz(c, chal), nil))
	w := b.login(id, "ann@example.com", goodPassword)
	ch := regexp.MustCompile(`name="challenge" value="(z0mf_[^"]+)"`).FindStringSubmatch(w.Body.String())
	if ch == nil {
		t.Fatalf("no second step: %d %s", w.Code, w.Body)
	}
	b.do("POST", "/mfa", url.Values{"request": {id}, "csrf": {b.cookies[cookieCSRF]}, "challenge": {ch[1]}, "code": {"000000"}})
	// otp refused, and the throttle of the sixth guess
	otp, sent := askOTP(t, mailed, box, "192.0.2.1:1", "ann@example.com", "reset")
	for range 6 {
		prove(mailed, "192.0.2.9:1", otp, "ann@example.com", "reset", wrongCode(sent), "a brand new password")
	}

	log := buf.String()
	for _, want := range [][]string{
		{"event=code_reuse", "family=", "client_id=" + c.id, "level=WARN"},
		{"event=token ", "outcome=refused", "path=/token"},
		{"event=revoke ", "outcome=refused", "path=/revoke"},
		{"event=introspect ", "outcome=refused", "status=401", "client_id=" + api.id},
		{"event=mfa_locked", "user=" + uid},
		{"event=otp ", "outcome=refused", "purpose=reset"},
		{"event=throttle", "outcome=refused", "kind="},
	} {
		if !has(log, want...) {
			t.Errorf("no record with %v in:\n%s", want, log)
		}
	}
}
