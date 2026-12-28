// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A key is core's create and activate (POST /api_keys, POST /api_keys/{id}/activate), judged by the rows and by the Hook of APIKey.
// These tests ask the assembled App only; engine_z0, activate_gate_z0, reauth_rows_z0 and digest_keys_z0
// hold the rest: the minter killed between the Verify and the write, the audience of an activate, the forged claims.

// denyKeyMakers is a row that refuses the create and the activate of a key, and nothing else.
const denyKeyMakers = `{"key":"deny-keys","when":{"field":"$request.action","in":["create","activate"]},"then":{"effect":"deny"}}`

// pendingRig is an app whose table of api_key lets a person make a key and no row lets them activate it: every key stays pending.
func pendingRig(t *testing.T) *tokRig {
	t.Helper()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, mintTable())
	return r
}

// A login older than 10 minutes gets the 401 step-up of RFC 9470 on the create and on the activate of a key, whatever the rows allow, and only
// where the rows allow: a deny row is the 403 of the row first, stale or fresh. No key is made and no value shown by a refused request.
func TestAStaleLoginGetsTheStepUpOnCreateAndActivateButTheRowsAreFirst(t *testing.T) {
	t.Parallel()
	r := pendingRig(t)
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	pending := s(r.mint(t, acc, keyBody("agent"), 201), "id")
	create := func() (int, map[string]any, string) {
		c, out, h := r.do(t, "POST", "/api_keys", acc, keyBody("agent"))
		return c, out, h.Get("WWW-Authenticate")
	}
	activate := func() (int, map[string]any, string) {
		_, _, h := r.do(t, "GET", "/api_keys/"+pending, acc, "")
		c, out, h := r.do(t, "POST", "/api_keys/"+pending+"/activate", acc, "{}", "If-Match", h.Get("ETag"))
		return c, out, h.Get("WWW-Authenticate")
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow))
	r.stale(t, annID)
	for name, ask := range map[string]func() (int, map[string]any, string){"create": create, "activate": activate} {
		if c, out, www := ask(); c != 401 || s(out, "code") != "insufficient_user_authentication" || !strings.Contains(www, `max_age="600"`) || s(out, "digest") != "" {
			t.Errorf("a stale %s: %d %v %q, want the 401 step-up and no key", name, c, out, www)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys after two refused requests, want the 1 pending one", n)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+pending+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
		t.Error("the key is not pending with no digest")
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", denyKeyMakers, allowAllRow)) // the rows come first: 403, never the step-up
	for name, ask := range map[string]func() (int, map[string]any, string){"create": create, "activate": activate} {
		if c, out, _ := ask(); c != 403 || out["row"] != "deny-keys" {
			t.Errorf("a stale %s under a deny row: %d %v, want the 403 of the row", name, c, out)
		}
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow)) // the control: a fresh login is judged by the rows alone
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET auth_time = now() WHERE actor_id = $1`, annID); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := create(); c != 201 || !strings.HasPrefix(s(out, "digest"), "z0k_") {
		t.Errorf("a fresh create: %d %v", c, out)
	}
	if c, out, _ := activate(); c != 200 || !strings.HasPrefix(s(out, "digest"), "z0k_") {
		t.Errorf("a fresh activate: %d %v", c, out)
	}
}

// The trigger holds a key within its minter's token, in the write's transaction: a create whose audience is not the token's, whose scope the
// token lacks, or that names identity:keys (a scope that no longer exists, whoever holds it) is a 422 and makes no key; the activate meets
// the same function but holds no bound. The Hook says which scope or address it is, and the trigger is what holds it.
func TestAKeyIsNeverWiderThanItsMinterAndNeverHoldsTheOldKeysScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := mintRig(t, "", "")
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	post := func(scopes, audience string) int {
		c, _, _ := r.do(t, "POST", "/api_keys", acc, `{"name":"k","kind":"agent","scopes":"`+scopes+`","audience":"`+audience+`"}`)
		return c
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	if c := post("notes:read", resource+" https://other.example"); c != 422 {
		t.Errorf("an audience the token is not for: %d", c)
	}
	// a narrowed login (checked, so it names the scopes of the create) holds notes:list only
	exec(`UPDATE token SET whole = NULL, scopes = 'notes:list api_keys:create api_keys:activate' WHERE actor_id = $1 AND kind = 'access'`, annID)
	if c := post("notes:read", resource); c != 422 {
		t.Errorf("a scope the token lacks: %d", c)
	}
	// even a token that holds identity:keys makes no key with it
	exec(`UPDATE token SET whole = NULL, scopes = 'notes:read api_keys:create api_keys:activate identity:keys' WHERE actor_id = $1 AND kind = 'access'`, annID)
	if c := post("notes:read identity:keys", resource); c != 422 {
		t.Errorf("identity:keys in a key: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Fatalf("%d keys made by refused requests", n)
	}
	if c := post("notes:read", resource); c != 201 { // the control: within the token, and no old scope
		t.Errorf("a key within its minter: %d", c)
	}
	// The activate holds no bound (the key's one ceiling is set at the mint, and the activator is another person's token); the activate's own test is the trigger's
	// live-token check in activate_gate_z0_test.go.
}

// A key made by a person ends active and its value is in that one answer when the table lets them activate it, and pending, with no value, when
// it does not; the kind of the key is the body's (agent or service) and the actor is the person's whatever the body says.
func TestAPersonsKeyEndsActiveAndShownOnceOrStaysPendingByTheTable(t *testing.T) {
	t.Parallel()
	r := pendingRig(t)
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	for _, kind := range []string{"agent", "service"} {
		out := r.mint(t, acc, keyBody(kind), 201)
		if _, shown := out["digest"]; shown || out["status"] != "pending" || out["kind"] != kind || out["actor_id"] != annID {
			t.Errorf("a %s key the table does not let the person activate: %v", kind, out)
		}
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", ownKeyReads, ownKeyWrites, personMints, personActivates, moduleEndsKeys))
	for _, kind := range []string{"agent", "service"} {
		out := r.mint(t, acc, keyBody(kind), 201)
		key := s(out, "key")
		if !strings.HasPrefix(key, "z0k_") || out["status"] != "active" || out["kind"] != kind || out["actor_id"] != annID || s(out, "prefix") != key[:10] {
			t.Errorf("a %s key the table lets the person activate: %v", kind, out)
		}
		_, got, _ := r.do(t, "GET", "/api_keys/"+s(out, "id"), acc, "")
		if _, shown := got["digest"]; shown || strings.Contains(toJSON(got), key) {
			t.Errorf("a read of the key shows it again: %v", got)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE status = 'active' AND digest ~ '^[0-9a-f]{64}$'`); n != 2 {
		t.Errorf("%d active keys with a digest, want 2", n)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE status = 'pending' AND digest IS NULL`); n != 2 {
		t.Errorf("%d pending keys with no digest, want 2", n)
	}
}

// agentMints lets an agent's token create a key (the rows are the app's; the Hook keeps the kind to the minter's own).
const agentMints = `{"key":"agent-mints","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"agent"}]},"then":{"effect":"allow"}}`

// anyPersonReadsKeys lets any person read a key, so that a person with no activate row meets the 403 of the activate and not the 404 of a record
// no row lets them read.
const anyPersonReadsKeys = `{"key":"person-reads-keys","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// activatesKeys is the row an app writes to let one person activate a key of another actor (an agent's): it names which person, and the Hook
// asks that the caller is a person with a fresh login, and that the key is not another person's own. Without the row every row says no to it.
func activatesKeys(person string) string {
	return `{"key":"admin-activates-keys","when":{"all":[{"field":"$request.action","eq":"activate"},{"field":"$request.kind","eq":"person"},` +
		`{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","eq":"access"},{"field":"$actor.id","eq":"` + person + `"}]},"then":{"effect":"allow"}}`
}

// An agent can act: its create of an agent key is made (201), pending, with no key shown and no step-up (it has no login to be fresh); its own
// activate of it is 403, with the rows' yes or without it (an activate is a person's); a person the rows give no activate is 403; a person the
// rows name, with a stale login, is the 401 step-up and no key is shown; the same person with a fresh login is shown the key once. The agent and
// the persons are three actors: the key's actor is the agent's, and no rule of the Hook ties the activator to it.
func TestAnAgentsKeyStaysPendingAndOnlyAPersonsFreshActivateMakesItWork(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, activatorUsers(), mintTable(agentMints, anyPersonReadsKeys))
	botID, bot := r.user(t, "bot@example.com")
	catID, cat := r.user(t, "cat@example.com") // a person no row names
	annID, ann := r.user(t, "ann@example.com") // the person the row names
	r.edit.Store(func(p z0.Principal) z0.Principal {
		if p.Actor == botID {
			p.Kind = z0.KindAgent
		}
		return p
	})
	r.stale(t, botID) // the agent is asked for no fresh login
	out := r.mint(t, s(bot, "access_token"), keyBody("agent"), 201)
	id := s(out, "id")
	if _, shown := out["digest"]; shown || s(out, "key") != "" || out["status"] != "pending" || out["kind"] != "agent" || out["actor_id"] != botID {
		t.Fatalf("an agent's create: %v, want pending, no key, and the agent as actor", out)
	}
	_, _, h := r.do(t, "GET", "/api_keys/"+id, s(bot, "access_token"), "") // the agent reads its own key
	etag := h.Get("ETag")
	activate := func(token string) (int, map[string]any) {
		c, got, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", token, "{}", "If-Match", etag)
		return c, got
	}
	pending := func(what string) {
		t.Helper()
		if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
			t.Errorf("%s changed the key", what)
		}
	}
	for name, token := range map[string]string{"the agent's own": s(bot, "access_token"), "a person's with no row": s(cat, "access_token")} {
		if c, got := activate(token); c != 403 || s(got, "digest") != "" {
			t.Errorf("%s activate, no row: %d %v, want 403", name, c, got)
		}
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow)) // the rows say yes to everyone: the agent's refusal is core's (OpActivate, persons only)
	if c, got := activate(s(bot, "access_token")); c != 403 || s(got, "digest") != "" {
		t.Errorf("the agent's own activate under an allow-all table: %d %v, want 403", c, got)
	}
	pending("a refused activate")
	setTable(t, r.srv.URL, "api_key", rowsTable("", ownKeyReads, ownKeyWrites, personMints, agentMints, anyPersonReadsKeys, activatesKeys(annID), moduleEndsKeys))
	if c, got := activate(s(cat, "access_token")); c != 403 || s(got, "digest") != "" {
		t.Errorf("a person the row does not name (%s): %d %v, want 403", catID, c, got)
	}
	r.stale(t, annID)
	if c, got := activate(s(ann, "access_token")); c != 401 || s(got, "code") != "insufficient_user_authentication" || s(got, "digest") != "" {
		t.Errorf("the named person's stale activate: %d %v, want the 401 step-up", c, got)
	}
	pending("a stale activate")
	// the person's own login is narrowed to the activate: the key's scopes (notes:read, notes:list) are outside it, and the activate is still 200,
	// for it is the key's minter whose ceiling holds (at the mint), not the activator's; the key keeps the agent's scopes
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET auth_time = now(), whole = NULL, scopes = 'api_keys:activate' WHERE actor_id = $1`, annID); err != nil {
		t.Fatal(err)
	}
	c, got := activate(s(ann, "access_token"))
	key := s(got, "digest")
	if c != 200 || !strings.HasPrefix(key, "z0k_") || got["status"] != "active" {
		t.Fatalf("the named person's fresh activate: %d %v, want the key once", c, got)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND scopes = 'notes:read notes:list' AND actor_id = '`+botID+`'`); n != 1 {
		t.Errorf("the key after the activate is not the agent's with its own scopes: %d", n)
	}
	_, again, _ := r.do(t, "GET", "/api_keys/"+id, s(bot, "access_token"), "")
	if _, shown := again["digest"]; shown || strings.Contains(toJSON(again), key) {
		t.Errorf("a read shows the key again: %v", again)
	}
}

// A key a person made acts as that person, so its secret is shown to that person only (rg3s-2): the administrator the rows name to activate keys
// is refused (403) for ann's pending key, though the row says yes, and the key stays pending with no value shown; ann herself activates it; and
// the key an agent made is still activated by that administrator (the rows choose who installs an agent's key).
func TestAPersonsKeyIsActivatedByItsOwnActorOnly(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, activatorUsers(), mintTable(agentMints, anyPersonReadsKeys))
	botID, bot := r.user(t, "bot@example.com")
	_, ann := r.user(t, "ann@example.com")
	bobID, bob := r.user(t, "bob@example.com") // the administrator the row names
	r.edit.Store(func(p z0.Principal) z0.Principal {
		if p.Actor == botID {
			p.Kind = z0.KindAgent
		}
		return p
	})
	annKey := s(r.mint(t, s(ann, "access_token"), keyBody("agent"), 201), "id") // pending: no row lets ann activate it yet
	botKey := s(r.mint(t, s(bot, "access_token"), keyBody("agent"), 201), "id")
	setTable(t, r.srv.URL, "api_key", rowsTable("", ownKeyReads, ownKeyWrites, personMints, agentMints, anyPersonReadsKeys, activatesKeys(bobID), personActivates, moduleEndsKeys))
	activate := func(token, id string) (int, map[string]any) {
		t.Helper()
		_, _, h := r.do(t, "GET", "/api_keys/"+id, token, "")
		c, got, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", token, "{}", "If-Match", h.Get("ETag"))
		return c, got
	}
	if c, got := activate(s(bob, "access_token"), annKey); c != 403 || s(got, "digest") != "" {
		t.Errorf("the administrator's activate of a person's key: %d %v, want 403 and no value", c, got)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+annKey+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
		t.Error("a refused activate changed the person's key")
	}
	if c, got := activate(s(ann, "access_token"), annKey); c != 200 || !strings.HasPrefix(s(got, "digest"), "z0k_") {
		t.Errorf("the person's own activate: %d %v, want the key once", c, got)
	}
	if c, got := activate(s(bob, "access_token"), botKey); c != 200 || !strings.HasPrefix(s(got, "digest"), "z0k_") {
		t.Errorf("the administrator's activate of an agent's key: %d %v, want the key once", c, got)
	}
}

