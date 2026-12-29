// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// family is the family of the access token tok: the id of its session record.
func (r *tokRig) family(t *testing.T, tok string) (fam string) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT family FROM token WHERE digest = $1`, z0.DigestOf(tok)).Scan(&fam); err != nil {
		t.Fatal(err)
	}
	return fam
}

// sessions is GET /sessions with token: the caller's session records, each marked "current" when it is the family of token.
func (r *tokRig) sessions(t *testing.T, token string) []map[string]any {
	t.Helper()
	c, out, _ := r.do(t, "GET", "/sessions", token, "")
	if c != 200 {
		t.Fatalf("GET /sessions: %d %v", c, out)
	}
	cur := r.family(t, token)
	var list []map[string]any
	items, _ := out["items"].([]any)
	for _, v := range items {
		x := v.(map[string]any)
		x["current"] = x["id"] == cur
		x["type"] = x["kind"]
		list = append(list, x)
	}
	return list
}

func ids(list []map[string]any) (out []string) {
	for _, s := range list {
		out = append(out, s["id"].(string))
	}
	return out
}

// otherSession is the id of the caller's session that is not the family of tok.
func (r *tokRig) otherSession(t *testing.T, tok string) (other string) {
	t.Helper()
	for _, x := range r.sessions(t, tok) {
		if x["current"] != true {
			other = x["id"].(string)
		}
	}
	return other
}

// A login makes one record, whose id is the family of its tokens; a list shows its owner's records only, with what the triggers give them.
func TestEachIssueMakesOneSessionRecord(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, first := r.user(t, "ann@example.com")
	_, bob := r.user(t, "bob@example.com")
	_, second := r.do2(t, "ann@example.com")
	a1 := s(first, "access_token")
	list := r.sessions(t, a1)
	if len(list) != 2 || !slicesHas(ids(list), r.family(t, a1)) || !slicesHas(ids(list), r.family(t, second)) {
		t.Fatalf("two logins make two records, id = family: %v", list)
	}
	for _, x := range list {
		if x["user_id"] == nil || x["kind"] != "login" || x["amr"] != "pwd" || x["expires_at"] == nil || x["last_used_at"] == nil || x["auth_time"] == nil {
			t.Errorf("a record: %v", x)
		}
	}
	if got := r.sessions(t, s(bob, "access_token")); len(got) != 1 || slicesHas(ids(list), got[0]["id"].(string)) {
		t.Errorf("bob sees %v", got)
	}
	// a refusing row makes no record and no token
	setTable(t, r.srv.URL, "session", rowsTable("", moduleWritesSession, `{"key":"no-person","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"deny"}}`, issueRow))
	before := r.count(t, `SELECT count(*) FROM sessions`)
	tokens := r.count(t, `SELECT count(*) FROM token`)
	if c, out, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`); c == 200 {
		t.Errorf("a refusing row let a login in: %v", out)
	}
	if n := r.count(t, `SELECT count(*) FROM sessions`); n != before || r.count(t, `SELECT count(*) FROM token`) != tokens {
		t.Errorf("a refused login made a record or a token: %d records", n)
	}
}

func slicesHas(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// A person, an agent's key and a Do of any other handler make no record: the Hook refuses a create whose handler is not the module.
func TestOnlyIdentityMakesASession(t *testing.T) {
	t.Parallel()
	r := newTokRig(t, identity.WithScopes("notes:read", "sessions:create"))
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	key := s(r.mint(t, acc, `{"name":"k","kind":"agent","scopes":["sessions:create"],"audience":["`+resource+`"]}`, 201), "key")
	body := `{"user_id":"` + id + `","kind":"login"}`
	for _, tok := range []string{acc, key} {
		if c, out, _ := r.do(t, "POST", "/sessions", tok, body); c == 201 {
			t.Errorf("a create by the API made a session: %v", out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM sessions`); n != 1 {
		t.Errorf("%d records, want the login's one", n)
	}
}

