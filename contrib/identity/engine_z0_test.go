// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// keyRules is the rule source of these tests: a WithRules source that rules the keys by the rows an app could write (a person's
// access token may make a key, an agent may when agents is set, nobody may declare a person) and, besides, the reads and the renames of
// ownRules.
type keyRules struct {
	agents, denyAll, fail flag
	allowWrites           flag // the rows allow every update and patch of the actor's own key and user record (the shape of the owner-only row: no fields)
	allowAll              flag // the rows allow every action but a create on the actor's own key (the owner-only row: delete and restore too)
	allowMint             flag // the rows allow every create of a key, whoever asks (a loose row: the code alone limits the minter)
}

// tables are the tables of user and api_key the flags say.
func (k *keyRules) tables() (user, key string) {
	row := func(key, effect string, when ...string) string {
		return `{"key":"` + key + `","when":{"all":[` + strings.Join(when, ",") + `]},"then":{"effect":"` + effect + `"}}`
	}
	const create, mine = `{"field":"$request.action","eq":"create"}`, `{"field":"created_by","eq":{"ref":"$actor.id"}}`
	const activate = `{"field":"$request.action","eq":"activate"}` // a person's create is judged as the activate too
	users, keys := []string{ownUserRow, moduleWritesUser}, []string{ownKeyReads, ownKeyWrites}
	if k.allowWrites.Load() {
		users = append(users, row("user-writes", "allow", `{"field":"$request.action","in":["update","patch","delete","restore"]}`, `{"field":"id","eq":{"ref":"$actor.id"}}`))
		keys = append(keys, row("key-writes", "allow", `{"field":"$request.action","in":["update","patch"]}`, mine))
	}
	if k.allowAll.Load() {
		keys = append(keys, row("key-all", "allow", `{"field":"$request.action","ne":"create"}`, mine))
	}
	switch {
	case k.allowMint.Load():
		keys = append(keys, row("any-mint", "allow", create), row("any-activate", "allow", activate))
	default:
		keys = append(keys, row("no-via", "deny", create, `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`),
			row("login-mints", "allow", create, `{"field":"$request.kind","eq":"person"}`, `{"field":"$request.token","eq":"access"}`),
			row("login-activates", "allow", activate, `{"field":"$request.kind","eq":"person"}`, `{"field":"$request.token","eq":"access"}`))
		if k.denyAll.Load() {
			keys = append(keys, row("deny-all", "deny", create))
		}
		if k.agents.Load() {
			keys = append(keys, row("agents-mint", "allow", create, `{"field":"$request.kind","eq":"agent"}`))
		}
	}
	return rowsTable("", users...), rowsTable("", append(keys, moduleEndsKeys)...)
}

// seed is the option of the tables the flags say, and puts them in force at each change of a flag once the app of r runs.
func (k *keyRules) seed(t *testing.T, r **tokRig, extra ...string) []z0.Option {
	sync := func() {
		user, key := k.tables()
		setTable(t, (*r).srv.URL, "user", user)
		mendTable(t, (*r).pool, "api_key") // after a fail
		setTable(t, (*r).srv.URL, "api_key", key)
		if k.fail.Load() { // the rows cannot be read
			breakTable(t, (*r).pool, "api_key")
		}
	}
	for _, f := range []*flag{&k.agents, &k.denyAll, &k.fail, &k.allowWrites, &k.allowAll, &k.allowMint} {
		f.sync = sync
	}
	user, key := k.tables()
	return seedOf(append([]string{`{"name":"user","resource":"user","table":` + user + `}`, `{"name":"api_key","resource":"api_key","table":` + key + `}`}, extra...)...)
}

// noRules as the options of newAppRig make an app with no rule for anybody: its keys and users are closed, and the one table of the keys has the
// rows the module needs (the app does not start without them). A nil list gets ownSeed.
var noRules = seedOf(tableOf("api_key", "", moduleEndsKeys), tableOf("user", "", moduleWritesUser))

// keyRig is newAppRig on the tables of k. The module asks no question for a key now: core makes it and the rows judge it.
func keyRig(t *testing.T, k *keyRules, send mail.Transport, appOpts ...z0.Option) *tokRig {
	t.Helper()
	var r *tokRig
	r = newAppRig(t, nil, send, append(k.seed(t, &r, noteTable), appOpts...))
	return r
}

