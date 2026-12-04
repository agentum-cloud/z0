// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// keyRules stands for the policy engine in these tests: a WithRules source that rules the keys by the rows an app could write (a person's
// access token may make a key, an agent may when agents is set, nobody may declare a person) and, besides, the reads and the renames of
// ownRules.
type keyRules struct {
	agents, denyAll, fail atomic.Bool
	allowWrites           atomic.Bool // the rows allow every update and patch of the actor's own key and user record (the shape of the owner-only row: no fields)
	allowAll              atomic.Bool // the rows allow every action but a create on the actor's own key (the owner-only row: delete and restore too)
	allowMint             atomic.Bool // the rows allow every create of a key, whoever asks (a loose row: the code alone limits the minter)
	asked                 atomic.Int32
	onJudge               atomic.Pointer[func()] // runs once, when a create is judged: the world changes between the dry run and the write
}

func (k *keyRules) rules(resource string) z0.Rule {
	if resource == "user" && k.allowWrites.Load() {
		return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			if req.Op == z0.OpUpdate || req.Op == z0.OpPatch || req.Op == z0.OpDelete || req.Op == z0.OpRestore {
				return z0.Allow(z0.Eq("id", req.Actor)), nil
			}
			return ownRules("user")(context.Background(), nil, req)
		}
	}
	if resource != "api_key" {
		return ownRules(resource)
	}
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		switch {
		case z0.Governing(ctx):
			return z0.Deny(), nil
		case k.allowWrites.Load() && (req.Op == z0.OpUpdate || req.Op == z0.OpPatch):
			return z0.Allow(z0.Eq("created_by", req.Actor)), nil
		case k.allowAll.Load() && req.Op != z0.OpCreate:
			return z0.Allow(z0.Eq("created_by", req.Actor)), nil
		case req.Op != z0.OpCreate:
			return ownRules("api_key")(ctx, nil, req)
		}
		k.asked.Add(1)
		if f := k.onJudge.Swap(nil); f != nil {
			(*f)()
		}
		p, _ := z0.PrincipalFrom(ctx)
		declared, _ := req.New["kind"].(string)
		switch {
		case k.fail.Load():
			return z0.Decision{}, errors.New("the rows cannot be read")
		case k.allowMint.Load():
			return z0.Allow(), nil
		case k.denyAll.Load(), declared == "person", req.Via != "":
			return z0.Deny(), nil
		case req.Kind == z0.KindPerson && p.Claims["token_kind"] == "access", req.Kind == z0.KindAgent && k.agents.Load():
			return z0.Allow(), nil
		}
		return z0.Deny(), nil
	}
}

// ownRules are the rows an app seeds so that a user reads their own record, reads and lists their own keys, renames or deletes one of them
// with the scope identity:keys, and a person's access token makes a key: what the module's own Policy did before the rows said it. It rules
// nothing but the two resources of the module.
func ownRules(resource string) z0.Rule {
	switch resource {
	case "user":
		return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			if req.Op == z0.OpGet && req.Actor != "" {
				return z0.Allow(z0.Eq("id", req.Actor)), nil
			}
			return z0.Deny(), nil
		}
	case "api_key":
		return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			p, ok := z0.PrincipalFrom(ctx)
			switch {
			case req.Actor == "":
				return z0.Deny(), nil
			case req.Op == z0.OpGet || req.Op == z0.OpList:
				return z0.Allow(z0.Eq("actor", req.Actor)), nil
			case req.Op == z0.OpUpdate || req.Op == z0.OpPatch || req.Op == z0.OpDelete:
				if !ok || !slices.Contains(p.Scopes, "identity:keys") {
					return z0.Decision{}, z0.InsufficientScope("identity:keys")
				}
				return z0.Allow(z0.Eq("actor", req.Actor)), nil
			case req.Op == z0.OpCreate && req.Kind == z0.KindPerson && req.Via == "" && p.Claims["token_kind"] == "access":
				return z0.Allow(), nil
			}
			return z0.Deny(), nil
		}
	}
	return nil
}

func engineRig(t *testing.T, k *keyRules, appOpts ...z0.Option) *tokRig {
	t.Helper()
	return newAppRig(t, nil, nil, append([]z0.Option{z0.WithRules(k.rules)}, appOpts...))
}

func keyBody(kind string, scopes ...string) string {
	if len(scopes) == 0 {
		scopes = []string{"notes:read"}
	}
	return `{"name":"k","kind":"` + kind + `","scopes":["` + strings.Join(scopes, `","`) + `"],"audience":["` + resource + `"]}`
}