// Law: RefScope.named_cases. An activator the rows let activate an agent's key, whose rows do not let them get the agent's user, activates it: the
// activate names no edge, and the key's edge to its user is kept, so it is not judged again (it was judged at the mint). The answer reads nothing of
// the user.
func TestAnActivatorWhoMayNotGetTheKeysUserActivatesItByTheRows(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, mintTable(agentMints, anyPersonReadsKeys))
	botID, bot := r.user(t, "bot@example.com")
	bobID, bob := r.user(t, "bob@example.com")
	r.edit.Store(func(p z0.Principal) z0.Principal {
		if p.Actor == botID {
			p.Kind = z0.KindAgent
		}
		return p
	})
	botKey := s(r.mint(t, s(bot, "access_token"), keyBody("agent"), 201), "id")
	setTable(t, r.srv.URL, "api_key", rowsTable("", ownKeyReads, ownKeyWrites, personMints, agentMints, anyPersonReadsKeys, activatesKeys(bobID), moduleEndsKeys))
	_, _, h := r.do(t, "GET", "/api_keys/"+botKey, s(bob, "access_token"), "")
	if c, got, _ := r.do(t, "POST", "/api_keys/"+botKey+"/activate", s(bob, "access_token"), "{}", "If-Match", h.Get("ETag")); c != 200 || !strings.HasPrefix(s(got, "digest"), "z0k_") {
		t.Errorf("the activate of a key whose user the activator may not get: %d %v, want the key once", c, got)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+botKey+`' AND status = 'active' AND actor_id = '`+botID+`'`); n != 1 {
		t.Error("the activated key does not name its user")
	}
}

