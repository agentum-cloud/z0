// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// insertToken adds a token of kind to the family of a token (digest of access) or, with access empty, to a new family of actor.
// A browser token of a new family is a session, so it gets the record the module makes with it (id = family), made first and named by the
// token; the half-done steps get none.
func (r *tokRig) insertToken(t *testing.T, actor, kind, access string, amr ...string) {
	t.Helper()
	ctx := context.Background()
	var fam, session string
	switch {
	case access != "":
		if err := r.pool.QueryRow(ctx, `SELECT family, coalesce(session_id::text, '') FROM token WHERE digest = $1`, z0.DigestOf(access)).Scan(&fam, &session); err != nil {
			t.Fatal(err)
		}
	default:
		if err := r.pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&fam); err != nil {
			t.Fatal(err)
		}
		if kind == "browser" {
			r.exec(t, `INSERT INTO sessions (id, version, created_at, updated_at, user_id, kind) VALUES ($1, 1, now(), now(), $2, 'browser')`, fam, actor)
			session = fam
		}
	}
	r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, session_id, scopes, audience, auth_time, amr, expires_at, created_at)
		VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), $2, $3, $1::uuid, NULLIF($4, '')::uuid, '', '', now(), $5, now() + interval '1 day', now() + interval '1 second')`,
		actor, kind, fam, session, strings.Join(amr, " "))
}

// liveRecords counts the records of user whose family has not ended: expires_at is in the future (the trigger lowers it when the last live token
// of the family is revoked).
func (r *tokRig) liveRecords(t *testing.T, user string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM sessions WHERE user_id = '`+user+`' AND expires_at > now()`)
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

	c, out, h := r.do(t, "POST", endOthers(id), a1, "")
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
	// the records of the ended families are ended too (the mirror trigger lowers their expires_at in the same transaction)
	if n := r.liveRecords(t, id); n != 1 {
		t.Errorf("after the end %d records of ann have a live family, want the current one", n)
	}
	for _, tok := range []string{s(bob, "access_token"), bob2} {
		if c, _, _ := r.do(t, "GET", "/users/"+bobID, tok, ""); c != 200 {
			t.Errorf("bob's session ended by ann: %d", c)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+bobID+`' AND deleted_at IS NOT NULL AND used_at IS NULL`); n != 0 {
		t.Errorf("%d tokens of another person were revoked", n)
	}
	// the pending steps of a login are no session (not counted) but they are other families of the user: one function (revokeOthers) ends them too
	if n := r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+id+`' AND kind IN ('mfa', 'code') AND deleted_at IS NULL`); n != 0 {
		t.Errorf("%d pending steps of the other families stay live", n)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, key, ""); c != 200 {
		t.Errorf("a key is no session and stays: %d", c)
	}
	// nothing left to end: 0, not an error
	if c, out, _ := r.do(t, "POST", endOthers(id), a1, ""); c != 200 || out["ended"] != float64(0) {
		t.Errorf("a second call: %d %v", c, out)
	}
}

// endOthers is the path of the override end_other_sessions of the user id.
func endOthers(id string) string { return "/users/" + id + "/end_other_sessions" }

// With N sessions, N-1 end, whatever N is.
func TestEndOtherSessionsLeavesOne(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	for range 6 {
		r.do2(t, "ann@example.com")
	}
	if c, out, _ := r.do(t, "POST", endOthers(id), a1, ""); c != 200 || out["ended"] != float64(6) {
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
	c, out, h := r.do(t, "POST", endOthers(id), s(first, "access_token"), "")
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

// The override ends the other logins and nothing else: the current session, a key and the family of an application stay.
func TestEndOtherSessionsKeepsCurrentKeysAndGrants(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	_, second := r.do2(t, "ann@example.com")
	key := s(r.mint(t, a1, `{"name":"k","kind":"agent","scopes":["notes:read","users:read"],"audience":["`+resource+`"]}`, 201), "key")
	r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, created_at, client_id)
		VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), 'access', gen_random_uuid()::text, $1::uuid, '', '', now(), 'pwd', now() + interval '1 day', now() + interval '1 second', 'app')`, id)
	if c, out, _ := r.do(t, "POST", endOthers(id), a1, ""); c != 200 || out["ended"] != float64(1) {
		t.Fatalf("one other login: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 401 {
		t.Errorf("the other login: %d", c)
	}
	for name, tok := range map[string]string{"the current session": a1, "the key": key} {
		if c, _, _ := r.do(t, "GET", "/users/"+id, tok, ""); c != 200 {
			t.Errorf("%s ended: %d", name, c)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE client_id = 'app' AND deleted_at IS NULL`); n != 1 {
		t.Errorf("the family of an application was ended: %d of 1 live", n)
	}
}

