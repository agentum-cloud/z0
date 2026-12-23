// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A signup of a new address and of a taken one answer the same status and the same body, run the same statements, make no second
// user and take the same time class.
//
//testhygiene:serial it compares the statements and the time of two runs; under load the outbox runner's claim fell into one of them
func TestSignupDoesNotTellWhoIsKnown(t *testing.T) {
	rec := &recorder{}
	m := newModule(t, newDB(t, rec), nil)
	signed(t, m, "taken@example.com", goodPassword, true)

	var codes [2]int
	var bodies [2]string
	var stmts [2][]string
	var took [2]time.Duration
	served(m) // the app first: making it is not part of the first answer's time
	for i, email := range []string{"taken@example.com", "fresh@example.com"} {
		rec.take()
		start := time.Now()
		codes[i], bodies[i], _ = post(m, "/auth/signup", "192.0.2.1:1", cr(email, "another password 1"))
		took[i] = time.Since(start)
		stmts[i] = rec.take()
	}
	for i := range bodies { // the challenge is random: the rest of the body is the same
		bodies[i] = regexp.MustCompile(`"challenge":"[A-Za-z0-9_-]{43}"`).ReplaceAllString(bodies[i], `"challenge":"X"`)
	}
	if codes[0] != 202 || codes[1] != 202 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], `"challenge"`) {
		t.Fatalf("known %d %s; unknown %d %s", codes[0], bodies[0], codes[1], bodies[1])
	}
	if strings.Join(stmts[0], "\n") != strings.Join(stmts[1], "\n") {
		t.Errorf("the statements differ:\nknown:\n%s\nunknown:\n%s", strings.Join(stmts[0], "\n"), strings.Join(stmts[1], "\n"))
	}
	if took[0]*3 < took[1] || took[1]*3 < took[0] {
		t.Errorf("known %v, unknown %v", took[0], took[1])
	}
	var n int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE email_key = 'taken@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("a second user for a taken address: %d %v", n, err)
	}
	// the taken user keeps its password: the stranger's signup changed nothing
	if c, _, _ := post(m, "/auth/login", "192.0.2.2:1", cr("taken@example.com", goodPassword)); c != 200 {
		t.Errorf("the owner's login after a stranger's signup: %d", c)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.3:1", cr("taken@example.com", "another password 1")); c != 401 {
		t.Errorf("the stranger's password works: %d", c)
	}
	// the same address in another spelling is the same known address
	challenge := regexp.MustCompile(`"challenge":"[A-Za-z0-9_-]{43}"`)
	if c, b, _ := post(m, "/auth/signup", "192.0.2.4:1", cr("TAKEN@Example.com", "another password 1")); c != 202 || challenge.ReplaceAllString(b, `"challenge":"X"`) != bodies[0] {
		t.Errorf("another spelling: %d %s", c, b)
	}
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d users, want the taken one and the fresh one", n)
	}
}

// Without SignupOpen the route does not exist, for known and unknown addresses alike; the login route still works.
func TestSignupClosed(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), func(c *Config) { c.SignupOpen = false })
	signed(t, m, "ann@example.com", goodPassword, true)
	for _, email := range []string{"ann@example.com", "new@example.com", "not an email"} {
		c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr(email, goodPassword))
		if c != 404 || !strings.Contains(body, "no_such_path") {
			t.Errorf("%s: %d %s", email, c, body)
		}
	}
	var n int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil || n != 1 {
		t.Errorf("a closed signup made a user: %d %v", n, err)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.2:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Errorf("login: %d", c)
	}
}

// Signup and login answer the same way for an address EmailKey refuses as for any other wrong thing; they never panic or 500.
func TestRefusedEmails(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	for _, email := range []string{"", "a@b", "ann@ex\u00e4mple.com", "\uff41nn@example.com", "ann@example.com\u202e", "a\u200bnn@example.com", "ann@@example.com", strings.Repeat("a", 300) + "@example.com"} {
		if c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr(email, goodPassword)); c != 400 || !strings.Contains(body, "invalid_record") {
			t.Errorf("signup %q: %d %s", email, c, body)
		}
		// the 400 is the declared Body's static refusal (a control character, more than 254 characters): it says nothing of any account and counts nothing
		if c, body, _ := post(m, "/auth/login", "192.0.2.2:1", cr(email, goodPassword)); c != 401 && c != 429 && (c != 400 || !strings.Contains(body, "invalid_record")) {
			t.Errorf("login %q: %d %s", email, c, body)
		}
	}
}
