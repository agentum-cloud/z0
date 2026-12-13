// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The activate of a pending key has the gate of the mint in code, whatever the rows of the table say (here: a table that lets anyone
// activate anything). A client's token, a delegated or an agent's token, a narrowed login without api_keys:activate, a stale login, and another person's
// token each fail, the key stays pending and no value is shown; the same person with a fresh login activates it, and the value is shown once.
func TestTheActivateOfAKeyHasTheGateOfTheMint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newAppRig(t, nil, nil, seedOf(userTable, tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints, moduleEndsKeys), noteTable)) // the person's create stays pending
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	_, tk2 := r.user(t, "bob@example.com")
	bob := s(tk2, "access_token")
	var ids [7]string // one pending key for each attempt, so that a case that got through does not hide the next
	for i := range ids {
		out := r.mint(t, acc, keyBody("agent"), 201)
		if ids[i] = s(out, "id"); out["status"] != "pending" || s(out, "key") != "" {
			t.Fatalf("the key the table does not let the person activate: %v", out)
		}
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow)) // from now on the rows say yes to everyone
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(id, token string) (int, map[string]any) {
		_, _, h := r.do(t, "GET", "/api_keys/"+id, acc, "")
		c, got, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", token, "{}", "If-Match", h.Get("ETag"))
		return c, got
	}
	next := 0
	refused := func(name, token string, want ...int) {
		t.Helper()
		id := ids[next]
		next++
		c, got := activate(id, token)
		if !slices.Contains(want, c) || s(got, "digest") != "" {
			t.Errorf("%s: %d %v, want one of %v and no key", name, c, got, want)
		}
		if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
			t.Errorf("%s: the key is not pending with no digest", name)
		}
	}
	as := func(f func(*z0.Principal)) {
		r.edit.Store(func(q z0.Principal) z0.Principal { q.Claims = maps.Clone(q.Claims); f(&q); return q })
	}
	as(func(q *z0.Principal) { q.Claims["client_id"] = "an-application" }) // a token issued to an OAuth client
	refused("a client's token", acc, 403)
	as(func(q *z0.Principal) { q.Via = "an-agent" }) // a delegated token: the chain is not the person alone
	refused("a delegated token", acc, 403)
	as(func(q *z0.Principal) { q.Kind = z0.KindAgent })
	refused("an agent's token", acc, 403)
	as(func(*z0.Principal) {})
	exec(`UPDATE identity.token SET scopes = array_remove(scopes, 'notes:read') WHERE actor = $1`, annID) // a narrowed login is checked, and it lacks api_keys:activate
	refused("a narrowed login without api_keys:activate", acc, 403)
	exec(`UPDATE identity.token SET scopes = array_append(scopes, 'notes:read') WHERE actor = $1`, annID)
	exec(`UPDATE identity.token SET auth_time = now() - interval '11 minutes' WHERE actor = $1`, annID)
	refused("a stale login", acc, 401)
	exec(`UPDATE identity.token SET auth_time = now() WHERE actor = $1`, annID)
	refused("another person's token", bob, 403, 404)
	// the same person, a fresh login: active, the value once
	id := ids[next]
	c, got := activate(id, acc)
	key := s(got, "digest")
	if c != 200 || key == "" {
		t.Fatalf("the activate by the person: %d %v", c, got)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'active' AND digest = '`+hexOf(key)+`'`); n != 1 {
		t.Errorf("the row after the activate: %d", n)
	}
}

// The audience clause of the gate: a pending key for an address the person's token is not for is not activated, whatever the rows say, and
// it stays pending (the key's audience is widened by SQL, as only the app's own SQL could: the API never changes it).
func TestTheActivateOfAKeyForAnotherAudienceIsRefused(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, seedOf(userTable, tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints, moduleEndsKeys), noteTable))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	id := s(r.mint(t, acc, keyBody("agent"), 201), "id")
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow))
	if _, err := r.pool.Exec(context.Background(), `UPDATE api_keys SET audience = audience || ' https://other.example' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	_, _, h := r.do(t, "GET", "/api_keys/"+id, acc, "")
	c, got, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", acc, "{}", "If-Match", h.Get("ETag"))
	if c != 422 || s(got, "digest") != "" { // the trigger holds the audience within the token's: P0001, 422 database_refused
		t.Errorf("the activate of a key for an audience the token is not for: %d %v, want 422 and no key", c, got)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
		t.Error("the key is not pending with no digest")
	}
}

