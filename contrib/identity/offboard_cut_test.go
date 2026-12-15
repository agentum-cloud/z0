// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The four actions of an administrator write marks (users.sessions_valid_after, factors_reset_at, disabled_at): these tests write the marks as the commit
// of the action does (the route of core and the Hook are tested in offboard_z0_test.go), and present a credential made BEFORE them. Review of 18.2d-3,
// findings H1 and H4: laws whose code was right but whose tests stayed green when the code was removed.

// Go test 5 (Lean L-b, end_sessions_ends_sessions, the browser family): the cookie of a login made before end_sessions, before factor_reset, and before
// a disable and an enable is no session at a route of the cookie (the consent page of the request, the account page). The control is the same cookie
// before the mark. Mutation: `created_at > cutS` dropped from `browser` and `browserLive` (browser.go).
func TestAMarkEndsTheCookieOfBefore(t *testing.T) {
	t.Parallel()
	for name, marks := range map[string][]string{
		"end_sessions":        {`sessions_valid_after = now()`},
		"factor_reset":        {`factors_reset_at = now()`},
		"disable then enable": {`disabled_at = now(), sessions_valid_after = now()`, `disabled_at = NULL`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			c := newClient(t, pool, nil)
			a := newAgent(t, m)
			_, chal := pkce()
			id := reqID(a.do("GET", authz(c, chal), nil))
			if w := a.login(id, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther || a.cookies[cookieSession] == "" {
				t.Fatalf("the login: %d %s", w.Code, w.Body.String())
			}
			routes := []string{"/consent?request=" + url.QueryEscape(id), "/account"}
			for _, route := range routes {
				if w := a.do("GET", route, nil); w.Code != http.StatusOK {
					t.Fatalf("the cookie before the mark at %s: %d: the test would prove nothing", route, w.Code)
				}
			}
			for _, set := range marks {
				exec(t, pool, `UPDATE users SET `+set+` WHERE id = $1`, uid)
			}
			for _, route := range routes {
				if w := a.do("GET", route, nil); w.Code == http.StatusOK {
					t.Errorf("after %s the cookie of before is a session at %s", name, route)
				}
			}
		})
	}
}

// Go test 4 (Lean mark_without_floor_breaks, the mfa and otp terms of identity.issued_max): a factor confirmed, and a code opened, by a replica whose clock
// leads (one second ahead of the mark's) are still under the mark the trigger writes: the floor reads them. Mutations: the term of identity.mfa, and the term
// of identity.otp, dropped from issued_max (migrations/20261231000000_identity_user_marks.sql).
func TestTheFloorOfAMarkIsAboveTheFactorAndTheCodeOfAClockThatLeads(t *testing.T) {
	t.Parallel()
	t.Run("a factor and its recovery codes, before factor_reset", func(t *testing.T) {
		t.Parallel()
		m, pool, _ := pm(t)
		uid := signed(t, m, "ann@example.com", goodPassword, true)
		recovery := strings.Repeat("R", recoveryChars)
		factorOf(t, m, pool, uid, true, recovery)
		exec(t, pool, `UPDATE users SET mfa_confirmed_at = now() + interval '1 second' WHERE id = $1`, uid)
		live := func() (factor, codes int) {
			return countWhere(t, pool, "users", "id = $1 AND identity.factor_on(id)", uid), countWhere(t, pool, "identity.recovery", "user_id = $1 AND used_at IS NULL AND identity.factor_on(user_id)", uid)
		}
		if f, c := live(); f != 1 || c != 1 {
			t.Fatalf("before the reset %d factors and %d recovery codes live: the test would prove nothing", f, c)
		}
		exec(t, pool, `UPDATE users SET factors_reset_at = now() WHERE id = $1`, uid)
		if f, c := live(); f != 0 || c != 0 {
			t.Errorf("after the reset %d factors and %d recovery codes of a clock that leads are live", f, c)
		}
	})
	t.Run("an open code, before end_sessions", func(t *testing.T) {
		t.Parallel()
		m, pool, _ := pm(t)
		uid := signed(t, m, "ann@example.com", goodPassword, true)
		d := idDigest(strings.Repeat("c", 43))
		exec(t, pool, `INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, expires_at, created_at)
			VALUES ($1, $1, $2, 'ann@example.com', 'reset', now() + interval '1 hour', now() + interval '1 second')`, d, uid)
		judged := func() int {
			return countWhere(t, pool, "identity.otp o", judgeable("10"), d, "ann@example.com", "reset")
		}
		if judged() != 1 {
			t.Fatal("the code is not judgeable before the mark: the test would prove nothing")
		}
		exec(t, pool, `UPDATE users SET sessions_valid_after = now() WHERE id = $1`, uid)
		if judged() != 0 {
			t.Error("a code opened by a clock that leads is judgeable after the mark")
		}
	})
}
