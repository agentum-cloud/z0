// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// sessions is GET /auth/sessions with token: the list, or the failure.
func (r *tokRig) sessions(t *testing.T, token string) []map[string]any {
	t.Helper()
	c, out, _ := r.do(t, "GET", "/auth/sessions", token, "")
	if c != 200 {
		t.Fatalf("GET /auth/sessions: %d %v", c, out)
	}
	var list []map[string]any
	for _, v := range out["sessions"].([]any) {
		list = append(list, v.(map[string]any))
	}
	return list
}

func ids(list []map[string]any) (out []string) {
	for _, s := range list {
		out = append(out, s["id"].(string))
	}
	return out
}

// Two logins are two sessions, current on the caller's; a refresh keeps the session and moves last_used_at; nobody else's is listed.
func TestSessionsList(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, first := r.user(t, "ann@example.com")
	_, bob := r.user(t, "bob@example.com")
	_, second := r.do2(t, "ann@example.com")
	a1 := s(first, "access_token")

	list := r.sessions(t, a1)
	if len(list) != 2 {
		t.Fatalf("two logins: %v", list)
	}
	cur := 0
	for _, x := range list {
		if x["current"] == true {
			cur++
		}
		for _, k := range []string{"id", "created_at", "last_used_at", "auth_time", "expires_at", "amr", "type"} {
			if x[k] == nil {
				t.Errorf("no %s in %v", k, x)
			}
		}
		if len(x) != 8 || x["type"] != "login" {
			t.Errorf("a member that is not in the contract: %v", x)
		}
	}
	if cur != 1 {
		t.Fatalf("current on %d sessions: %v", cur, list)
	}
	if list[0]["current"] == true { // newest first: the second login
		t.Errorf("the caller's login is the older one: %v", list)
	}
	if l2 := r.sessions(t, second); l2[0]["current"] != true || l2[1]["current"] == true {
		t.Errorf("current of the second login: %v", l2)
	}
	if got := r.sessions(t, s(bob, "access_token")); len(got) != 1 || got[0]["id"] == list[0]["id"] || got[0]["id"] == list[1]["id"] {
		t.Errorf("bob sees %v", got)
	}

	before := map[string]string{}
	for _, x := range list {
		before[x["id"].(string)] = x["last_used_at"].(string)
	}
	time.Sleep(20 * time.Millisecond)
	c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(first, "refresh_token"))
	if c != 200 {
		t.Fatalf("refresh: %d %v", c, out)
	}
	after := r.sessions(t, s(out, "access_token"))
	if len(after) != 2 || !reflect.DeepEqual(ids(after), ids(list)) {
		t.Fatalf("a refresh changed the sessions: %v then %v", list, after)
	}
	for _, x := range after {
		id, last := x["id"].(string), x["last_used_at"].(string)
		moved := last > before[id]
		if (x["current"] == true) != moved {
			t.Errorf("session %s current=%v last_used_at %s -> %s", id, x["current"], before[id], last)
		}
	}
}

