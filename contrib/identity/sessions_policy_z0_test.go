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

// Ending a browser session at DELETE {Prefix}/sessions/{id} is asked of the rows of `session` (a delete), with the kind of the caller, never a
// refusal of the code; ending an API login (not a browser session) is not asked, as before.
func TestEndingABrowserSessionByTheAPIIsAskedOfThePolicy(t *testing.T) {
	var say atomic.Bool
	var kind atomic.Value
	r := policyRig(t, &say, &kind)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	ctx := context.Background()
	var fam string
	if err := r.pool.QueryRow(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind)
		VALUES (sha256(gen_random_uuid()::text::bytea), gen_random_uuid(), 'browser', gen_random_uuid(), $1::uuid, '{}', '{}', now(), '{pwd}', now() + interval '1 hour', 'person')
		RETURNING family::text`, id).Scan(&fam); err != nil {
		t.Fatal(err)
	}
	liveOf := func() (n int) {
		_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM identity.token WHERE family = $1::uuid AND revoked_at IS NULL`, fam).Scan(&n)
		return n
	}
	// the rows of session: a login is issued; a delete is allowed (for a person only) or not
	issue := `{"key":"issue","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`
	endPerson := `{"key":"end-person","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`
	sessionSays := func(yes bool) {
		if yes {
			setTable(t, r.srv.URL, "session", rowsTable("", issue, endPerson))
		} else {
			setTable(t, r.srv.URL, "session", rowsTable("", issue))
		}
	}
	sessionSays(false)
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+fam, acc, ""); c != 403 || liveOf() != 1 {
		t.Fatalf("a no from the rules: %d %v, live %d", c, out, liveOf())
	}
	sessionSays(true)
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+fam, acc, ""); c != 204 || liveOf() != 0 {
		t.Errorf("a yes from the rules, for a person: %d %v, live %d", c, out, liveOf())
	}

	// an API login is not a browser session: no question, whatever the rules say
	sessionSays(false)
	_, second := r.do2(t, "ann@example.com")
	var other string
	for _, x := range r.sessions(t, second) {
		if x["current"] != true {
			other, _ = x["id"].(string)
		}
	}
	if c, out, _ := r.do(t, "DELETE", "/auth/sessions/"+other, second, ""); c != 204 {
		t.Errorf("an API login, the rules saying no: %d %v", c, out)
	}
}

// Who has connected applications is the rows of the policy, not the code: an agent's login reaches the rules at the routes of the applications, which
// answer by the kind, and a client's token still never reaches them.
func TestTheKindOfTheCallerOfTheAppsRoutesIsLeftToThePolicy(t *testing.T) {
	var say atomic.Bool
	var kind atomic.Value
	r := policyRig(t, &say, &kind)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	if _, err := r.pool.Exec(context.Background(), `UPDATE identity.token SET principal_kind = 'agent' WHERE actor = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "GET", "/auth/apps", acc, ""); c != 403 || kind.Load() != z0.KindAgent {
		t.Fatalf("an agent whose rows say no: %d %v, asked for %v", c, out, kind.Load())
	}
	r.say(true)
	if c, out, _ := r.do(t, "GET", "/auth/apps", acc, ""); c != 200 {
		t.Errorf("an agent whose rows say yes: %d %v", c, out)
	}
}
