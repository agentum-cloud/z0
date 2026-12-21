// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// mfaStored is a stored-settings rig with a key encryption key and one user who has a confirmed factor.
func mfaStored(t *testing.T) (r *storedRig, secret []byte) {
	t.Helper()
	r = newStoredRig(t, nil, nil)
	_, tk := r.user(t, "ann@example.com")
	secret, _ = r.confirmed(t, s(tk, "access_token"))
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	return r, secret
}

// password asks the first factor of the user and returns the answer, the throttle emptied first.
func (r *storedRig) password(t *testing.T) (int, map[string]any) {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	c, out := r.login(t, "ann@example.com", "correct horse battery")
	return c, out
}

// identity.mfa.pending_ttl changes the answer and the end of the pending row.
func TestMFAPendingTTLIsASetting(t *testing.T) {
	t.Parallel()
	r, _ := mfaStored(t)
	if _, out := r.password(t); out["expires_in"] != float64(300) {
		t.Fatalf("none stored is five minutes: %v", out)
	}
	r.set(t, "identity.mfa.pending_ttl", "120000")
	until(t, "expires_in 120", func() bool { _, out := r.password(t); return out["expires_in"] == float64(120) })
	var secs float64
	if err := r.pool.QueryRow(context.Background(), `SELECT extract(epoch FROM expires_at - now()) FROM token WHERE kind = 'mfa' ORDER BY expires_at LIMIT 1`).Scan(&secs); err != nil || secs > 121 || secs < 100 {
		t.Errorf("the row ends in %v s: %v", secs, err)
	}
}

// identity.mfa.pending_attempts: a wrong code is counted on the row, and the row takes that many.
func TestMFAPendingAttemptsIsASetting(t *testing.T) {
	t.Parallel()
	r, secret := mfaStored(t)
	second := func() int {
		r.sql(t, `DELETE FROM attempt`)
		_, out := r.password(t)
		ch := s(out, "challenge")
		r.sql(t, `DELETE FROM attempt`)
		if c, _, _ := r.do(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","code":"000000"}`); c != 401 {
			t.Fatalf("a wrong code: %d", c)
		}
		r.sql(t, `DELETE FROM attempt; UPDATE mfa SET last_step = 0`)
		c, _, _ := r.do(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","code":"`+r.code(t, secret, 0)+`"}`)
		return c
	}
	if c := second(); c != 200 {
		t.Fatalf("five tries by default: a right code after one wrong one: %d", c)
	}
	r.set(t, "identity.mfa.pending_attempts", "1")
	settle()
	if c := second(); c != 401 {
		t.Fatalf("one try: a right code after one wrong one is refused: %d", c)
	}
}

// identity.mfa.confirm_ttl: how long an unconfirmed factor waits for its code.
func TestMFAConfirmTTLIsASetting(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, nil, nil)
	confirm := func(email string) int {
		_, tk := r.user(t, email)
		tok := s(tk, "access_token")
		secret := r.enroll(t, tok)
		r.sql(t, `UPDATE mfa SET created_at = now() - interval '2 minutes' WHERE NOT identity.factor_on(user_id)`)
		r.sql(t, `DELETE FROM attempt`)
		c, _, _ := r.do(t, "POST", "/auth/mfa/totp/confirm", tok, `{"code":"`+r.code(t, secret, 0)+`"}`)
		return c
	}
	if c := confirm("ann@example.com"); c != 200 {
		t.Fatalf("two minutes is inside ten: %d", c)
	}
	r.set(t, "identity.mfa.confirm_ttl", "60000")
	settle()
	if c := confirm("bob@example.com"); c == 200 {
		t.Fatalf("two minutes is outside one: %d", c)
	}
}

// identity.api_key.max_ttl: the default is the option (90 days); a lower value caps a mint, 0 is no cap, and a stored key keeps its end. The
// reread of a change is polled by a mint whose end only the new value refuses (or only it admits): a polled mint that lands makes a key with
// that end, which none of the counts below takes.
func TestAPIKeyMaxTTLIsASetting(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, nil, nil)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	pre := `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["` + resource + `"]`
	within := func(d time.Duration) int {
		return r.count(t, fmt.Sprintf(`SELECT count(*) FROM api_keys WHERE abs(extract(epoch FROM expires_at - created_at) - %d) < 30`, int64(d.Seconds())))
	}
	ending := func(d time.Duration) (int, map[string]any) { // a mint that asks the end d from now
		c, out, _ := r.do(t, "POST", "/api_keys", acc, oldKeyBody(pre+`,"expires_at":"`+dbIn(t, r.tokRig)(d)+`"}`))
		if k, ok := out["digest"].(string); ok {
			out["key"] = k
		}
		return c, out
	}
	r.mint(t, acc, pre+`}`, 201)
	if n := within(90 * 24 * time.Hour); n != 1 {
		t.Fatalf("none stored: the option's 90 days: %d", n)
	}

	r.set(t, "identity.api_key.max_ttl", "86400000")
	until(t, "a day in force: two days refused", func() bool { c, _ := ending(48 * time.Hour); return c == 422 })
	r.mint(t, acc, pre+`}`, 201)
	if n := within(24 * time.Hour); n != 1 {
		t.Fatalf("a mint with no end gets the stored day: %d", n)
	}

	r.set(t, "identity.api_key.max_ttl", "0")
	var long string
	until(t, "0 in force: five years admitted", func() bool {
		c, out := ending(5 * 365 * 24 * time.Hour)
		long = s(out, "key")
		return c == 201
	})
	key := s(r.mint(t, acc, pre+`}`, 201), "key")
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE expires_at IS NULL`); n != 1 {
		t.Fatalf("0 is no cap: a key with no end: %d", n)
	}

	r.set(t, "identity.api_key.max_ttl", "86400000")
	until(t, "a day in force again", func() bool { c, _ := ending(48 * time.Hour); return c == 422 })
	for _, k := range []string{key, long} {
		if _, err := r.m.Verify(context.Background(), k); err != nil {
			t.Errorf("a lower cap shortened a stored key: %v", err)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE expires_at IS NULL`); n != 1 {
		t.Errorf("its end was set: %d", n)
	}
}