// The mint asks the rows: a key is made when they say yes, with the declared kind in its column; the dry run leaves no key, no stored
// answer (and takes no Idempotency-Key); a key never makes a key, whatever the rows say; the rows cannot widen what the code limits.
func TestEngineJudgesTheMint(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	r := engineRig(t, k)
	ctx := context.Background()
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	post := func(token, body string) (int, map[string]any) {
		c, out, _ := r.do(t, "POST", "/auth/keys", token, body, "Idempotency-Key", "same-for-both")
		return c, out
	}
	var ids []string
	for _, kind := range []string{"agent", "service"} {
		c, out := post(acc, keyBody(kind, "notes:read", "identity:keys"))
		if c != 201 {
			t.Fatalf("mint %s: %d %v", kind, c, out)
		}
		var got string
		if err := r.pool.QueryRow(ctx, `SELECT kind FROM api_keys WHERE id = $1`, s(out, "id")).Scan(&got); err != nil || got != kind {
			t.Errorf("the column kind of a %s key: %q %v", kind, got, err)
		}
		ids = append(ids, s(out, "key"))
	}
	if n := k.asked.Load(); n != 2 {
		t.Errorf("the rows were asked %d times for 2 mints", n)
	}
	for q, want := range map[string]int{`SELECT count(*) FROM api_keys`: 2, `SELECT count(*) FROM api_keys WHERE prefix = 'z0k_dryrun'`: 0, `SELECT count(*) FROM z0_idempotency`: 0} {
		if n := r.count(t, q); n != want {
			t.Errorf("%s: %d, want %d", q, n, want)
		}
	}
	for _, kind := range []string{"", "person", "system"} { // the body decides the kind, and only agent or service: 400 before the rows are asked
		if c, out := post(acc, keyBody(kind)); c != 400 {
			t.Errorf("kind %q: %d %v", kind, c, out)
		}
	}
	if n := k.asked.Load(); n != 2 {
		t.Errorf("a refused body asked the rows: %d", n)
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
	// the rows allow, and the code keeps its attenuation: no scope the minter's token lacks
	_, _ = r.pool.Exec(ctx, `UPDATE identity.token SET scopes = '{identity:keys,notes:read}' WHERE kind = 'access'`)
	if c, out := post(acc, keyBody("agent", "notes:write")); c != 403 {
		t.Errorf("a wider key: %d %v", c, out)
	}
	if c, out := post(acc, keyBody("agent", "notes:read")); c != 201 {
		t.Errorf("a narrower key: %d %v", c, out)
	}
}

// The rows deny: no key, by the mint, by the resource, or by a /batch of the client with or without dry_run.
func TestEngineDenyRefusesEveryRoad(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.denyAll.Store(true)
	r := engineRig(t, k)
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	r.mint(t, acc, keyBody("agent"), 403)
	rec := `{"name":"n","actor":"` + id + `","prefix":"z0k_aaaaaa","scopes":"notes:read","audience":"` + resource + `","kind":"agent"}`
	if c, out, _ := r.do(t, "POST", "/api_keys", acc, rec); c != 422 {
		t.Errorf("a key made through the resource under the engine: %d %v", c, out)
	}
	k.denyAll.Store(false) // the Hook refuses a create that is not the mint's even when the rows would allow it
	if c, out, _ := r.do(t, "POST", "/api_keys", acc, rec); c != 422 {
		t.Errorf("a key made through the resource, rows allow: %d %v", c, out)
	}
	for _, dry := range []string{"true", "false"} { // a client's own batch cannot pass for the mint's dry run
		batch := `{"dry_run":` + dry + `,"operations":[{"resource":"api_keys","op":"create","body":` + rec + `}]}`
		if c, out, _ := r.do(t, "POST", "/batch", acc, batch); c < 400 {
			t.Errorf("batch dry_run %s: %d %v", dry, c, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys", n)
	}
}

// The mint is a route outside the pipeline: it asks the rows under a base path a proxy removes, and when the rows cannot be read it makes
// no key (503) and writes no token to a log.
func TestEngineMintUnderABasePathAndWhenTheRowsFail(t *testing.T) {
	k := &keyRules{} // not parallel: it swaps the default logger
	r := engineRig(t, k, z0.WithBasePath("/api"))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	proxy := httptest.NewServer(http.StripPrefix("/api", r.srv.Config.Handler))
	t.Cleanup(proxy.Close)
	send := func(body string) int {
		req, _ := http.NewRequest("POST", proxy.URL+"/api/auth/keys", strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+acc)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if c := send(keyBody("agent")); c != 201 || k.asked.Load() != 1 {
		t.Errorf("under /api: %d, asked %d", c, k.asked.Load())
	}
	k.fail.Store(true)
	if c := send(keyBody("agent")); c != 403 { // the engine of the core answers a Rule that fails as a refusal: closed
		t.Errorf("the rows fail: %d", c)
	}
	k.fail.Store(false)
	k.denyAll.Store(true)
	if c := send(keyBody("agent")); c != 403 {
		t.Errorf("the rows deny: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys", n)
	}
	if strings.Contains(logs.String(), acc) {
		t.Error("the token of the caller is in a log")
	}
}

// The world changes after the rows said yes and before the write: the write reads the minter again, under SERIALIZABLE, and makes no key.
func TestEngineTheMinterChangesBetweenTheDryRunAndTheWrite(t *testing.T) {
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
		f := func() { _, _ = r.pool.Exec(context.Background(), kill) }
		k.onJudge.Store(&f)
		c, out, _ := r.do(t, "POST", "/auth/keys", s(tk, "access_token"), keyBody("agent"))
		if c != 401 && c != 403 {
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
		401: {"token_kind": "access", "token_id": "00000000-0000-4000-8000-000000000001"}, // the row it names is not there
		403: {"token_kind": "access"},                                                     // no token id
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
			codes[i], _, _ = r.do(t, "POST", "/auth/keys", acc, keyBody("agent"))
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
	c, out, _ := r.do(t, "POST", "/auth/keys", acc, keyBody("agent", "notes:read", "identity:keys"))
	if c != 403 || !strings.Contains(s(out, "detail"), "rows for api_key") {
		t.Errorf("mint with no policy: %d %v", c, out)
	}
	for _, path := range []string{"/api_keys", "/users", "/users/" + ann} {
		if c, _, _ := r.do(t, "GET", path, acc, ""); c != 403 && c != 404 {
			t.Errorf("GET %s with no policy: %d", path, c)
		}
	}
	if c, _, _ := r.do(t, "POST", "/api_keys", acc, `{"name":"k","actor":"`+ann+`","prefix":"z0k_aaaaaa","scopes":"notes:read","audience":"x"}`); c != 422 {
		t.Errorf("a key created through the API with no policy: %d, want the hook's 422", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys", n)
	}
}

// Population counts who is present: a person for each user who is live, an agent (with its key behind it) or a service for each live key
// of such a user; not a deleted or a disabled one, nor a key with no declared kind.
func TestPopulation(t *testing.T) {
	t.Parallel()
	r := engineRig(t, &keyRules{})
	ctx := context.Background()
	if got, err := r.m.Population(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	ann, tk := r.user(t, "ann@example.com")
	bob, tkb := r.user(t, "bob@example.com")
	cat, _ := r.user(t, "cat@example.com")
	agent := r.mint(t, s(tk, "access_token"), keyBody("agent"), 201)
	svc := r.mint(t, s(tk, "access_token"), keyBody("service"), 201)
	gone := r.mint(t, s(tk, "access_token"), keyBody("agent"), 201)
	old := r.mint(t, s(tk, "access_token"), keyBody("agent"), 201)
	r.mint(t, s(tkb, "access_token"), keyBody("agent"), 201)
	for _, q := range []string{
		`UPDATE api_keys SET deleted_at = now() WHERE id = '` + s(gone, "id") + `'`,
		`DELETE FROM identity.key_digest WHERE key_id = '` + s(old, "id") + `'`, // no declared kind
		`UPDATE users SET disabled_at = now() WHERE id = '` + bob + `'`,
		`UPDATE users SET deleted_at = now() WHERE id = '` + cat + `'`,
	} {
		if _, err := r.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	got, err := r.m.Population(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := func(p lifecycle.Present) string { return p.Actor + "|" + p.Via + "|" + string(p.Kind) }
	have := map[string]bool{}
	for _, p := range got {
		have[id(p)] = true
	}
	want := []lifecycle.Present{{Actor: ann, Kind: z0.KindPerson}, {Actor: ann, Via: s(agent, "id"), Kind: z0.KindAgent}, {Actor: ann, Kind: z0.KindService}}
	if len(got) != len(want) {
		t.Errorf("population %v, want %v", got, want)
	}
	for _, p := range want {
		if !have[id(p)] {
			t.Errorf("%v is missing from %v (service key %s)", p, got, s(svc, "id"))
		}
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
	out := r.mint(t, acc, keyBody("agent", "notes:read", "identity:keys"), 201)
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
	for name, body := range map[string]string{"scopes": `{"scopes":"notes:read notes:write identity:keys"}`, "audience": `{"audience":"x"}`, "actor": `{"actor":"` + bobID + `"}`,
		"kind": `{"kind":"person"}`, "expires_at": `{"expires_at":"2099-01-01T00:00:00Z"}`, "all at once": `{"scopes":"notes:write","expires_at":null,"kind":"person"}`,
		"prefix": `{"prefix":"z0k_zzzzzz"}`, "last_used_at": `{"last_used_at":"2020-01-01T00:00:00Z"}`, "minted_by_family": `{"minted_by_family":"x"}`} {
		if c, o, _ := r.do(t, "PATCH", url, acc, body, "If-Match", etag()); c != 422 && c != 403 {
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
			out := r.mint(t, acc, keyBody("agent", "notes:read", "identity:keys"), 201)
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
	r := newAppRig(t, nil, mails.send, []z0.Option{z0.WithRules(k.rules)})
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
	for name, body := range map[string]string{"email_key": `{"email_key":"eve@example.com"}`, "email_verified_at": `{"email_verified_at":"2020-01-01T00:00:00Z"}`} {
		if c, o, _ := r.do(t, "PATCH", url, acc, body, "If-Match", etag()); c != 422 && c != 403 {
			t.Errorf("patch of %s: %d %v", name, c, o)
		}
	}
	if c, o, _ := r.do(t, "PATCH", url, acc, `{"external_id":"x-1"}`, "If-Match", etag()); c != 200 {
		t.Errorf("a member the module does not guard: %d %v", c, o)
	}
	if c, o, _ := r.do(t, "POST", "/users", acc, `{"email":"eve@example.com","email_key":"eve@example.com","email_verified_at":"2020-01-01T00:00:00Z"}`); c == 201 {
		t.Errorf("a verified user made through the API: %d %v", c, o)
	}
}

// Whatever the rows allow, the minter is limited by the code: a person's own access token makes a key of either kind; a minter that is not a
// person makes a key of its own kind and no other; a minter reached through an agent makes none.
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
		kind  z0.Kind
		via   string
		body  string
		allow bool
	}{
		"a person makes an agent key":                  {z0.KindPerson, "", "agent", true},
		"a person makes a service key":                 {z0.KindPerson, "", "service", true},
		"an agent makes an agent key":                  {z0.KindAgent, "", "agent", true},
		"an agent makes a service key":                 {z0.KindAgent, "", "service", false},
		"a service makes an agent key":                 {z0.KindService, "", "agent", false},
		"a service makes a service key":                {z0.KindService, "", "service", true},
		"a minter of no known kind makes an agent key": {z0.KindUnknown, "", "agent", false},
		"a person through an agent makes an agent key": {z0.KindPerson, "an-agent", "agent", false},
		"an agent through an agent makes an agent key": {z0.KindAgent, "an-agent", "agent", false},
	} {
		as(c.kind, c.via)
		want := 403
		if c.allow {
			want = 201
		}
		t.Log(name)
		r.mint(t, acc, keyBody(c.body), want)
	}
	as(z0.KindPerson, "")
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 4 {
		t.Fatalf("%d keys, want the 4 that were allowed", n)
	}
}

// The members that decide who may log in and who is an account are the module's, whatever the rows allow: an address changes at /email, an
// address is verified by a code, an account is disabled by the application's own SQL, a deleted account stays deleted; an app's own member is open.
func TestEngineLoginIdentityOfAnAccountIsTheModulesOwn(t *testing.T) {
	t.Parallel()
	k := &keyRules{}
	k.allowWrites.Store(true)
	mails := make(inbox, 20)
	r := newAppRig(t, nil, mails.send, []z0.Option{z0.WithRules(k.rules)})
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
		if c, o, _ := r.do(t, "PATCH", url, acc, body, "If-Match", etag()); c != 422 {
			t.Errorf("patch of %s: %d %v, want 422", name, c, o)
		}
	}
	_, rec, _ := r.do(t, "GET", url, acc, "")
	put := map[string]any{}
	for f, v := range rec {
		put[f] = v
	}
	put["external_id"] = "x-1"
	b, _ := json.Marshal(put)
	if c, o, _ := r.do(t, "PUT", url, acc, string(b), "If-Match", etag()); c != 200 {
		t.Errorf("a record sent back whole with an app member changed: %d %v", c, o)
	}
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