func engineRig(t *testing.T, k *keyRules, appOpts ...z0.Option) *tokRig {
	t.Helper()
	return keyRig(t, k, nil, appOpts...)
}

func keyBody(kind string, scopes ...string) string {
	if len(scopes) == 0 {
		scopes = []string{"notes:read", "notes:list"}
	}
	return `{"name":"k","kind":"` + kind + `","scopes":"` + strings.Join(scopes, " ") + `","audience":"` + resource + `"}`
}

// The create asks the rows: a key is made when they say yes, with the declared kind in its column; a body that is not a kind is a 400 before the
// rows are asked; a key never makes a key, whatever the rows say; the trigger holds the scopes within the minter's.
func TestEngineJudgesTheMint(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	r := engineRig(t, k)
	ctx := context.Background()
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	post := func(token, body string) (int, map[string]any) {
		c, out, _ := r.do(t, "POST", "/api_keys", token, body)
		return c, out
	}
	var ids []string
	for _, kind := range []string{"agent", "service"} {
		c, out := post(acc, keyBody(kind, "notes:read"))
		if c != 201 {
			t.Fatalf("mint %s: %d %v", kind, c, out)
		}
		var got string
		if err := r.pool.QueryRow(ctx, `SELECT kind FROM api_keys WHERE id = $1`, s(out, "id")).Scan(&got); err != nil || got != kind {
			t.Errorf("the column kind of a %s key: %q %v", kind, got, err)
		}
		ids = append(ids, s(out, "digest"))
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 2 {
		t.Errorf("%d keys for 2 mints", n)
	}
	for _, kind := range []string{"", "person", "system"} { // the body decides the kind, and only agent or service: 400 before the rows are asked
		if c, out := post(acc, keyBody(kind)); c != 400 {
			t.Errorf("kind %q: %d %v", kind, c, out)
		}
	}
	// a key makes no key: the rows deny a service, and let an agent through, and the code still says no
	for _, agents := range []bool{false, true} {
		k.agents.Store(agents)
		for i, name := range []string{"agent", "service"} {
			if c, out := post(ids[i], keyBody("agent")); c != 403 {
				t.Errorf("a %s key makes a key (agents %v): %d %v", name, agents, c, out)
			}
		}
	}
	if k.agents.Store(false); r.count(t, `SELECT count(*) FROM api_keys`) != 2 {
		t.Error("a key made a key")
	}
	// the rows allow, and the trigger keeps its bound: no scope the minter's token lacks (a narrowed login is checked, so it names the scopes of the create)
	_, _ = r.pool.Exec(ctx, `UPDATE identity.token SET scopes = '{notes:read,api_keys:create,api_keys:activate}' WHERE kind = 'access'`)
	if c, out := post(acc, keyBody("agent", "notes:write")); c != 422 {
		t.Errorf("a wider key: %d %v", c, out)
	}
	if c, out := post(acc, keyBody("agent", "notes:read")); c != 201 {
		t.Errorf("a narrower key: %d %v", c, out)
	}
}

// The rows deny: no key, by the create or by a /batch of the client with or without dry_run; a body that names the members the Hook sets is a 400.
func TestEngineDenyRefusesEveryRoad(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.denyAll.Store(true)
	r := engineRig(t, k)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	r.mint(t, acc, keyBody("agent"), 403)
	for _, dry := range []string{"true", "false"} {
		batch := `{"dry_run":` + dry + `,"operations":[{"resource":"api_keys","op":"create","body":` + keyBody("agent") + `}]}`
		_, _, _ = r.do(t, "POST", "/batch", acc, batch)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys under a deny", n)
	}
	k.denyAll.Store(false)
	named := `{"name":"n","actor":"` + id + `","scopes":"notes:read","audience":"` + resource + `","kind":"agent"}`
	if c, out, _ := r.do(t, "POST", "/api_keys", acc, named); c != 400 { // the actor is the Hook's (HookSet)
		t.Errorf("a body that names the actor: %d %v", c, out)
	}
	r.mint(t, acc, keyBody("agent"), 201)
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys", n)
	}
}

