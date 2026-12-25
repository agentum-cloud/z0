// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"
)

// An unverified user with the right password is refused with the very answer of a wrong password: a pre-hijack (signing up with a
// victim's address and a password of one's own) gets no token, and the answer tells nothing.
func TestLoginRequiresAVerifiedEmail(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	signed(t, m, "unverified@example.com", goodPassword, false)
	id := signed(t, m, "verified@example.com", goodPassword, true)

	wc, wbody, _ := post(m, "/auth/login", "192.0.2.1:1", cr("verified@example.com", "wrong password"))
	uc, ubody, _ := post(m, "/auth/login", "192.0.2.2:1", cr("unverified@example.com", goodPassword))
	nc, nbody, _ := post(m, "/auth/login", "192.0.2.3:1", cr("nobody@example.com", goodPassword))
	if wc != 401 || uc != 401 || nc != 401 || ubody != wbody || nbody != wbody || !strings.Contains(wbody, "invalid_credentials") {
		t.Fatalf("wrong %d %s; unverified %d %s; unknown %d %s", wc, wbody, uc, ubody, nc, nbody)
	}
	if c, body, _ := post(m, "/auth/login", "192.0.2.4:1", cr("verified@example.com", goodPassword)); c != 200 || !strings.Contains(body, "z0at_") {
		t.Errorf("verified %s: %d %s", id, c, body)
	}
}

func TestLoginOfAnUnverifiedUserWhenAllowed(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), func(c *Config) { c.AllowUnverifiedLogin = true })
	id := signed(t, m, "unverified@example.com", goodPassword, false)
	if c, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("unverified@example.com", goodPassword)); c != 200 || !strings.Contains(body, "z0at_") {
		t.Errorf("%s: %d %s", id, c, body)
	}
}

// A signup through the route leaves an unverified user: it cannot log in until its address is verified.
func TestSignupLeavesAnUnverifiedUser(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	if c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr("new@example.com", goodPassword)); c != 202 {
		t.Fatalf("%d %s", c, body)
	}
	a, _, ok, err := m.account(context.Background(), "new@example.com")
	if err != nil || !ok || a.EmailVerifiedAt != nil {
		t.Fatalf("%+v %v %v", a, ok, err)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.2:1", cr("new@example.com", goodPassword)); c != 401 {
		t.Errorf("login before verification: %d", c)
	}
	if changed, err := m.MarkVerified(appCtx(m), a.ID, false); err != nil || !changed {
		t.Fatalf("markVerified: %v %v", changed, err)
	}
	// the password set before the proof may be a stranger's: it is gone, the owner sets one of their own
	if c, _, _ := post(m, "/auth/login", "192.0.2.3:1", cr("new@example.com", goodPassword)); c != 401 {
		t.Errorf("login with a password set before verification: %d", c)
	}
	if changed, err := m.MarkVerified(appCtx(m), a.ID, false); err != nil || changed {
		t.Errorf("markVerified twice: %v %v", changed, err)
	}
	var version int
	if err := m.pool.QueryRow(context.Background(), `SELECT version FROM users WHERE id = $1`, a.ID).Scan(&version); err != nil || version != 2 { // the proof and the stamp of credentials_changed_at are ONE patch of the person (a record is written once in a Do)
		t.Errorf("version after markVerified: %d %v", version, err)
	}
}

// A user the application makes has no password: no login, whatever the password, until a reset sets one.
func TestCreateUserVerifiedOption(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := appCtx(m) // CreateUser writes through z0.Do: the context of the app
	u, err := m.CreateUser(ctx, "ann@example.com", true)
	if err != nil || u.EmailVerifiedAt == nil {
		t.Fatalf("%+v %v", u, err)
	}
	a, hash, ok, err := m.account(ctx, "ann@example.com")
	if err != nil || !ok || a.EmailVerifiedAt == nil || hash != "" {
		t.Errorf("%+v %q %v %v", a, hash, ok, err)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 401 {
		t.Errorf("a user with no password logged in: %d", c)
	}
	if u, _ := m.CreateUser(ctx, "bob@example.com", false); u.EmailVerifiedAt != nil {
		t.Errorf("unverified by default: %+v", u)
	}
}