// Only a login's own request makes or activates a key: a z0.Do of any handler (the module's own, for a person or for no one, or another module's)
// is refused, though the rows (here: every action allowed) let it: for a person it is the Hook's 403 (z0.ErrForbidden), for a handler with no
// caller core's own refusal of a key with no one to show it to; nothing is stored. The same body by the person over HTTP is made.
func TestAModuleDoMakesNoKey(t *testing.T) {
	t.Parallel()
	other, option := z0.WithPlugin(z0.Plugin{Name: "other", Handler: z0.Handler{Name: "other"}})
	r := mintRig(t, "", "", option)
	annID, tk := r.user(t, "ann@example.com")
	body := map[string]any{"name": "k", "kind": "agent", "scopes": "notes:read", "audience": resource}
	ctx := r.app.Context(context.Background())
	person := z0.Principal{Actor: annID, Kind: z0.KindPerson}
	for name, c := range map[string]struct {
		as        z0.Authority
		forbidden bool // the Hook's refusal; a handler with no caller is stopped before it, by core: a key is shown to a signed-in caller only
	}{
		"the module's handler":        {z0.AsHandler(r.m.Self()), false},
		"the module for the person":   {z0.AsHandlerFor(r.m.Self(), person), true},
		"another module's handler":    {z0.AsHandler(other), false},
		"another module for a person": {z0.AsHandlerFor(other, person), true},
	} {
		err := z0.Do(ctx, c.as, func(tx z0.Tx) error { _, e := tx.Create("api_key", body); return e })
		if err == nil || c.forbidden && !errors.Is(err, z0.ErrForbidden) {
			t.Errorf("%s made a key: %v (want a refusal, z0.ErrForbidden %v)", name, err, c.forbidden)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Fatalf("%d keys made by a Do", n)
	}
	r.mint(t, s(tk, "access_token"), keyBody("agent", "notes:read"), 201)
}

// identity:keys is in no scope list: not in the scope a login answers or its token row holds, not in the document of the API, and a login's
// answer names the scopes of the keys by core's own names.
func TestTheScopeIdentityKeysIsInNoList(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	if sc := s(tk, "scope"); strings.Contains(sc, "identity:keys") {
		t.Errorf("the scope of a login: %q", sc)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE 'identity:keys' = ANY (string_to_array(scopes, ' '))`); n != 0 {
		t.Errorf("%d tokens hold identity:keys", n)
	}
	c, doc, _ := r.do(t, "GET", "/openapi.json", s(tk, "access_token"), "")
	if raw := toJSON(doc); c != 200 || strings.Contains(raw, "identity:keys") || !strings.Contains(raw, "api_keys:create") {
		t.Errorf("the OpenAPI document: %d, holds identity:keys %v, holds api_keys:create %v", c, strings.Contains(raw, "identity:keys"), strings.Contains(raw, "api_keys:create"))
	}
}

// A key asked for with a scope or an address that the login has not says which, and what the login has: its own, and nothing of whether there is such a scope.
func TestAKeyRefusedForAScopeSaysWhichAndWhatTheLoginHas(t *testing.T) {
	t.Parallel()
	r := mintRig(t, "", "")
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	refused := func(scopes, audience, field string, says ...string) {
		t.Helper()
		c, out, _ := r.do(t, "POST", "/api_keys", acc, `{"name":"k","kind":"agent","scopes":"`+scopes+`","audience":"`+audience+`"}`)
		text := toJSON(out)
		if c != 422 || !strings.Contains(text, `"field":"`+field+`"`) || strings.Contains(text, "no longer valid") {
			t.Errorf("%s for %s: %d %s, want a 422 at %s", scopes, audience, c, text, field)
		}
		for _, want := range says {
			if !strings.Contains(text, want) {
				t.Errorf("%s for %s: %s, want %q in it", scopes, audience, text, want)
			}
		}
	}
	// the login of a person has every scope that the app has: one that is no scope at all is told alike
	refused("notes:fly", resource, "/scopes", "notes:fly", "notes:list")
	// a resource that is written wrong has none beside it, and the list is cut: the way to its scopes is said before that
	refused("note:read", resource, "/scopes", "note:read", "/catalogue.json?resource=")
	refused("notes:read", resource+" https://other.example", "/audience", "https://other.example", resource)
	// a login that a release of before narrowed
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET whole = NULL, scopes = 'api_keys:activate api_keys:create notes:list' WHERE actor_id = $1 AND kind = 'access'`, annID); err != nil {
		t.Fatal(err)
	}
	refused("notes:list notes:read notes:fly", resource, "/scopes", "notes:read", "notes:fly", "notes:list, api_keys:activate, api_keys:create") // (those of the same list first)
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys made by refused requests", n)
	}
	if c, out, _ := r.do(t, "POST", "/api_keys", acc, keyBody("agent", "notes:list")); c != 201 { // the control
		t.Errorf("a key within the login: %d %v", c, out)
	}
}