// When the rows cannot be read the create makes no key (403, closed), a deny makes none, and no token is written to a log. (The base path and the
// Location of the answer are core's now: its own tests hold them.)
func TestEngineWhenTheRowsFailOrDenyNoKeyIsMade(t *testing.T) {
	k := &keyRules{} // not parallel: it swaps the default logger
	r := engineRig(t, k)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	r.mint(t, acc, keyBody("agent"), 201)
	k.fail.Store(true)
	r.mint(t, acc, keyBody("agent"), 403) // the engine of the core answers a Rule that fails as a refusal: closed
	k.fail.Store(false)
	k.denyAll.Store(true)
	r.mint(t, acc, keyBody("agent"), 403)
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys", n)
	}
	if strings.Contains(logs.String(), acc) {
		t.Error("the token of the caller is in a log")
	}
}

// The world changes after the Verify and before the write: the trigger reads the minter again, in the write's transaction, and no key is made.
// r.edit runs after the verifier, so the kill runs once between the two.
func TestEngineTheMinterChangesBetweenTheVerifyAndTheWrite(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	r := engineRig(t, k)
	for i, kill := range []string{
		`UPDATE identity.token SET revoked_at = now()`,
		`DELETE FROM identity.token WHERE kind = 'access'`, // no record of the minter
		`UPDATE identity.token SET expires_at = now() - interval '1 second'`,
		`UPDATE users SET disabled_at = now()`,
		`UPDATE identity.token SET scopes = '{notes:read}'`,
	} {
		_, tk := r.user(t, "u"+string(rune('a'+i))+"@example.com")
		var once sync.Once
		r.edit.Store(func(p z0.Principal) z0.Principal {
			once.Do(func() { _, _ = r.pool.Exec(context.Background(), kill) })
			return p
		})
		c, out, _ := r.do(t, "POST", "/api_keys", s(tk, "access_token"), keyBody("agent"))
		r.edit.Store(func(p z0.Principal) z0.Principal { return p })
		if c != 422 {
			t.Errorf("%s: %d %v", kill, c, out)
		}
		if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
			t.Fatalf("%s: %d keys", kill, n)
		}
	}
}

// A token of an outside issuer that claims to be an access token, or names a token that is not there, makes no key; two mints at once both
// get theirs.
func TestEngineForgedClaimsAndConcurrentMints(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	r := engineRig(t, k)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	for want, claims := range map[int]map[string]any{
		422: {"token_kind": "access", "token_id": "00000000-0000-4000-8000-000000000001", "auth_time": time.Now().Unix()}, // the row it names is not there: the trigger
		403: {"token_kind": "access", "auth_time": time.Now().Unix()},                                                     // no token id
	} {
		r.edit.Store(func(p z0.Principal) z0.Principal { p.Claims = claims; return p })
		r.mint(t, acc, keyBody("agent"), want)
	}
	r.edit.Store(func(p z0.Principal) z0.Principal { p.Via = "an-agent"; return p }) // a person reached through an agent
	r.mint(t, acc, keyBody("agent"), 403)
	r.edit.Store(func(p z0.Principal) z0.Principal { return p })
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Fatalf("%d keys", n)
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = r.do(t, "POST", "/api_keys", acc, keyBody("agent"))
		}()
	}
	wg.Wait()
	if codes[0] != 201 || codes[1] != 201 || r.count(t, `SELECT count(*) FROM api_keys`) != 2 {
		t.Errorf("two mints at once: %v", codes)
	}
}

// With no rule at all the keys and the users are closed: nobody makes, lists, reads, renames or deletes a key, and nobody reads a user, a
// person's access token included; the message of the refusal names the way out.
func TestWithNoPolicyTheKeysAndTheUsersAreClosed(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, noRules)
	ann, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	c, out, _ := r.do(t, "POST", "/api_keys", acc, keyBody("agent", "notes:read"))
	if c != 403 || out["code"] != "forbidden" {
		t.Errorf("mint with no policy: %d %v", c, out)
	}
	for _, path := range []string{"/api_keys", "/users", "/users/" + ann} {
		if c, _, _ := r.do(t, "GET", path, acc, ""); c != 403 && c != 404 {
			t.Errorf("GET %s with no policy: %d", path, c)
		}
	}
	if c, _, _ := r.do(t, "POST", "/api_keys", acc, `{"name":"k","actor":"`+ann+`","scopes":"notes:read","audience":"x"}`); c != 400 {
		t.Errorf("a key created through the API with no policy: %d, want 400 (the actor is the Hook's)", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys", n)
	}
}

