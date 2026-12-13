// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// A rig whose rules for the grants answer as say does, and keep the kind they were asked for.
func policyRig(t *testing.T, say *atomic.Bool, kind *atomic.Value) *tokRig {
	t.Helper()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, ownSeed(noteTable, tableOf("oauth_grant", "", moduleEndsGrants)), identity.WithKeyEncryptionKey(kek))
	r.m.SpyConsent(func(who z0.Principal) { kind.Store(who.Kind) })
	r.say = func(yes bool) { // the grants' rows: one that allows every action, or none
		say.Store(yes)
		if yes {
			setTable(t, r.srv.URL, "oauth_grant", rowsTable("", allowAllRow))
		} else {
			setTable(t, r.srv.URL, "oauth_grant", rowsTable(""))
		}
	}
	return r
}

// Ending a session at DELETE /sessions/{id} (core's delete of the record) is asked of the rows of `session` (a delete), with the kind of the
// caller, never a refusal of the code. Since G3 an API login is a record like a browser session, so it is asked too (before, only a browser
// session was): the same rows judge both, and a no ends nothing.
func TestEndingABrowserSessionByTheAPIIsAskedOfThePolicy(t *testing.T) {
	t.Parallel()
	var say atomic.Bool
	var kind atomic.Value
	r := policyRig(t, &say, &kind)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	ctx := context.Background()
	// a browser session of the person: its tokens, and its record made as the module makes it (the id is the family)
	var fam string
	if err := r.pool.QueryRow(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind)
		VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), 'browser', gen_random_uuid(), $1::uuid, '{}', '{}', now(), '{pwd}', now() + interval '1 hour', 'person')
		RETURNING family::text`, id).Scan(&fam); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `INSERT INTO sessions (id, version, created_at, updated_at, "user", kind) VALUES ($1, 1, now(), now(), $2, 'browser')`, fam, id)
	liveOf := func(f string) (n int) {
		_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM identity.token WHERE family = $1::uuid AND revoked_at IS NULL`, f).Scan(&n)
		return n
	}
	// the rows of session: a login is issued; a delete is allowed (for a person only) or not
	endPerson := `{"key":"end-person","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`
	read := `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}` // a record the caller cannot get is a 404, not the rows' no
	sessionSays := func(yes bool) {
		if yes {
			r.setSession(t, seedIssue, read, endPerson)
		} else {
			r.setSession(t, seedIssue, read)
		}
	}
	sessionSays(false)
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+fam, acc, ""); c != 403 || liveOf(fam) != 1 {
		t.Fatalf("a no from the rules: %d %v, live %d", c, out, liveOf(fam))
	}
	sessionSays(true)
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+fam, acc, ""); c != 204 || liveOf(fam) != 0 {
		t.Errorf("a yes from the rules, for a person: %d %v, live %d", c, out, liveOf(fam))
	}

	// an API login is a record too: the rules saying no end nothing, and saying yes end its family
	sessionSays(false)
	_, second := r.do2(t, "ann@example.com")
	other := r.family(t, second)
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+other, acc, ""); c != 403 || liveOf(other) == 0 {
		t.Errorf("an API login, the rules saying no: %d %v", c, out)
	}
	sessionSays(true)
	if c, out, _ := r.do(t, "DELETE", "/sessions/"+other, acc, ""); c != 204 || liveOf(other) != 0 {
		t.Errorf("an API login, the rules saying yes: %d %v", c, out)
	}
}

// DELETE {Prefix}/sessions ends a browser session only when the rows of `session` allow a delete: a no ends nothing (the API logins included,
// the answer is one), a yes ends every other session, the browser one too.
func TestEndingTheOtherSessionsAsksThePolicyForABrowserSession(t *testing.T) {
	t.Parallel()
	var say atomic.Bool
	var kind atomic.Value
	r := policyRig(t, &say, &kind)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	_, second := r.do2(t, "ann@example.com")
	ctx := context.Background()
	var fam string
	if err := r.pool.QueryRow(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind)
		VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), 'browser', gen_random_uuid(), $1::uuid, '{}', '{}', now(), '{pwd}', now() + interval '1 hour', 'person')
		RETURNING family::text`, id).Scan(&fam); err != nil {
		t.Fatal(err)
	}
	live := func() (n int) {
		_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM identity.token WHERE actor = $1::uuid AND kind IN ('access', 'browser') AND revoked_at IS NULL`, id).Scan(&n)
		return n
	}
	before := live()
	issue := `{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`
	endAny := `{"key":"end-any","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"allow"}}`
	setTable(t, r.srv.URL, "session", rowsTable("", issue))
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions", acc, ""); c != 403 || live() != before {
		t.Fatalf("a no from the rules with a live browser session: %d %v, live %d of %d", c, out, live(), before)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 200 {
		t.Errorf("an API login ended against the rules: %d", c)
	}
	setTable(t, r.srv.URL, "session", rowsTable("", issue, endAny))
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions", acc, ""); c != 200 || out["ended"] != float64(2) {
		t.Errorf("a yes from the rules: %d %v", c, out)
	}
	var n int
	if _ = r.pool.QueryRow(ctx, `SELECT count(*) FROM identity.token WHERE family = $1::uuid AND revoked_at IS NULL`, fam).Scan(&n); n != 0 {
		t.Errorf("the browser session lives after a yes: %d", n)
	}
}

// A table of `session` with no row that lets a delete (a deny for every delete) refuses DELETE {Prefix}/sessions only where a browser session is
// live. With none, the other API logins are ended whatever the rows say: the question is about the cookie of the pages, not about a login.
func TestAClosedSessionTableStillEndsTheOtherAPILoginsWhenNoBrowserSessionLives(t *testing.T) {
	t.Parallel()
	var say atomic.Bool
	var kind atomic.Value
	r := policyRig(t, &say, &kind)
	id, _ := r.user(t, "ann@example.com")
	_, second := r.do2(t, "ann@example.com")
	_, third := r.do2(t, "ann@example.com")
	issue := `{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`
	denyDelete := `{"key":"no-end","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"deny"}}`
	r.setSession(t, issue, denyDelete)
	c, out, _ := r.do(t, "DELETE", "/auth/sessions", third, "")
	if c != 200 || out["ended"] != float64(2) {
		t.Fatalf("a deny of every delete, no browser session live: %d %v, want 200 and the 2 other logins ended", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, second, ""); c != 401 {
		t.Errorf("an API login left live after DELETE /sessions: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, third, ""); c != 200 {
		t.Errorf("the caller's own login after DELETE /sessions: %d", c)
	}
}

// Who has connected applications is the rows of the policy, not the code: an agent's login reaches the rules at the routes of the applications, which
// answer by the kind, and a client's token still never reaches them.
func TestTheKindOfTheCallerOfTheAppsRoutesIsLeftToThePolicy(t *testing.T) {
	t.Parallel()
	var say atomic.Bool
	var kind atomic.Value
	r := policyRig(t, &say, &kind)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	if _, err := r.pool.Exec(context.Background(), `UPDATE identity.token SET principal_kind = 'agent' WHERE actor = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "GET", "/oauth_grants", acc, ""); c != 403 { // the list is core's: the rows judge the kind of the caller, the module asks nothing
		t.Fatalf("an agent whose rows say no: %d %v", c, out)
	}
	r.say(true)
	if c, out, _ := r.do(t, "GET", "/oauth_grants", acc, ""); c != 200 {
		t.Errorf("an agent whose rows say yes: %d %v", c, out)
	}
}
