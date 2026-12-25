// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"net/url"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// SET2 S04: a refresh is an issue, asked again with the login's own age and methods; a session made before a row that requires more is
// cut at its next refresh.

const (
	onlyGetsRow    = `{"key":"gets","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}` // says nothing of create: the question is undetermined
	negativeAgeRow = `{"key":"negative-age","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$request.auth_age","lt":0}]},"then":{"effect":"deny"}}`
	liveTokensSQL  = `SELECT count(*) FROM identity.token WHERE kind IN ('access','refresh') AND revoked_at IS NULL`
)

// refresh presents a refresh token at /auth/token: the status and the answer.
func (r *tokRig) refresh(t *testing.T, token string) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+url.QueryEscape(token))
	return c, out
}

// A refresh is asked at the age of the login, not at zero: a row that denies a login older than 600 s refuses a refresh at +5000 s, and
// the family ends with it.
func TestRefreshAskedAtFamilyAge(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	r.setSession(t, loginRequiredRow, issueRow)
	c, out := r.refresh(t, s(tk, "refresh_token"))
	if c != 200 {
		t.Fatalf("a refresh of a fresh login: %d %v", c, out)
	}
	r.sql(t, `UPDATE identity.token SET auth_time = now() - interval '5000 seconds'`)
	if c, out := r.refresh(t, s(out, "refresh_token")); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("a refresh at +5000 s: %d %v", c, out)
	}
	if n := r.count(t, liveTokensSQL); n != 0 {
		t.Errorf("%d live tokens after the family was cut", n)
	}
}

// A person who logged in with a password before "persons need mfa" came into force is cut at the next refresh: every token of the family
// is revoked, the access token too.
func TestRefreshCutsPwdFamily(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	if !r.alive(t, id, s(tk, "access_token")) {
		t.Fatal("the access token does not open the record")
	}
	r.setSession(t, needsMFARow, issueRow)
	if c, out := r.refresh(t, s(tk, "refresh_token")); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("the refresh of a pwd family: %d %v", c, out)
	}
	if n := r.count(t, liveTokensSQL); n != 0 {
		t.Errorf("%d live tokens after the cut", n)
	}
	if r.alive(t, id, s(tk, "access_token")) {
		t.Error("the access token of the cut family still opens the record")
	}
}

// A table that decides nothing about a session refuses the refresh and revokes nothing: the family lives and the same refresh token works once
// the table allows.
func TestRefreshUndeterminedRevokesNothing(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	live := r.count(t, liveTokensSQL)
	r.setSession(t, onlyGetsRow)
	if c, out := r.refresh(t, s(tk, "refresh_token")); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("the refresh under a table that decides nothing: %d %v", c, out)
	}
	if n := r.count(t, liveTokensSQL); n != live {
		t.Errorf("%d live tokens, were %d: an undetermined refresh revoked", n, live)
	}
	if !r.alive(t, id, s(tk, "access_token")) {
		t.Error("the access token of the family died")
	}
	r.setSession(t, issueRow)
	if c, out := r.refresh(t, s(tk, "refresh_token")); c != 200 {
		t.Errorf("the same refresh token once the table allows: %d %v", c, out)
	}
}

// What the question sees is the login's own time, copied by every refresh and never rewritten; the new tokens carry it too.
func TestRefreshKeepsAuthTime(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	r.sql(t, `UPDATE identity.token SET auth_time = now() - interval '100 seconds'`)
	var want int64
	if err := r.pool.QueryRow(t.Context(), `SELECT floor(extract(epoch FROM auth_time))::bigint FROM identity.token LIMIT 1`).Scan(&want); err != nil { // floor: Unix() truncates, ::bigint alone rounds
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got z0.Principal
	r.m.Spy(func(q z0.Request, p z0.Principal) {
		if q.Resource == "session" {
			mu.Lock()
			got = p
			mu.Unlock()
		}
	})
	if c, out := r.refresh(t, s(tk, "refresh_token")); c != 200 {
		t.Fatalf("refresh: %d %v", c, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if at, _ := got.Claims["auth_time"].(int64); at != want {
		t.Errorf("the question saw auth_time %v, the login's is %d", got.Claims["auth_time"], want)
	}
	if n := r.count(t, `SELECT count(DISTINCT auth_time) FROM identity.token WHERE kind IN ('access','refresh')`); n != 1 {
		t.Errorf("%d different auth_time values after the refresh", n)
	}
}

// A login that is after the transaction's now() (a clock that moved back) has the age 0, never a negative one.
func TestRefreshAgeNeverNegative(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	r.setSession(t, negativeAgeRow, issueRow)
	r.sql(t, `UPDATE identity.token SET auth_time = now() + interval '1 hour'`)
	var mu sync.Mutex
	var req z0.Request
	var who z0.Principal
	r.m.Spy(func(q z0.Request, p z0.Principal) {
		if q.Resource == "session" {
			mu.Lock()
			req, who = q, p
			mu.Unlock()
		}
	})
	if c, out := r.refresh(t, s(tk, "refresh_token")); c != 200 {
		t.Errorf("a refresh of a login in the future: %d %v", c, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if at, _ := who.Claims["auth_time"].(int64); at > req.At.Unix() {
		t.Errorf("auth_time %d is after the question's instant %v", at, req.At)
	}
}