// Verify reads the token rows only; the record is never patched, replaced, restored or made by hand, and a hand end of it that skips the engine
// (its cascade into token) ends nothing. A hard delete of a record a token names is refused by the foreign key of token.session_id.
func TestVerifyNeverReadsTheSessionRecord(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	a1 := s(tk, "access_token")
	if _, err := r.pool.Exec(context.Background(), `DELETE FROM sessions`); err == nil {
		t.Error("a hard delete of a record its tokens name was let through")
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE sessions SET deleted_at = now()`); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "GET", "/users/"+id, a1, ""); c != 200 {
		t.Errorf("the token after its record was ended by hand: %d %v", c, out)
	}
}

func TestASessionIsNeverPatchedOrRestored(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	a1 := s(tk, "access_token")
	fam := r.family(t, a1)
	setTable(t, r.srv.URL, "session", rowsTable("", allowAllRow)) // the rows say yes to everything: what stays refused is the resource's own (Immutable)
	for _, method := range []string{"PATCH", "PUT"} {
		if c, out, _ := r.do(t, method, "/sessions/"+fam, a1, `{"kind":"browser"}`); c != 404 && c != 405 {
			t.Errorf("%s /sessions/{id}: %d %v, want no route (404 or 405)", method, c, out)
		}
	}
	_, doc, _ := r.do(t, "GET", "/openapi.json", a1, "")
	paths, _ := doc["paths"].(map[string]any)
	item, _ := paths["/sessions/{id}"].(map[string]any)
	if item == nil || item["get"] == nil || item["patch"] != nil || item["put"] != nil {
		t.Errorf("the document of /sessions/{id}: %v, want get and delete, no patch, no put", item)
	}
	if c, out, _ := r.do(t, "POST", "/sessions/"+fam+"/restore", a1, `{}`); c >= 200 && c < 300 {
		t.Errorf("POST /sessions/{id}/restore: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/sessions", a1, `{"user_id":"00000000-0000-4000-8000-0000000000b2","kind":"login"}`); c >= 200 && c < 300 {
		t.Errorf("POST /sessions: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+fam, a1, ""); c != 204 {
		t.Fatalf("a logout: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/sessions/"+fam+"/restore", a1, ""); c >= 200 && c < 300 {
		t.Errorf("a restore of an ended session: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE family = '`+fam+`' AND deleted_at IS NULL`); n != 0 {
		t.Errorf("%d live tokens of an ended session", n)
	}
}