// A key or a token issued to an application, whatever its scopes, ends no session, changes no password and starts no change of address (403,
// nothing changed); the id of another person is 404, as an unknown one. No If-Match is asked.
func TestAKeyOrAConnectorEndsNoSession(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	bobID, bob := r.user(t, "bob@example.com")
	a1 := s(first, "access_token")
	_, second := r.do2(t, "ann@example.com")
	key := s(r.mint(t, a1, `{"name":"k","kind":"agent","scopes":["notes:read","users:read"],"audience":["`+resource+`"]}`, 201), "key")
	connector := clientToken(t, r, id, "app", "users:end_other_sessions", "users:change_password", "users:request_email_change")
	hash, otps := r.hashOf(t, id), r.count(t, `SELECT count(*) FROM otp`)
	for _, a := range []struct{ action, body string }{
		{"end_other_sessions", ""},
		{"change_password", `{"new":"a brand new password"}`},
		{"request_email_change", `{"email":"new@example.com"}`},
	} {
		path := func(user string) string { return "/users/" + user + "/" + a.action }
		for name, tok := range map[string]string{"a key": key, "a connector token": connector} {
			if c, out, _ := r.do(t, "POST", path(id), tok, a.body); c != 403 {
				t.Errorf("%s at %s: %d %v", name, a.action, c, out)
			}
		}
		if c, out, _ := r.do(t, "POST", path(bobID), a1, a.body); c != 404 {
			t.Errorf("%s of another person's id: %d %v", a.action, c, out)
		}
		if c, out, _ := r.do(t, "POST", path("00000000-0000-4000-8000-000000000001"), a1, a.body); c != 404 {
			t.Errorf("%s of an unknown id: %d %v", a.action, c, out)
		}
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 200 {
		t.Errorf("the other login after the refusals: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+bobID, s(bob, "access_token"), ""); c != 200 {
		t.Errorf("bob's login after the refusals: %d", c)
	}
	if got := r.hashOf(t, id); got != hash {
		t.Error("a refused change of password changed the hash")
	}
	if n := r.count(t, `SELECT count(*) FROM otp`); n != otps {
		t.Errorf("a refused change of address made a challenge (%d, were %d)", n, otps)
	}
}

// A deny row on the delete of a session stops no brake (K7: a brake asks no row of session): the other logins end, the record with them.
func TestADenyRowOnSessionDeleteStopsNoBrake(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	_, second := r.do2(t, "ann@example.com")
	r.setSession(t, issueRow, `{"key":"no-end","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["delete","get","list"]}]},"then":{"effect":"deny"}}`)
	if c, out, _ := r.do(t, "POST", endOthers(id), a1, ""); c != 200 || out["ended"] != float64(1) {
		t.Fatalf("the rows of session deny every delete: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 401 {
		t.Errorf("the other login lives: %d", c)
	}
	if n := r.liveRecords(t, id); n != 1 {
		t.Errorf("%d records of ann live, want the current one", n)
	}
	// the password change is a brake too: the deny row of session stops neither it nor the end of the other logins it makes
	_, third := r.do2(t, "ann@example.com")
	if c, out, _ := r.do(t, "POST", poPath(id, "change_password"), a1, `{"new":"a brand new password"}`); c != 204 {
		t.Fatalf("the rows of session deny every delete, the password change: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, third, ""); c != 401 {
		t.Errorf("the other login after the password change: %d", c)
	}
	if n := r.liveRecords(t, id); n != 1 {
		t.Errorf("%d records of ann live after the password change, want the current one", n)
	}
}

// The action is judged by the rows of `user` with the caller as the actor ($request.handler = identity): its event carries the actor, and an app
// whose table has no such row refuses it (403) and ends nothing: the row is the app owner's data.
func TestEndOtherSessionsIsJudgedByTheUserTable(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	_, second := r.do2(t, "ann@example.com")
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers))
	if c, out, _ := r.do(t, "POST", endOthers(id), a1, ""); c != 403 {
		t.Fatalf("a table with no row for the action: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 200 {
		t.Errorf("the other login after a refusal: %d", c)
	}
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers))
	if c, out, _ := r.do(t, "POST", endOthers(id), a1, ""); c != 200 || out["ended"] != float64(1) {
		t.Fatalf("a table with the row: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+id+`' AND updated_by = '`+id+`'`); n != 1 {
		t.Errorf("the write of the action does not carry the caller as the actor (updated_by)")
	}
}
