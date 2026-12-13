// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// insertToken adds a token of kind to the family of a token (digest of access) or, with access empty, to a new family of actor.
// A browser token of a new family is a session, so it gets the record the module makes with it (id = family); the half-done steps get none.
func (r *tokRig) insertToken(t *testing.T, actor, kind, access string, amr ...string) {
	t.Helper()
	var fam string
	if err := r.pool.QueryRow(context.Background(), `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, created_at)
		SELECT sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), $2, coalesce((SELECT family FROM identity.token WHERE digest = sha256($3::bytea)), gen_random_uuid()),
		$1::uuid, '{}', '{}', now(), $4::text[], now() + interval '1 day', now() + interval '1 second' RETURNING family::text`, actor, kind, []byte(access), amr).Scan(&fam); err != nil {
		t.Fatal(err)
	}
	if kind == "browser" && access == "" {
		r.exec(t, `INSERT INTO sessions (id, version, created_at, updated_at, "user", kind) VALUES ($1, 1, now(), now(), $2, 'browser')`, fam, actor)
	}
}

// liveRecords counts the records of user whose family has not ended: expires_at is in the future (the trigger lowers it when the last live token
// of the family is revoked).
func (r *tokRig) liveRecords(t *testing.T, user string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM sessions WHERE "user" = '`+user+`' AND expires_at > now()`)
}

// DELETE /sessions ends every session of the caller but the current one, in one answer that counts them; another person's sessions, the
// caller's own, its keys and its pending steps stay.
func TestEndOtherSessions(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	bobID, bob := r.user(t, "bob@example.com")
	a1 := s(first, "access_token")
	_, second := r.do2(t, "ann@example.com")
	_, third := r.do2(t, "ann@example.com")
	_, bob2 := r.do2(t, "bob@example.com")
	key := s(r.mint(t, a1, `{"name":"k","kind":"agent","scopes":["notes:read","users:read"],"audience":["`+resource+`"]}`, 201), "key")
	r.insertToken(t, id, "browser", "", "pwd") // a browser session of the pages: a session too
	r.insertToken(t, id, "mfa", "", "pwd")     // a half-done login: no session
	r.insertToken(t, id, "code", "", "pwd")    // an authorization code in flight: no session
	if n := len(r.sessions(t, a1)); n != 4 {
		t.Fatalf("four sessions of ann: %d", n)
	}

	c, out, h := r.do(t, "DELETE", "/auth/sessions", a1, "")
	if c != 200 || out["ended"] != float64(3) || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("end the other sessions of four: %d %v %v", c, out, h)
	}
	for name, tok := range map[string]string{"second": second, "third": third} {
		if c, _, _ := r.do(t, "GET", "/users/"+id, tok, ""); c != 401 {
			t.Errorf("the access token of the %s session: %d", name, c)
		}
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, a1, ""); c != 200 {
		t.Errorf("the current session ended: %d", c)
	}
	// the other records stay listed (the end here is the tokens' until the override of P2a deletes them) but their families are over
	if n := r.liveRecords(t, id); n != 1 {
		t.Errorf("after the end %d records of ann have a live family, want the current one", n)
	}
	for _, tok := range []string{s(bob, "access_token"), bob2} {
		if c, _, _ := r.do(t, "GET", "/users/"+bobID, tok, ""); c != 200 {
			t.Errorf("bob's session ended by ann: %d", c)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE actor = '`+bobID+`' AND revoked_at IS NOT NULL`); n != 0 {
		t.Errorf("%d tokens of another person were revoked", n)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE actor = '`+id+`' AND kind IN ('mfa', 'code') AND revoked_at IS NULL`); n != 2 {
		t.Errorf("the pending steps of a login are no session: %d of 2 live", n)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, key, ""); c != 200 {
		t.Errorf("a key is no session and stays: %d", c)
	}
	// nothing left to end: 0, not an error
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions", a1, ""); c != 200 || out["ended"] != float64(0) {
		t.Errorf("a second call: %d %v", c, out)
	}
}

// With N sessions, N-1 end, whatever N is.
func TestEndOtherSessionsLeavesOne(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	for range 6 {
		r.do2(t, "ann@example.com")
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions", a1, ""); c != 200 || out["ended"] != float64(6) {
		t.Fatalf("seven sessions: %d %v", c, out)
	}
	if n := r.liveRecords(t, id); n != 1 {
		t.Errorf("one session stays live: %d", n)
	}
}

// Ending the other sessions needs a login of the last 10 minutes (ASVS V7.5.2), as ending one other does, and ends nothing without it.
func TestEndOtherSessionsNeedsAFreshLogin_Spec_ASVS_7_5_2(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	_, second := r.do2(t, "ann@example.com")
	r.stale(t, id)
	c, out, h := r.do(t, "DELETE", "/auth/sessions", s(first, "access_token"), "")
	if c != 401 || s(out, "code") != "insufficient_user_authentication" || h.Get("WWW-Authenticate") == "" {
		t.Errorf("a stale login: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 200 {
		t.Errorf("the other session after the refusal: %d", c)
	}
}

// A step-up inside one session gives its later tokens other methods: the list still has one row for the session; the record keeps the methods
// of the login that made it (it is immutable: a later token does not rewrite it).
func TestASessionListedOnceAfterAStepUp(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	r.insertToken(t, id, "refresh", a1, "pwd", "otp")
	list := r.sessions(t, a1)
	got := ids(list)
	slices.Sort(got)
	if len(list) != 1 || len(slices.Compact(got)) != len(got) {
		t.Fatalf("one session listed %d times: %v", len(list), list)
	}
	if fmt.Sprint(list[0]["amr"]) != "pwd" {
		t.Errorf("the methods of the login that made the record: %v", list[0]["amr"])
	}
}
