// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"net/url"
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
func TestSecurityEventsAreLogged_Spec_ASVS_16_3(t *testing.T) {
	ctx := context.Background()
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
	p, err := m.loginPair(ctx, bob, "pwd")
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