// A delete ends the record and revokes the whole family in ONE transaction: the family's access token is 401 at once and its refresh token is
// refused; a failing trigger rolls the delete back.
func TestDeletingASessionRevokesItsFamilyInItsTransaction(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a function
	r := newTokRig(t)
	id, first := r.user(t, "ann@example.com")
	_, other := r.do2(t, "ann@example.com")
	a1 := s(first, "access_token")
	otherID := r.otherSession(t, a1)
	_, third := r.do2(t, "ann@example.com")
	thirdID := r.family(t, third)
	// a trigger on the record fails: the delete and the cascade into its tokens roll back together
	for _, q := range []string{
		`CREATE FUNCTION identity.test_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no'; END $$`,
		`CREATE TRIGGER sessions_zz_fail AFTER UPDATE OF deleted_at ON public.sessions FOR EACH ROW EXECUTE FUNCTION identity.test_fail()`,
	} {
		if _, err := platformtest.Migrator(t, r.pool).Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+thirdID, a1, ""); c == 204 {
		t.Fatalf("a failing trigger let the delete commit: %v", out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, third, ""); c != 200 || r.count(t, `SELECT count(*) FROM sessions WHERE deleted_at IS NULL AND id = '`+thirdID+`'`) != 1 {
		t.Errorf("the failed delete changed something: %d", c)
	}
	if _, err := platformtest.Migrator(t, r.pool).Exec(context.Background(), `DROP TRIGGER sessions_zz_fail ON public.sessions`); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+otherID, a1, ""); c != 204 {
		t.Fatalf("end the other session: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, other, ""); c != 401 {
		t.Errorf("the access token of the ended session: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, a1, ""); c != 200 {
		t.Errorf("this session after ending the other: %d", c)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(first, "refresh_token")); c != 200 {
		t.Errorf("the refresh token of the session that was kept: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+otherID, a1, ""); c != 404 {
		t.Errorf("ending it twice: %d %v", c, out)
	}
	// the logout of this device: its own family, whatever the age of the login
	r.stale(t, id)
	if c, _, _ := r.do(t, "DELETE", "/sessions/"+r.family(t, a1), a1, ""); c != 204 {
		t.Fatalf("a stale logout: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, a1, ""); c != 401 {
		t.Errorf("the access token after its own session ended: %d", c)
	}
}

// The answer of a delete is in the law's order: 404 for a record the caller cannot get (an absent id, another person's stale or fresh one, an
// id that is no uuid), then 403 from the rows, then the 401 step-up only for a request the rows allow; a key is never fresh.
func TestTheSessionDeleteAnswersInTheLawsOrder(t *testing.T) {
	t.Parallel()
	r := newTokRig(t, identity.WithScopes("notes:read", "sessions:read", "sessions:delete"))
	id, first := r.user(t, "ann@example.com")
	_, second := r.do2(t, "ann@example.com")
	_, bobTk := r.user(t, "bob@example.com")
	a1 := s(first, "access_token")
	other, bobFam := r.family(t, second), r.family(t, s(bobTk, "access_token"))
	key := s(r.mint(t, a1, `{"name":"k","kind":"agent","scopes":["sessions:read","sessions:delete"],"audience":["`+resource+`"]}`, 201), "key")
	r.stale(t, id)
	absent := "00000000-0000-4000-8000-000000000000"
	var bodies []string
	for _, p := range []string{absent, bobFam, "not-a-uuid"} {
		c, out, _ := r.do(t, "DELETE", "/sessions/"+p, a1, "")
		if c != 404 {
			t.Errorf("%s: %d %v, want 404 stale or not", p, c, out)
		}
		bodies = append(bodies, s(out, "code"))
	}
	if bodies[0] != bodies[1] {
		t.Errorf("another person's session answers %q, an absent one %q", bodies[1], bodies[0])
	}
	c, out, h := r.do(t, "DELETE", "/sessions/"+other, a1, "")
	if c != 401 || s(out, "code") != "insufficient_user_authentication" || !strings.Contains(h.Get("WWW-Authenticate"), `max_age="600"`) {
		t.Errorf("own other session, stale: %d %v %v", c, out, h.Get("WWW-Authenticate"))
	}
	if c, out, _ = r.do(t, "DELETE", "/sessions/"+other, key, ""); c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("a key is never fresh: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE family = '`+other+`' AND deleted_at IS NULL`); n == 0 {
		t.Errorf("a refused delete ended the family")
	}
	// under a deny row the answer is 403, stale or fresh, before any 401
	setTable(t, r.srv.URL, "session", rowsTable("", moduleWritesSession, `{"key":"no-delete","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"deny"}}`, issueRow,
		`{"key":"read-own","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`))
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+other, a1, ""); c != 403 {
		t.Errorf("own other session, stale, under a deny row: %d %v", c, out)
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET auth_time = now() WHERE actor_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+other, a1, ""); c != 403 {
		t.Errorf("own other session, fresh, under a deny row: %d %v", c, out)
	}
	// a fresh login with an agent behind it (a Via) is no fresh login of the person: the 401 step-up, and the family stays; without the Via it ends
	setTable(t, r.srv.URL, "session", rowsTable("", moduleWritesSession, issueRow, `{"key":"own","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`))
	r.edit.Store(func(p z0.Principal) z0.Principal { p.Via = "an-agent"; return p })
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+other, a1, ""); c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("own other session, fresh login with a Via: %d %v, want the 401 step-up", c, out)
	}
	r.edit.Store(func(p z0.Principal) z0.Principal { return p })
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+other, a1, ""); c != 204 {
		t.Errorf("own other session, fresh login, no Via: %d %v, want 204", c, out)
	}
}

// Of a delete and a refresh of one family, one wins: after both are done no token of it is live, and the refresh either rotated (and then
// the delete ended the new pair too) or was refused.
func TestDeleteAgainstRefreshOneWins(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, first := r.user(t, "ann@example.com")
	_, secondTk, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`)
	a1 := s(first, "access_token")
	// the second login's family is the one both race for
	fam := r.family(t, s(secondTk, "access_token"))
	var wg sync.WaitGroup
	var del, ref int
	wg.Add(2)
	go func() { defer wg.Done(); del, _, _ = r.do(t, "DELETE", "/sessions/"+fam, a1, "") }()
	go func() {
		defer wg.Done()
		ref, _, _ = r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(secondTk, "refresh_token"))
	}()
	wg.Wait()
	if del != 204 {
		t.Errorf("the delete: %d", del)
	}
	if ref != 200 && ref != 400 {
		t.Errorf("the refresh: %d", ref)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE family = '`+fam+`' AND deleted_at IS NULL`); n != 0 {
		t.Errorf("%d live tokens of a deleted session (the refresh answered %d)", n, ref)
	}
}