// Under an engine whose rows allow every update of the owner's key, the members the verifier reads stay as the mint wrote them: a PATCH of
// scopes, actor, audience, kind or expiry is refused (and the key does not change), a rename passes. So a key is never widened, never given to
// another user, never made to last for ever.
func TestEngineFrozenMembersOfAKey(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.allowWrites.Store(true)
	r := engineRig(t, k)
	_, tk := r.user(t, "ann@example.com")
	bobID, _ := r.user(t, "bob@example.com")
	acc := s(tk, "access_token")
	out := r.mint(t, acc, keyBody("agent", "notes:read"), 201)
	url := "/api_keys/" + s(out, "id")
	etag := func() string { _, _, h := r.do(t, "GET", url, acc, ""); return h.Get("ETag") }
	var scopes, actor, kind string
	snapshot := func() (string, string, string) {
		if err := r.pool.QueryRow(context.Background(), `SELECT scopes, actor, kind FROM api_keys WHERE id = $1`, s(out, "id")).Scan(&scopes, &actor, &kind); err != nil {
			t.Fatal(err)
		}
		return scopes, actor, kind
	}
	scopes0, actor0, kind0 := snapshot()
	for name, body := range map[string]string{"scopes": `{"scopes":"notes:read notes:write"}`, "audience": `{"audience":"x"}`, "actor": `{"actor":"` + bobID + `"}`,
		"kind": `{"kind":"person"}`, "expires_at": `{"expires_at":"2099-01-01T00:00:00Z"}`, "all at once": `{"scopes":"notes:write","expires_at":null,"kind":"person"}`,
		"prefix": `{"prefix":"z0k_zzzzzz"}`, "minted_by_family": `{"minted_by_family":"x"}`} {
		// the members the verifier reads change by no write: the ones the module sets and the hint are refused as `generated`, a kind that is
		// no kind of a key by its enum, the rest as `immutable`
		code := "immutable"
		switch name {
		case "prefix", "actor", "minted_by_family":
			code = "generated"
		case "kind", "all at once":
			code = "not_in_enum"
		}
		if c, o, _ := r.do(t, "PATCH", url, acc, body, "If-Match", etag()); c != 400 || !says(o, code) {
			t.Errorf("patch of %s: %d %v", name, c, o)
		}
	}
	if sc, ac, kd := snapshot(); sc != scopes0 || ac != actor0 || kd != kind0 {
		t.Errorf("the key changed: %q %q %q, was %q %q %q", sc, ac, kd, scopes0, actor0, kind0)
	}
	if c, o, _ := r.do(t, "PATCH", url, acc, `{"name":"renamed"}`, "If-Match", etag()); c != 200 || o["name"] != "renamed" {
		t.Errorf("rename: %d %v", c, o)
	}
	// the key, once widened or moved, would write notes as ann or bob: it still cannot write
	if c, _, _ := r.do(t, "POST", "/notes", s(out, "key"), `{"name":"x"}`); c != 403 {
		t.Errorf("the key writes a note: %d", c)
	}
}

