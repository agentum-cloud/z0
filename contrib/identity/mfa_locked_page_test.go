// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The page of a locked factor says to use a recovery code, and takes one.
func TestMFALoginPageSaysTheFactorIsLocked(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	recovery := strings.Repeat("B", recoveryChars)
	factorOf(t, m, pool, uid, true, recovery)
	if _, err := pool.Exec(context.Background(), `UPDATE identity.mfa SET failures = 100`); err != nil {
		t.Fatal(err)
	}
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "scope", "openid email"), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	ch := regexp.MustCompile(`name="challenge" value="(z0mf_[^"]+)"`).FindStringSubmatch(w.Body.String())
	if ch == nil {
		t.Fatalf("the password at the page: %d %s", w.Code, w.Body.String())
	}
	form := func(code string) url.Values {
		return url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "challenge": {ch[1]}, "code": {code}}
	}
	if w = a.do("POST", "/mfa", form("000000")); w.Code != 401 || !strings.Contains(w.Body.String(), `id="locked"`) || a.cookies[cookieSession] != "" {
		t.Fatalf("a code of a locked factor: %d %s", w.Code, w.Body.String())
	}
	if w = a.do("POST", "/mfa", form(recovery)); w.Code != 303 || a.cookies[cookieSession] == "" {
		t.Fatalf("a recovery code: %d %s", w.Code, w.Body.String())
	}
}