// The activate re-checks the activator's token in the transaction of the write, as the mint does (the trigger api_keys_minter_check,
// on the update that makes a pending key active): a token revoked after the module read it and before the write ends gives no key.
// The revoke is held open in a transaction of the test, so the module's read still finds the token live and the write waits on its row
// in the trigger; the revoke commits then.
func TestAKeyIsNotActivatedByATokenRevokedBeforeTheWriteEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newAppRig(t, nil, nil, seedOf(userTable, tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints, moduleEndsKeys), noteTable))
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	id := s(r.mint(t, acc, keyBody("agent"), 201), "id")
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow))
	_, _, h := r.do(t, "GET", "/api_keys/"+id, acc, "")
	revoke, err := r.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = revoke.Rollback(ctx) }()
	if _, err := revoke.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND kind = 'access'`, annID); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		code int
		body map[string]any
	}
	done := make(chan answer, 1)
	go func() {
		c, got, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", acc, "{}", "If-Match", h.Get("ETag"))
		done <- answer{c, got}
	}()
	waiting := false
	for i := 0; i < 200 && !waiting; i++ { // the write is stopped at the token's row, by the revoke that is not committed
		select {
		case a := <-done:
			t.Fatalf("the activate ended while the token's revoke was open: %d %v", a.code, a.body)
		case <-time.After(50 * time.Millisecond):
		}
		waiting = r.count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%api_keys%'`) > 0
	}
	if !waiting {
		t.Fatal("the activate never waited at the token's row")
	}
	if err := revoke.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	a := <-done
	if a.code == 200 || s(a.body, "digest") != "" {
		t.Errorf("a token revoked before the write ended activated the key: %d %v", a.code, a.body)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
		t.Error("the key is not pending with no digest")
	}
}

// The trigger alone, by SQL: the update that makes a pending key active names the minter's token (the Hook does), and the trigger finds it
// live or refuses; it clears the member, as it does at the mint.
func TestTheTriggerOfTheMinterChecksTheActivate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newAppRig(t, nil, nil, seedOf(userTable, tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints, moduleEndsKeys), noteTable))
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	first, second := s(r.mint(t, acc, keyBody("agent"), 201), "id"), s(r.mint(t, acc, keyBody("agent"), 201), "id")
	var token string
	if err := r.pool.QueryRow(ctx, `SELECT id::text FROM identity.token WHERE actor = $1 AND kind = 'access'`, annID).Scan(&token); err != nil {
		t.Fatal(err)
	}
	const activate = `UPDATE api_keys SET status = 'active', digest = $3, minted_by_token = $1 WHERE id = $2`
	if _, err := r.pool.Exec(ctx, activate, token, first, "d1"); err != nil {
		t.Fatalf("the activate with the live token of the actor: %v", err)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+first+`' AND status = 'active' AND minted_by_token = ''`); n != 1 {
		t.Error("the trigger left the minter's token in the key")
	}
	if _, err := r.pool.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE id = $1`, token); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, activate, token, second, "d2"); err == nil || !strings.Contains(err.Error(), "no longer valid") {
		t.Errorf("the activate with a revoked token: %v, want the trigger's refusal", err)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+second+`' AND status = 'pending'`); n != 1 {
		t.Error("the key is not pending")
	}
}

// The Hook asks the gate itself: an activate the module did not gate (it carries no token the module read) is refused, however the rows
// would answer, so a route that does not pass through the module cannot activate a key.
func TestTheHookRefusesAnActivateTheModuleDidNotGate(t *testing.T) {
	t.Parallel()
	old := map[string]any{"actor": "a", "scopes": "notes:read", "audience": resource, "status": "pending"}
	rec := maps.Clone(old)
	rec["status"] = "active"
	req := z0.Request{Resource: "api_key", Op: z0.OpPatch, Action: "activate", Actor: "a", Kind: z0.KindPerson, Old: old, New: rec}
	if err := (identity.APIKey{}).Hook()(context.Background(), req, rec); err == nil {
		t.Error("the Hook lets an activate through that no gate of the module read")
	}
}

// The key mint is an issue path of the credential end (Offboard L-c): the trigger of the minter reads the user in the inserting transaction, so a
// mint (and an activate) for a user who is disabled is refused although the minter's token was never revoked.
func TestAKeyForADisabledUserIsRefusedByTheTrigger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newAppRig(t, nil, nil, seedOf(userTable, tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints, moduleEndsKeys), noteTable))
	annID, tk := r.user(t, "ann@example.com")
	pending := s(r.mint(t, s(tk, "access_token"), keyBody("agent"), 201), "id")
	var token string
	if err := r.pool.QueryRow(ctx, `SELECT id::text FROM identity.token WHERE actor = $1 AND kind = 'access'`, annID).Scan(&token); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, annID); err != nil { // the token stays live: only the user is read
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET status = 'active', digest = 'd1', minted_by_token = $1 WHERE id = $2`, token, pending); err == nil || !strings.Contains(err.Error(), "no longer valid") {
		t.Errorf("the activate for a disabled user: %v, want the trigger's refusal", err)
	}
}