// A key that was deleted stays revoked: a restore skips the checks of the mint (the access token, a recent login, the cap of live keys), so
// it is refused whether a row allows it (the shape of the owner-only row) or the rows allow the actor's own keys only.
func TestDeletedKeyIsNotRestored(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*keyRules){
		"a row allows every action": func(k *keyRules) { k.allowAll.Store(true) },
		"the rows of the own keys":  func(*keyRules) {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := &keyRules{}
			set(k)
			r := engineRig(t, k)
			_, tk := r.user(t, "ann@example.com")
			acc := s(tk, "access_token")
			out := r.mint(t, acc, keyBody("agent", "notes:read", "notes:list"), 201)
			if c, _, _ := r.do(t, "GET", "/notes", s(out, "key"), ""); c != 200 {
				t.Fatalf("the new key reads notes: %d", c)
			}
			url := "/api_keys/" + s(out, "id")
			_, _, h := r.do(t, "GET", url, acc, "")
			if c, o, _ := r.do(t, "DELETE", url, acc, "", "If-Match", h.Get("ETag")); c != 200 && c != 204 {
				t.Fatalf("delete: %d %v", c, o)
			}
			var version int
			if err := r.pool.QueryRow(context.Background(), `SELECT version FROM api_keys WHERE id = $1`, s(out, "id")).Scan(&version); err != nil {
				t.Fatal(err)
			}
			c, o, _ := r.do(t, "POST", url+"/restore", acc, "", "If-Match", `"`+strconv.Itoa(version)+`"`)
			if c == 200 || c == 204 {
				t.Errorf("a deleted key was restored: %d %v", c, o)
			}
			if name == "a row allows every action" && c != 422 {
				t.Errorf("restore: %d %v, want 422 hook_refused", c, o)
			}
			if c, _, _ := r.do(t, "GET", "/notes", s(out, "key"), ""); c != 401 {
				t.Errorf("the deleted key answers %d, want 401", c)
			}
		})
	}
}

// The same for the user's record: the mechanism of verification is the module's, whatever the rows allow; and the module's own flows still
// verify an address (they write through the pool, not through the API).
func TestEngineVerificationIsTheModulesOwn(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.allowWrites.Store(true)
	mails := make(inbox, 20)
	r := keyRig(t, k, mails.send)
	ch, code := r.signup(t, mails, "ann@example.com", "my own password 1")
	if c, out := r.login(t, "ann@example.com", "my own password 1"); c != 401 {
		t.Fatalf("login before the proof: %d %v", c, out)
	}
	c, tk := r.prove(t, ch, "ann@example.com", "verify", code, "")
	if c != 200 {
		t.Fatalf("verify under the engine: %d %v", c, tk)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_verified_at IS NOT NULL`); n != 1 {
		t.Fatalf("verified users: %d", n)
	}
	id := r.userID(t, "ann@example.com")
	acc := s(tk, "access_token")
	url := "/users/" + id
	etag := func() string { _, _, h := r.do(t, "GET", url, acc, ""); return h.Get("ETag") }
	for name, body := range map[string]string{"email_key": `{"email_key":"eve@example.com"}`, "email_verified_at": `{"email_verified_at":"2020-01-01T00:00:00Z"}`, "external_id": `{"external_id":"x-1"}`} {
		if c, o, _ := r.do(t, "PATCH", url, acc, body, "If-Match", etag()); c != 400 && c != 422 { // the field (Immutable, HookSet) or the Hook (a key apart from its address)
			t.Errorf("patch of %s: %d %v", name, c, o)
		}
	}
	if c, o, _ := r.do(t, "POST", "/users", acc, `{"email":"eve@example.com","email_key":"eve@example.com","email_verified_at":"2020-01-01T00:00:00Z"}`); c == 201 {
		t.Errorf("a verified user made through the API: %d %v", c, o)
	}
}

// Whatever the rows allow, the minter is limited by the Hook: a person's own fresh access token makes a key of either kind; a minter that is not a
// person makes a key of its own kind and no other, and it ends pending (a non-person has no login to be asked to refresh: the person's fresh
// activate makes it work); a minter reached through an agent makes none.
func TestEngineMinterAttenuationIsCodeWhateverTheRowsAllow(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.allowMint.Store(true)
	r := engineRig(t, k)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	as := func(kind z0.Kind, via string) {
		r.edit.Store(func(p z0.Principal) z0.Principal { p.Kind, p.Via = kind, via; return p })
	}
	for name, c := range map[string]struct {
		kind z0.Kind
		via  string
		body string
		want int
	}{
		"a person makes an agent key":                  {z0.KindPerson, "", "agent", 201},
		"a person makes a service key":                 {z0.KindPerson, "", "service", 201},
		"an agent makes an agent key":                  {z0.KindAgent, "", "agent", 201}, // its own kind: made, pending
		"an agent makes a service key":                 {z0.KindAgent, "", "service", 403},
		"a service makes an agent key":                 {z0.KindService, "", "agent", 403},
		"a service makes a service key":                {z0.KindService, "", "service", 201},
		"a minter of no known kind makes an agent key": {z0.KindUnknown, "", "agent", 403},
		"a person through an agent makes an agent key": {z0.KindPerson, "an-agent", "agent", 403},
		"an agent through an agent makes an agent key": {z0.KindAgent, "an-agent", "agent", 403},
	} {
		as(c.kind, c.via)
		t.Log(name)
		r.mint(t, acc, keyBody(c.body), c.want)
	}
	as(z0.KindPerson, "")
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 4 {
		t.Fatalf("%d keys, want the 2 a person made and the 2 a minter of its own kind made", n)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE status = 'pending' AND digest IS NULL`); n != 2 {
		t.Errorf("%d pending keys with no digest, want the 2 of the agent and the service", n)
	}
}