// DELETE ends the family: its refresh token fails at /token and its access token at the next request.
func TestSessionsEnd(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	_, other := r.do2(t, "ann@example.com")
	a1 := s(first, "access_token")
	var otherID string
	for _, x := range r.sessions(t, a1) {
		if x["current"] != true {
			otherID = x["id"].(string)
		}
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+otherID, a1, ""); c != 204 {
		t.Fatalf("end the other session: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, other, ""); c != 401 {
		t.Errorf("the access token of the ended session: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, a1, ""); c != 200 {
		t.Errorf("this session after ending the other: %d", c)
	}
	if l := r.sessions(t, a1); len(l) != 1 || l[0]["current"] != true {
		t.Errorf("after the end: %v", l)
	}
	if c, _, _ := r.do(t, "DELETE", "/auth/sessions/"+otherID, a1, ""); c != 404 {
		t.Errorf("ending it twice: %d", c)
	}

	// the current one: a logout of this device
	cur := r.sessions(t, a1)[0]["id"].(string)
	if c, _, _ := r.do(t, "DELETE", "/auth/sessions/"+cur, a1, ""); c != 204 {
		t.Fatalf("end the current session: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, a1, ""); c != 401 {
		t.Errorf("the access token after its own session ended: %d", c)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(first, "refresh_token")); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("the refresh token of the ended session: %d %v", c, out)
	}
}

// Ending another session needs a login of the last 10 minutes (ASVS V7.5.2), the answer being the same for any id; ending the caller's own
// session (a logout) does not.
func TestEndingAnotherSessionNeedsAFreshLogin_Spec_ASVS_7_5_2(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	_, second := r.do2(t, "ann@example.com")
	a1 := s(first, "access_token")
	var cur, other string
	for _, x := range r.sessions(t, a1) {
		if x["current"] == true {
			cur, _ = x["id"].(string)
		} else {
			other, _ = x["id"].(string)
		}
	}
	r.stale(t, id)
	c, out, h := r.do(t, "DELETE", "/auth/sessions/"+other, a1, "")
	if c != 401 || s(out, "code") != "insufficient_user_authentication" || !strings.Contains(h.Get("WWW-Authenticate"), "insufficient_user_authentication") {
		t.Errorf("a stale login ends %s: %d %v", other, c, out)
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/00000000-0000-4000-8000-000000000000", a1, ""); c != 404 { // ownership first (law OwnLists): an id that is nobody's is 404, stale or not
		t.Errorf("a stale login ends an unknown id: %d %v, want 404", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 200 {
		t.Errorf("the other session after the refusal: %d", c)
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+cur, a1, ""); c != 204 {
		t.Errorf("a stale logout: %d %v", c, out)
	}
}

// The refresh token of an ended session fails at /token.
func TestSessionsEndKillsRefresh(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, first := r.user(t, "ann@example.com")
	c, second, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`)
	if c != 200 {
		t.Fatal(c, second)
	}
	var otherID string
	for _, x := range r.sessions(t, s(first, "access_token")) {
		if x["current"] != true {
			otherID = x["id"].(string)
		}
	}
	if c, _, _ := r.do(t, "DELETE", "/auth/sessions/"+otherID, s(first, "access_token"), ""); c != 204 {
		t.Fatalf("end: %d", c)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(second, "refresh_token")); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("refresh after the end: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(first, "refresh_token")); c != 200 {
		t.Errorf("the other session's refresh: %d %v", c, out)
	}
}

// Another user's session, an unknown id and a malformed one are the same 404; nothing of the other user is ended.
func TestSessionsNoOracle(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, ann := r.user(t, "ann@example.com")
	bobID, bob := r.user(t, "bob@example.com")
	bobSession := r.sessions(t, s(bob, "access_token"))[0]["id"].(string)

	var bodies []string
	for _, id := range []string{bobSession, "11111111-2222-4333-8444-555555555555", "not-a-uuid", strings.ToUpper(bobSession), "x%20y"} {
		c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+id, s(ann, "access_token"), "")
		if c != 404 {
			t.Errorf("%s: %d %v", id, c, out)
		}
		bodies = append(bodies, strings.TrimSpace(out["detail"].(string)+out["code"].(string)))
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Errorf("the answers differ: %v", bodies)
		}
	}
	if c, _, _ := r.do(t, "GET", "/users/"+bobID, s(bob, "access_token"), ""); c != 200 {
		t.Errorf("bob's session was ended by ann: %d", c)
	}
	if c, _, _ := r.do(t, "DELETE", "/auth/sessions/", s(ann, "access_token"), ""); c == 204 || c == 200 {
		t.Errorf("an empty id: %d", c)
	}
}

// A key is 403 on both routes, no token is 401, and a method the path does not take is 405.
func TestSessionsAuth(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	key := s(r.mint(t, access, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")
	id := r.sessions(t, access)[0]["id"].(string)

	for _, tc := range []struct{ method, path string }{{"GET", "/auth/sessions"}, {"DELETE", "/auth/sessions"}, {"DELETE", "/auth/sessions/" + id}} {
		if c, out, _ := r.do(t, tc.method, tc.path, key, ""); c != 403 {
			t.Errorf("%s with a key: %d %v", tc.method, c, out)
		}
		if c, out, _ := r.do(t, tc.method, tc.path, s(tk, "refresh_token"), ""); c != 401 {
			t.Errorf("%s with a refresh token: %d %v", tc.method, c, out)
		}
		if c, out, _ := r.do(t, tc.method, tc.path, "", ""); c != 401 {
			t.Errorf("%s with no token: %d %v", tc.method, c, out)
		}
	}
	if c, _, h := r.do(t, "POST", "/auth/sessions", access, ""); c != 405 || h.Get("Allow") != "GET, DELETE" {
		t.Errorf("POST /sessions: %d %v", c, h)
	}
	if c, _, h := r.do(t, "GET", "/auth/sessions/"+id, access, ""); c != 405 || h.Get("Allow") != "DELETE" {
		t.Errorf("GET /sessions/{id}: %d %v", c, h)
	}
	if got := r.sessions(t, access); len(got) != 1 {
		t.Errorf("the key's refusals ended a session: %v", got)
	}
}

// One uuidShaped (18.37): an upper-case id is the same uuid for PostgreSQL, so the person's own live session of that id ends.
func TestEndSessionByAnUpperCaseId(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	id := r.sessions(t, access)[0]["id"].(string)
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+strings.ToUpper(id), access, ""); c != 204 {
		t.Errorf("DELETE with the id in upper case: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "GET", "/auth/sessions", access, ""); c != 401 {
		t.Errorf("the session of that id lives: %d %v", c, out)
	}
}

// A revoked family and one whose refresh token expired are not listed; 101 live sessions list 100.
func TestSessionsLiveAndCap(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	_, second := r.do2(t, "ann@example.com")
	_, third := r.do2(t, "ann@example.com")
	if n := len(r.sessions(t, a1)); n != 3 {
		t.Fatalf("three logins: %d", n)
	}
	ctx := context.Background()
	if _, err := r.pool.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE family = (SELECT family FROM identity.token WHERE digest = sha256($1::bytea))`, []byte(second)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE identity.token SET expires_at = now() - interval '1 second' WHERE family = (SELECT family FROM identity.token WHERE digest = sha256($1::bytea))`, []byte(third)); err != nil {
		t.Fatal(err)
	}
	if l := r.sessions(t, a1); len(l) != 1 || l[0]["current"] != true {
		t.Errorf("a revoked and an expired family are listed: %v", l)
	}

	if _, err := r.pool.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, created_at)
		SELECT sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), 'refresh', gen_random_uuid(), $1::uuid, '{}', '{}', now(), '{pwd}', now() + interval '1 day', now() + n * interval '1 second'
		FROM generate_series(1, 101) n`, id); err != nil {
		t.Fatal(err)
	}
	l := r.sessions(t, a1)
	if len(l) != 100 {
		t.Fatalf("101 live sessions list %d", len(l))
	}
	for _, x := range l {
		if x["current"] == true { // the oldest is cut: newest first
			t.Errorf("the oldest session is listed past the cap")
		}
	}
}

// A caller token that the Verifier accepted but the database no longer holds live (revoked between the check and the handler) is a 401 on
// both routes and ends nothing. A Principal that is not a person is 403 on both: a key is refused by its token kind (see TestSessionsAuth),
// an agent or a service by its kind.
func TestSessionsBindTheCallerToken(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, first := r.user(t, "ann@example.com")
	_, second, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`)
	a1 := s(first, "access_token")
	var otherID string
	for _, x := range r.sessions(t, a1) {
		if x["current"] != true {
			otherID = x["id"].(string)
		}
	}
	live := func() int {
		return r.count(t, `SELECT count(*) FROM identity.token WHERE revoked_at IS NULL`)
	}
	want := live()

	r.hook.Store(func() { // the caller's token is revoked after the Verifier accepted it
		if _, err := r.pool.Exec(context.Background(), `UPDATE identity.token SET revoked_at = now() WHERE digest = sha256($1::bytea)`, []byte(a1)); err != nil {
			t.Error(err)
		}
	})
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+otherID, a1, ""); c != 401 {
		t.Errorf("DELETE with a revoked caller token: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "GET", "/auth/sessions", a1, ""); c != 401 {
		t.Errorf("GET with a revoked caller token: %d %v", c, out)
	}
	r.hook.Store(func() {})
	if got := live(); got != want-1 { // only the caller's own access token, revoked by the hook
		t.Errorf("live tokens %d, want %d: a refused DELETE revoked something", got, want-1)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(second, "refresh_token")); c != 200 {
		t.Errorf("the other session's refresh after the refused DELETE: %d %v", c, out)
	}

	// not a person
	_, third := r.do2(t, "ann@example.com")
	r.kind.Store(z0.KindAgent)
	for _, m := range []string{"GET", "DELETE"} {
		path := "/auth/sessions"
		if m == "DELETE" {
			path += "/" + otherID
		}
		if c, out, _ := r.do(t, m, path, third, ""); c != 403 {
			t.Errorf("%s as an agent: %d %v", m, c, out)
		}
	}
}

// A family is live while any of its tokens is: with its refresh token expired and its access token live it is listed, and DELETE ends it
// and its access token is refused; a family with no live token is not listed and DELETE answers the 404 of an unknown id, revoking nothing.
func TestSessionsEndOfAnExpiredOne(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	a1 := s(first, "access_token")
	_, other := r.do2(t, "ann@example.com")
	var fam string
	for _, x := range r.sessions(t, a1) {
		if x["current"] != true {
			fam = x["id"].(string)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := r.pool.Exec(context.Background(), q, fam); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE identity.token SET expires_at = now() - interval '1 second' WHERE kind = 'refresh' AND family = $1`)
	if !slices.Contains(ids(r.sessions(t, a1)), fam) {
		t.Fatalf("a family with a live access token is not listed: %v", r.sessions(t, a1))
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, other, ""); c != 200 {
		t.Fatalf("the access token is live: %d", c)
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+fam, a1, ""); c != 204 {
		t.Fatalf("DELETE of a listed session: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, other, ""); c != 401 {
		t.Errorf("the live access token of the ended session: %d", c)
	}

	// no live token at all: not listed, the 404 of an unknown id, nothing revoked
	_, third := r.do2(t, "ann@example.com")
	_ = third
	for _, x := range r.sessions(t, a1) {
		if x["current"] != true {
			fam = x["id"].(string)
		}
	}
	exec(`UPDATE identity.token SET expires_at = now() - interval '1 second' WHERE family = $1`)
	if slices.Contains(ids(r.sessions(t, a1)), fam) {
		t.Errorf("a family with no live token is listed")
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+fam, a1, ""); c != 404 {
		t.Errorf("DELETE of an expired session: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.token WHERE family = '`+fam+`' AND revoked_at IS NOT NULL`); n != 0 {
		t.Errorf("a refused DELETE revoked %d tokens", n)
	}
}
