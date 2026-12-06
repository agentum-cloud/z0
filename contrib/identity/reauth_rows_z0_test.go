// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The key limit and the fresh login of a mint are rows of api_key (15.7 S22), not the module's code.
const (
	keyLimitInput    = `{"name":"keys","value":{"count":{"resource":"api_key","where":{"field":"actor","eq":{"ref":"$record.actor"}}}}}`
	keyLimitRow      = `{"key":"key-limit","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.keys","gte":100}]},"then":{"effect":"deny"}}`
	loginRequiredRow = `{"key":"login-required","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.auth_age","gt":600}]},"then":{"effect":"deny"}}`
)

// At 99 live keys two mints at once leave 100 (the row counts in the write's SERIALIZABLE transaction); the 101st is refused by key-limit.
func TestKeyLimitRow(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, mintSeed(keyLimitInput, keyLimitRow))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	for range 99 {
		r.mint(t, acc, keyBody("agent"), 201)
	}
	var wg sync.WaitGroup
	codes, rows := make([]int, 2), make([]any, 2)
	for i := range codes {
		wg.Go(func() {
			var out map[string]any
			codes[i], out, _ = r.do(t, "POST", "/auth/keys", acc, keyBody("agent"))
			rows[i] = out["row"]
		})
	}
	wg.Wait()
	if codes[0]+codes[1] != 201+403 || rows[0] != "key-limit" && rows[1] != "key-limit" || r.count(t, `SELECT count(*) FROM api_keys`) != 100 {
		t.Errorf("two mints at 99 keys: %v %v", codes, rows)
	}
	if c, out, _ := r.do(t, "POST", "/auth/keys", acc, keyBody("agent")); c != 403 || out["row"] != "key-limit" {
		t.Errorf("the 101st key: %d %v", c, out)
	}
}

// A login older than the row's window, and a token with no auth_time (NULL fires a deny row), make no key: login-required refuses, the
// old login with the 401 step-up a new login lifts (L3 challenge_iff_lift), the missing auth_time with a plain refusal.
func TestKeyLoginRow(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, mintSeed("", loginRequiredRow))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	r.mint(t, acc, keyBody("agent"), 201) // just logged in
	// identity.token.auth_time is NOT NULL: a token with none is one whose Principal carries no auth_time (an outside verifier's)
	r.edit.Store(func(q z0.Principal) z0.Principal {
		q.Claims = maps.Clone(q.Claims)
		delete(q.Claims, "auth_time")
		return q
	})
	if code, out, _ := r.do(t, "POST", "/auth/keys", acc, keyBody("agent")); code != 403 || out["row"] != "login-required" {
		t.Errorf("no auth_time: %d %v", code, out)
	}
	r.edit.Store(func(q z0.Principal) z0.Principal { return q })
	if _, err := r.pool.Exec(t.Context(), `UPDATE identity.token SET auth_time = now() - interval '11 minutes' WHERE kind = 'access'`); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := r.do(t, "POST", "/auth/keys", acc, keyBody("agent")); code != 401 || out["row"] != "login-required" {
		t.Errorf("an 11-minute-old login: %d %v", code, out)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys, want 1", n)
	}
}

// A password change past reauthWindow without the current password is the 401 step-up of RFC 9470; with it, it passes.
func TestPasswordChangeStale(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	r.stale(t, id)
	c, out, h := r.do(t, "POST", "/auth/password", access, `{"new":"a brand new password"}`)
	if c != 401 || s(out, "code") != "insufficient_user_authentication" || !strings.Contains(h.Get("WWW-Authenticate"), `max_age="600"`) {
		t.Errorf("stale without current: %d %v %v", c, out, h)
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"current":"correct horse battery","new":"a brand new password"}`); c != 204 {
		t.Errorf("stale with current: %d %v", c, out)
	}
}