// The members that decide who may log in and who is an account are the module's, whatever the rows allow: an address changes at /email, an
// address is verified by a code, an account is disabled by the application's own SQL, a deleted account stays deleted; an app's own member is open.
func TestEngineLoginIdentityOfAnAccountIsTheModulesOwn(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.allowWrites.Store(true)
	mails := make(inbox, 20)
	r := keyRig(t, k, mails.send)
	ch, code := r.signup(t, mails, "ann@example.com", "my own password 1")
	c, tk := r.prove(t, ch, "ann@example.com", "verify", code, "")
	if c != 200 {
		t.Fatalf("verify: %d %v", c, tk)
	}
	id := r.userID(t, "ann@example.com")
	acc := s(tk, "access_token")
	url := "/users/" + id
	etag := func() string { _, _, h := r.do(t, "GET", url, acc, ""); return h.Get("ETag") }
	for name, body := range map[string]string{
		"email alone":                  `{"email":"victim@example.com"}`,
		"email with its key":           `{"email":"victim@example.com","email_key":"victim@example.com"}`,
		"the disabled mark":            `{"disabled_at":"2020-01-01T00:00:00Z"}`,
		"the verification":             `{"email_verified_at":null}`,
		"email with a mixed-case copy": `{"email":"Ann@Example.com"}`,
	} {
		want := 400 // the field: Immutable, or HookSet for the disabled mark
		if name == "email alone" {
			want = 422 // the Hook: an address apart from its key
		}
		if c, o, _ := r.do(t, "PATCH", url, acc, body, "If-Match", etag()); c != want {
			t.Errorf("patch of %s: %d %v, want %d", name, c, o, want)
		}
	}
	_, rec, _ := r.do(t, "GET", url, acc, "")
	put := map[string]any{}
	for f, v := range rec {
		put[f] = v
	}
	b, _ := json.Marshal(put)
	if c, o, _ := r.do(t, "PUT", url, acc, string(b), "If-Match", etag()); c != 200 {
		t.Errorf("a record sent back whole and unchanged: %d %v", c, o)
	}
	put["external_id"] = "x-1" // the application's own SQL sets it (HookSet): the API cannot
	b, _ = json.Marshal(put)
	if c, o, _ := r.do(t, "PUT", url, acc, string(b), "If-Match", etag()); c != 400 {
		t.Errorf("put with another external_id: %d %v, want 400", c, o)
	}
	put["external_id"] = rec["external_id"]
	put["email"] = "victim@example.com"
	b, _ = json.Marshal(put)
	if c, o, _ := r.do(t, "PUT", url, acc, string(b), "If-Match", etag()); c != 422 {
		t.Errorf("put with another email: %d %v, want 422", c, o)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email = 'ann@example.com' AND disabled_at IS NULL AND email_verified_at IS NOT NULL`); n != 1 {
		t.Fatalf("the account changed: %d", n)
	}
	if c, o, _ := r.do(t, "DELETE", url, acc, "", "If-Match", etag()); c != 200 && c != 204 {
		t.Fatalf("delete: %d %v", c, o)
	}
	var version int
	if err := r.pool.QueryRow(context.Background(), `SELECT version FROM users WHERE id = $1`, id).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if c, o, _ := r.do(t, "POST", url+"/restore", acc, "", "If-Match", `"`+strconv.Itoa(version)+`"`); c == 200 || c == 204 {
		t.Errorf("a deleted account was restored: %d %v", c, o)
	}
}
