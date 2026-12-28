// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

const tokResource = "http://localhost"

// tokModule is a module that issues its own tokens.
func tokModule(t *testing.T, pool *pgxpool.Pool, opts ...Option) *Identity {
	t.Helper()
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: tokResource, SignupOpen: true}, append([]Option{WithScopes("notes:read", "notes:write")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, m.Close)
	AtEnd(t, func() { closeServed(m) })
	return m
}

var remotes atomic.Int32

// formPost posts a form to the public handler and decodes the JSON answer.
func formPost(m *Identity, path string, kv ...string) (int, map[string]any, http.Header) {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	req := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	publicApp(m).ServeHTTP(w, req)
	var out map[string]any
	_ = json.NewDecoder(w.Result().Body).Decode(&out)
	return w.Code, out, w.Header()
}

// loginAs makes a verified user and logs in; it returns the id and the answer of /login.
func loginAs(t *testing.T, m *Identity, email string) (string, map[string]any) {
	t.Helper()
	id := signed(t, m, email, goodPassword, true)
	return id, login(t, m, email)
}

func login(t *testing.T, m *Identity, email string) map[string]any {
	t.Helper()
	code, body, _ := post(m, "/auth/login", "192.0.2."+string(rune('1'+remotes.Add(1)%200))+":1", cr(email, goodPassword))
	if code != 200 {
		t.Fatalf("login: %d %s", code, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func count(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func refused(t *testing.T, err error, what string) {
	t.Helper()
	if !errors.Is(err, z0.ErrInvalidToken) {
		t.Errorf("%s: %v, want ErrInvalidToken", what, err)
	}
}

// The whole life: a login, the Principal, a refresh, a revoke.
func TestLifecycle(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	id, tk := loginAs(t, m, "ann@example.com")
	if tk["token_type"] != "Bearer" || tk["expires_in"] != float64(3600) || tk["scope"] != "notes:read notes:write" {
		t.Fatalf("login answer: %v", tk)
	}
	acc, ref := str(tk, "access_token"), str(tk, "refresh_token")
	if !strings.HasPrefix(acc, "z0at_") || !strings.HasPrefix(ref, "z0rt_") || len(acc) != 48 || len(ref) != 48 {
		t.Fatalf("shapes: %q %q", acc, ref)
	}
	p, err := m.Verify(ctx, acc)
	if err != nil {
		t.Fatal(err)
	}
	if p.Actor != id || len(p.Scopes) != 0 || p.CheckScopes || tk["scope"] != "notes:read notes:write" || strings.Join(p.Audience, " ") != tokResource+" "+tokResource+"/mcp" ||
		p.Claims["token_kind"] != "access" || p.Claims["token_id"] == "" || p.Claims["auth_time"].(int64) < time.Now().Add(-time.Minute).Unix() ||
		strings.Join(p.Claims["amr"].([]string), ",") != "pwd" {
		t.Errorf("principal: %+v", p)
	}
	_, err = m.Verify(ctx, ref)
	refused(t, err, "a refresh token as a bearer")

	code, tk2, hdr := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", ref)
	if code != 200 || hdr.Get("Cache-Control") != "no-store" || hdr.Get("Pragma") != "no-cache" {
		t.Fatalf("refresh: %d %v %v", code, tk2, hdr)
	}
	acc2, ref2 := str(tk2, "access_token"), str(tk2, "refresh_token")
	if acc2 == acc || ref2 == ref || tk2["scope"] != tk["scope"] || tk2["expires_in"] != float64(3600) || tk2["token_type"] != "Bearer" {
		t.Errorf("refresh answer: %v", tk2)
	}
	if _, err := m.Verify(ctx, acc2); err != nil {
		t.Errorf("the new access token: %v", err)
	}
	if n := count(t, pool, `SELECT count(DISTINCT family) FROM token`); n != 1 {
		t.Errorf("%d families after a rotation", n)
	}
	// a revoke of the access token ends the family: every token of it
	if code, body, _ := formPost(m, "/auth/revoke", "token", acc2); code != 200 {
		t.Fatalf("revoke: %d %v", code, body)
	}
	for name, tok := range map[string]string{"old access": acc, "new access": acc2} {
		_, err := m.Verify(ctx, tok)
		refused(t, err, name+" after the revoke")
	}
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", ref2); code != 400 || body["error"] != "invalid_grant" {
		t.Errorf("refresh after the revoke: %d %v", code, body)
	}
	// The used token again is refused (a login's family has no grace: TestLoginFamilyReuseRevokes says what it ends).
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", ref); code != 400 || body["error"] != "invalid_grant" {
		t.Errorf("the used token again: %d %v", code, body)
	}
	if n := count(t, pool, `SELECT count(*) FROM token`); n != 4 {
		t.Errorf("a refusal wrote rows: %d", n)
	}
}

// A refresh token never authenticates, an access token never refreshes, a key never refreshes or authenticates as a refresh.
//
//testhygiene:serial as every test that records the statements: under load the outbox runner's claim falls into the recording
func TestKindSeparation(t *testing.T) {
	rec := &recorder{}
	pool := newDB(t, rec)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, tk := loginAs(t, m, "ann@example.com")
	acc, ref := str(tk, "access_token"), str(tk, "refresh_token")
	key := mintDirect(t, m, acc)
	rec.take()
	for name, tok := range map[string]string{
		"refresh":        ref,
		"unknown prefix": "z0xx_" + ref[5:],
		"no prefix":      ref[5:],
		"empty":          "",
		"bare prefix":    "z0at_",
		"short":          acc[:20],
		"long":           acc + "A",
		"bad alphabet":   "z0at_" + strings.Repeat("!", 43),
		"padded":         acc + "=",
		"other idp":      "eyJhbGciOiJSUzI1NiJ9.e30.sig",
	} {
		_, err := m.Verify(ctx, tok)
		refused(t, err, name)
	}
	if s := rec.take(); len(s) != 0 {
		t.Errorf("a refresh or unknown token reached the database: %v", s)
	}
	for _, tok := range []string{"z0at_" + ref[5:], "z0k_" + ref[5:]} { // well formed: asked, and no row has that digest
		_, err := m.Verify(ctx, tok)
		refused(t, err, "a refresh body under another prefix")
	}
	for name, tok := range map[string]string{"access": acc, "key": key} {
		if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", tok); code != 400 || body["error"] != "invalid_grant" {
			t.Errorf("%s at /token: %d %v", name, code, body)
		}
	}
	for tok, kind := range map[string]string{acc: "access", key: "key"} {
		if p, err := m.Verify(ctx, tok); err != nil || p.Claims["token_kind"] != kind {
			t.Errorf("%s: %+v %v", kind, p, err)
		} else if _, has := p.Claims[claimKeyScopes]; has != (tok == acc) {
			t.Errorf("%s: %+v, want the scopes of a key on the login alone", kind, p.Claims)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE token SET client_id = 'app1' WHERE kind = 'access'`); err != nil { // as a client's token, which makes no key
		t.Fatal(err)
	}
	if p, err := m.Verify(ctx, acc); err != nil || p.Claims["client_id"] != "app1" || p.Claims[claimKeyScopes] != nil {
		t.Errorf("a client's token: %+v %v, want no scopes of a key", p, err)
	}
	if !Owns(acc) || !Owns(ref) || !Owns(key) || Owns("eyJ") || Owns("Z0AT_x") || Owns("") {
		t.Error("Owns")
	}
}

// mintDirect makes a key for the owner of the access token acc, as the route does after WithAuth.
func mintDirect(t *testing.T, m *Identity, acc string) string {
	t.Helper()
	p, err := m.Verify(context.Background(), acc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.mintKey(context.Background(), p.Claims["token_id"].(string), p.Actor, mintBody{Name: "k", Kind: "agent", Scopes: []string{"notes:read"}, Audience: []string{tokResource}})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	return res.key
}

// mintBody is what mintKey stores of a key.
type mintBody struct {
	Name, Kind       string
	Scopes, Audience []string
}

// mintKey makes a key as core's create does but with no app to judge it: an active row holding the digest, which the trigger api_keys_minter_check
// holds to the live token tokenID and within its scopes and audience (the family is the token's).
func (m *Identity) mintKey(ctx context.Context, tokenID, caller string, b mintBody) (k struct{ id, key string }, err error) {
	key, digest := newToken(prefixKey)
	k.key = key
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO api_keys (id, version, created_at, updated_at, created_by, updated_by, name, actor_id, prefix, scopes, audience, minted_by_session, kind, digest, status, minted_by_token)
			SELECT gen_random_uuid(), 1, now(), now(), $1::text, $1::text, $2, $1::text::uuid, $3, $4, $5, t.family, $7, $8, 'active', $6::text FROM token t WHERE t.id = $6::text::uuid RETURNING id::text`,
			caller, b.Name, key[:10], strings.Join(b.Scopes, " "), strings.Join(b.Audience, " "), tokenID, b.Kind, digest).Scan(&k.id)
	})
	return k, err
}

// Reuse of a used refresh token by an authenticated confidential client (the one party that has a grace): refused inside
// the grace (a second before its end, and no nearer: the database's clock goes on while the test asks), the family revoked after it. A login's family and a public client's have none (refresh_reuse_test.go).
func TestReuseAfterTheGrace(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		age     string // how long ago the token was used
		revoked bool
	}{"grace-1s": {"9 seconds", false}, "grace+1s": {"11 seconds", true}, "long after": {"1 hour", true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			cl := confidential(t, pool)
			ref, _ := seedFamily(t, m, pool, uid, cl)
			_, tk2 := refreshAs(t, m, &cl, ref)
			spentAgo(t, pool, ref, c.age)
			st, body := refreshAs(t, m, &cl, ref)
			wantRefused(t, "the spent token again", st, body)
			_, err := m.Verify(context.Background(), str(tk2, "access_token"))
			if c.revoked {
				refused(t, err, "the access token of a stolen family")
				if code, _ := refreshAs(t, m, &cl, str(tk2, "refresh_token")); code != 400 {
					t.Errorf("the successor still refreshes: %d", code)
				}
			} else if err != nil {
				t.Errorf("a retry inside the grace revoked the family: %v", err)
			} else if code, _ := refreshAs(t, m, &cl, str(tk2, "refresh_token")); code != 200 {
				t.Errorf("the successor does not refresh: %d", code)
			}
		})
	}
}

// With the longest grace, a reuse half a minute later only fails.
func TestReuseGraceOption(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithScopes("notes:read", "notes:write"), WithReuseGrace(time.Minute))
	m.grantsBy(&asker{kinds: map[z0.Kind]bool{z0.KindPerson: true}})
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	cl := confidential(t, pool)
	ref, _ := seedFamily(t, m, pool, uid, cl)
	_, tk2 := refreshAs(t, m, &cl, ref)
	spentAgo(t, pool, ref, "30 seconds")
	refreshAs(t, m, &cl, ref)
	if _, err := m.Verify(context.Background(), str(tk2, "access_token")); err != nil {
		t.Errorf("revoked inside a long grace: %v", err)
	}
}

// Eight refreshes of one token at once: exactly one rotates, the others are refused, and (a login's family has no grace) the family is ended.
func TestConcurrentRefresh(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	_, tk := loginAs(t, m, "ann@example.com")
	ref := str(tk, "refresh_token")
	var wg sync.WaitGroup
	var ok, bad atomic.Int32
	var win atomic.Value
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", ref)
			switch {
			case code == 200:
				ok.Add(1)
				win.Store(body)
			case code == 400 && body["error"] == "invalid_grant":
				bad.Add(1)
			default:
				t.Errorf("%d %v", code, body)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || bad.Load() != 7 {
		t.Fatalf("%d rotations, %d refusals", ok.Load(), bad.Load())
	}
	if n := count(t, pool, `SELECT count(*) FROM token WHERE kind = 'refresh'`); n != 2 {
		t.Errorf("%d refresh rows", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM token WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("%d rows of the family are live", n)
	}
	if _, err := m.Verify(context.Background(), str(win.Load().(map[string]any), "access_token")); err == nil {
		t.Error("the winner's access token still verifies")
	}
}

// A refresh decided before a revoke and written after it inserts nothing: here the revoke is first, and the statement of the rotation
// finds nothing to update.
func TestRefreshAfterRevokeWritesNothing(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	_, tk := loginAs(t, m, "ann@example.com")
	if code, _, _ := formPost(m, "/auth/revoke", "token", str(tk, "refresh_token")); code != 200 {
		t.Fatal(code)
	}
	before := count(t, pool, `SELECT count(*) FROM token`)
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk, "refresh_token")); code != 400 || body["error"] != "invalid_grant" {
		t.Fatalf("%d %v", code, body)
	}
	if n := count(t, pool, `SELECT count(*) FROM token`); n != before {
		t.Errorf("rows %d -> %d", before, n)
	}
	if n := count(t, pool, `SELECT count(*) FROM token WHERE used_at IS NOT NULL`); n != 0 {
		t.Errorf("a revoked token was marked used")
	}
	// the same at the SQL: the statement of the rotation itself, run against a revoked, an expired and a used token
	for name, set := range map[string]string{"revoked": "deleted_at = now()", "expired": "expires_at = now() - interval '1 second'", "used": "used_at = now()"} {
		pool2 := newDB(t, nil)
		m2 := tokModule(t, pool2)
		_, tk := loginAs(t, m2, "ann@example.com")
		_, _ = pool2.Exec(context.Background(), `UPDATE token SET `+set+` WHERE kind = 'refresh'`)
		var n int
		tx, _ := pool2.Begin(context.Background())
		rows, err := tx.Query(context.Background(), rotateSQL, z0.DigestOf(str(tk, "refresh_token")), "", float64(day/time.Second), float64(day/time.Second)) // the idle and age limits a day: only the token's state refuses
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			n++
		}
		rows.Close()
		_ = tx.Rollback(context.Background())
		if n != 0 {
			t.Errorf("the rotation statement hit a %s token", name)
		}
	}
}

// A refresh copies auth_time, amr, scopes and audiences of its parent; resource narrows the access token only.
func TestRefreshCarriesTheGrant(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, tk := loginAs(t, m, "ann@example.com")
	_, _ = pool.Exec(ctx, `UPDATE token SET auth_time = now() - interval '2 days', amr = 'pwd otp'`)
	_, tk2, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk, "refresh_token"), "resource", tokResource+"/mcp")
	p, err := m.Verify(ctx, str(tk2, "access_token"))
	if err != nil {
		t.Fatal(err)
	}
	want := time.Now().Add(-48 * time.Hour).Unix()
	if got := p.Claims["auth_time"].(int64); got < want-5 || got > want+5 || strings.Join(p.Claims["amr"].([]string), ",") != "pwd,otp" {
		t.Errorf("auth_time and amr were not copied: %v", p.Claims)
	}
	if strings.Join(p.Audience, " ") != tokResource+"/mcp" || len(p.Scopes) != 0 { // a login's Principal carries no scope names
		t.Errorf("principal: %+v", p)
	}
	if n := count(t, pool, `SELECT count(*) FROM token WHERE kind = 'refresh' AND cardinality(string_to_array(audience, ' ')) = 2 AND auth_time < now() - interval '1 day'`); n != 2 {
		t.Errorf("the refresh tokens must keep both audiences and the auth_time: %d", n)
	}
	// a resource outside the audiences: refused, and the refresh token is not used up
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk2, "refresh_token"), "resource", "https://evil.example"); code != 400 || body["error"] != "invalid_target" {
		t.Errorf("%d %v", code, body)
	}
	if code, _, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk2, "refresh_token")); code != 200 {
		t.Errorf("the refresh token was used up by a refused resource: %d", code)
	}
}

// The refresh token ends at the idle limit or, at the latest, absolute after the login.
func TestRefreshLifetimes(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool, WithAccessTTL(time.Minute), WithRefreshTTL(2*time.Hour, 3*time.Hour))
	_, tk := loginAs(t, m, "ann@example.com")
	if tk["expires_in"] != float64(60) {
		t.Errorf("expires_in %v", tk["expires_in"])
	}
	ttl := func(kind string) time.Duration {
		var d float64
		if err := pool.QueryRow(context.Background(), `SELECT max(extract(epoch FROM expires_at - now())) FROM token WHERE kind = $1 AND used_at IS NULL`, kind).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return time.Duration(d * float64(time.Second))
	}
	if d := ttl("refresh"); d < 2*time.Hour-time.Minute || d > 2*time.Hour {
		t.Errorf("idle limit: %v", d)
	}
	_, _ = pool.Exec(context.Background(), `UPDATE token SET auth_time = now() - interval '2 hours 30 minutes'`) // 30 minutes of the 3 hours are left
	formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk, "refresh_token"))
	if d := ttl("refresh"); d > 31*time.Minute || d < 29*time.Minute {
		t.Errorf("the absolute limit does not cap the refresh token: %v", d)
	}
	for _, bad := range [][]Option{{WithAccessTTL(0)}, {WithRefreshTTL(time.Hour, time.Minute)}, {WithReuseGrace(-1)}, {WithReuseGrace(time.Minute + time.Millisecond)}, {WithScopes("a b")}, {WithScopes(`a"b`)}, {WithScopes("")}} {
		if _, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: tokResource}, bad...); err == nil {
			t.Errorf("accepted %d options", len(bad))
		}
	}
}

// The one statement of the Verifier: an open write transaction of anyone does not stall it, and a stopped pool is an error that is not a
// refusal (z0 answers 503, never anonymous).
func TestVerifierWaitsForNothingAndFailsClosed(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, tk := loginAs(t, m, "ann@example.com")
	acc := str(tk, "access_token")
	key := mintDirect(t, m, acc)
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE token SET expires_at = expires_at; UPDATE api_keys SET name = name`); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(3*time.Second*raceScale, func() { _ = tx.Rollback(ctx) }) // a Verifier that waited ends here, past the bound below
	start := time.Now()
	for _, tok := range []string{acc, key} {
		if _, err := m.Verify(ctx, tok); err != nil {
			t.Error(err)
		}
	}
	if d := time.Since(start); d > time.Second*raceScale {
		t.Errorf("the Verifier waited %v for an open write transaction", d)
	}
	timer.Stop()
	_ = tx.Rollback(ctx)

	pool.Close()
	for _, tok := range []string{acc, key} {
		if _, err := m.Verify(ctx, tok); err == nil || errors.Is(err, z0.ErrInvalidToken) {
			t.Errorf("a stopped pool: %v", err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Verify(cctx, acc); err == nil || errors.Is(err, z0.ErrInvalidToken) {
		t.Errorf("a cancelled context: %v", err)
	}
}

// last_used_at: written once, then not again for a minute, whatever the number of requests; 32 at once cause no error.
//
//testhygiene:serial as every test that records the statements: under load the outbox runner's claim falls into the recording
func TestLastUsedIsNotAHotRow(t *testing.T) {
	pgtest.Own(t) // the test adds a trigger
	rec := &recorder{}
	pool := newDB(t, rec)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, tk := loginAs(t, m, "ann@example.com")
	key := mintDirect(t, m, str(tk, "access_token"))
	rec.take()
	// a trigger counts the rows that were really updated (the statements the recorder sees may change no row)
	if _, err := pool.Exec(ctx, `CREATE TABLE key_updates (n int);
		CREATE FUNCTION count_key_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO key_updates VALUES (1); RETURN NEW; END $$;
		CREATE TRIGGER count_key_update BEFORE UPDATE ON api_keys FOR EACH ROW EXECUTE FUNCTION count_key_update()`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var errs atomic.Int32
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if _, err := m.Verify(ctx, key); err != nil {
					errs.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if errs.Load() != 0 {
		t.Errorf("%d verifications failed", errs.Load())
	}
	var at time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys`).Scan(&at); err != nil || time.Since(at) > time.Minute {
		t.Fatalf("last_used_at: %v %v", at, err)
	}
	writes := 0
	for _, s := range rec.take() {
		if strings.HasPrefix(s, "UPDATE api_keys") {
			writes++
		}
	}
	if writes > 32*2 {
		t.Errorf("%d writes for 640 requests", writes)
	}
	if n := count(t, pool, `SELECT count(*) FROM key_updates`); n > 2 {
		t.Errorf("%d row updates for 640 requests: last_used_at is written more than once a minute", n)
	}
	// inside the minute: no write at all
	for i := 0; i < 50; i++ {
		_, _ = m.Verify(ctx, key)
	}
	for _, s := range rec.take() {
		if strings.HasPrefix(s, "UPDATE") {
			t.Fatalf("a write inside the minute: %s", s)
		}
	}
	// the write itself refuses to touch a row used inside the minute: a reader that saw it stale before another writer committed does not write twice
	var keyID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM api_keys`).Scan(&keyID)
	if tag, err := pool.Exec(ctx, touchKey, keyID); err != nil || tag.RowsAffected() != 0 {
		t.Errorf("touchKey wrote a row used a moment ago: %v %v", tag, err)
	}
	// a minute later it is written again
	_, _ = pool.Exec(ctx, `UPDATE api_keys SET last_used_at = now() - interval '2 minutes'`)
	_, _ = m.Verify(ctx, key)
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE last_used_at > now() - interval '1 minute'`); n != 1 {
		t.Errorf("last_used_at was not written after a minute")
	}
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE version <> 1`); n != 0 {
		t.Errorf("a use bumped the version")
	}
}

// A disabled user: every token and key stops at once, in the same read; a deleted user takes the tokens with it.
func TestDisabledAndDeletedUsers(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	id, tk := loginAs(t, m, "ann@example.com")
	bid, btk := loginAs(t, m, "bob@example.com")
	key := mintDirect(t, m, str(tk, "access_token"))
	acc, ref := str(tk, "access_token"), str(tk, "refresh_token")
	_, _ = pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, id)
	for name, tok := range map[string]string{"access": acc, "key": key} {
		_, err := m.Verify(ctx, tok)
		refused(t, err, "disabled user's "+name)
	}
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", ref); code != 400 || body["error"] != "invalid_grant" {
		t.Errorf("a disabled user refreshed: %d %v", code, body)
	}
	if _, err := m.Verify(ctx, str(btk, "access_token")); err != nil {
		t.Errorf("another user: %v", err)
	}
	if p, err := m.Verify(ctx, str(btk, "access_token")); err != nil || p.Actor != bid {
		t.Error(p, err)
	}
	_, _ = pool.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, id) // enabled again: the tokens live (disabling is not a revoke)
	if _, err := m.Verify(ctx, acc); err != nil {
		t.Errorf("after enabling: %v", err)
	}
	_, _ = pool.Exec(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, id) // z0's soft delete
	_, err := m.Verify(ctx, acc)
	refused(t, err, "a soft-deleted user")
	// a record names its user by a foreign key, NO ACTION: an erase takes the rows that name it first (core's retention erases them in its
	// windows, a token's no longer than its user's), and a session record only once it has ended (session_kept)
	for _, q := range []string{`DELETE FROM token WHERE actor_id = $1`, `DELETE FROM password WHERE user_id = $1`, `DELETE FROM otp WHERE user_id = $1`,
		`UPDATE sessions SET deleted_at = now() WHERE user_id = $1 AND deleted_at IS NULL`, `DELETE FROM sessions WHERE user_id = $1`, `DELETE FROM api_keys WHERE actor_id = $1`} {
		if _, err := pool.Exec(ctx, q, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	_, err = m.Verify(ctx, key)
	refused(t, err, "a key of a hard-deleted user")
}

// revokeAllOf takes access, refresh AND keys of one user; revokeOthers spares the caller's family and the keys.
func TestRevokeAllAndOthers(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, a1 := loginAs(t, m, "ann@example.com")
	a2 := login(t, m, "ann@example.com")
	_, b1 := loginAs(t, m, "bob@example.com")
	key := mintDirect(t, m, str(a1, "access_token"))
	var uid, fam string
	_ = pool.QueryRow(ctx, `SELECT t.actor_id::text, t.family FROM token t WHERE digest = $1`, z0.DigestOf(str(a1, "access_token"))).Scan(&uid, &fam)
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := revokeOthers(ctx, tx, uid, fam, m.idle(ctx)); return e }); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		tok  string
		live bool
	}{"caller access": {str(a1, "access_token"), true}, "key": {key, true}, "other session": {str(a2, "access_token"), false}, "bob": {str(b1, "access_token"), true}} {
		if _, err := m.Verify(ctx, c.tok); (err == nil) != c.live {
			t.Errorf("revokeOthers, %s: %v", name, err)
		}
	}
	if code, _, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(a2, "refresh_token")); code != 400 {
		t.Errorf("the other session still refreshes")
	}
	if code, _, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(a1, "refresh_token")); code != 200 {
		t.Errorf("the caller's session does not refresh: %d", code)
	}
	resetOf(t, m, uid)
	for name, tok := range map[string]string{"access": str(a1, "access_token"), "key": key} {
		_, err := m.Verify(ctx, tok)
		refused(t, err, name+" after revokeAllOf")
	}
	if n := count(t, pool, `SELECT count(*) FROM token WHERE actor_id = $1 AND deleted_at IS NULL`, uid); n != 0 {
		t.Errorf("%d live rows of the user", n)
	}
	if _, err := m.Verify(ctx, str(b1, "access_token")); err != nil {
		t.Errorf("bob: %v", err)
	}
}

// /revoke: 200 for a token that is none (400 for an empty one); a key is deleted (soft) and stays so; a form is required; the body is capped.
func TestRevokeRoute(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, tk := loginAs(t, m, "ann@example.com")
	key := mintDirect(t, m, str(tk, "access_token"))
	if code, body, _ := formPost(m, "/auth/revoke", "token", ""); code != 400 || str(body, "error") != "invalid_request" {
		t.Errorf("an empty token: %d %v", code, body)
	}
	for _, junk := range []string{"nonsense", "z0at_" + strings.Repeat("A", 43), "z0k_" + strings.Repeat("B", 43), str(tk, "access_token")[:10]} {
		if code, body, _ := formPost(m, "/auth/revoke", "token", junk); code != 200 || len(body) != 0 {
			t.Errorf("revoke %q: %d %v", junk, code, body)
		}
	}
	if _, err := m.Verify(ctx, str(tk, "access_token")); err != nil { // the last junk is the start of the access token, not the token
		t.Errorf("the junk loop revoked the family: %v", err)
	}
	if code, _, _ := formPost(m, "/auth/revoke", "token", key); code != 200 {
		t.Fatal(code)
	}
	_, err := m.Verify(ctx, key)
	refused(t, err, "a revoked key")
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE deleted_at IS NOT NULL AND version = 2 AND deleted_by IS NULL`); n != 1 { // the module's delete: it has no actor
		t.Errorf("the key was not soft-deleted like z0 does it: %d", n)
	}
	for name, h := range map[string]string{"json": "application/json", "none": ""} {
		req := httptest.NewRequest("POST", "/auth/revoke", strings.NewReader(`{"token":"x"}`))
		if h != "" {
			req.Header.Set("Content-Type", h)
		}
		w := httptest.NewRecorder()
		publicApp(m).ServeHTTP(w, req)
		if w.Code != 400 {
			t.Errorf("%s body: %d", name, w.Code)
		}
	}
	req := httptest.NewRequest("POST", "/auth/revoke", io.LimitReader(strings.NewReader("token="+strings.Repeat("a", 1<<20)), 1<<20))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	publicApp(m).ServeHTTP(w, req)
	if w.Code != 400 {
		t.Errorf("a 1 MiB body: %d", w.Code)
	}
	// the limit is 16 KiB: a body of exactly that size is read, one byte more is refused (the filler is a member the form does not name, which
	// is ignored: a token member this long is refused by its own bound)
	for n, want := range map[int]int{16 << 10: 200, 16<<10 + 1: 400} {
		req := httptest.NewRequest("POST", "/auth/revoke", strings.NewReader("token=x&pad="+strings.Repeat("a", n-len("token=x&pad="))))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		publicApp(m).ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("a form body of %d bytes: %d, want %d", n, w.Code, want)
		}
	}
	// the token endpoint refuses the wrong grant, a duplicate parameter and the query string
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "password", "refresh_token", "x"); code != 400 || body["error"] != "unsupported_grant_type" {
		t.Errorf("%d %v", code, body)
	}
	if code, body, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", "a", "refresh_token", "b"); code != 400 || body["error"] != "invalid_request" {
		t.Errorf("%d %v", code, body)
	}
	q := httptest.NewRequest("POST", "/auth/token?grant_type=refresh_token&refresh_token="+str(tk, "refresh_token"), nil)
	q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	publicApp(m).ServeHTTP(w, q)
	if w.Code != 400 {
		t.Errorf("a refresh token in the query: %d", w.Code)
	}
}

// Prune ends (soft-deletes) the expired tokens and deletes the expired keys, and nothing alive; an ended token, revoked or expired, stays in the
// table until core's retention erases it: no prune removes a row.
func TestPruneTokens(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, live := loginAs(t, m, "ann@example.com")
	_, dead := loginAs(t, m, "bob@example.com")
	_, revoked := loginAs(t, m, "cy@example.com")
	formPost(m, "/auth/revoke", "token", str(revoked, "access_token"))
	_, _ = pool.Exec(ctx, `UPDATE token SET expires_at = now() - interval '1 second' WHERE actor_id = (SELECT id FROM users WHERE email = 'bob@example.com')`)
	liveKey := mintDirect(t, m, str(live, "access_token"))
	oldKey := mintDirect(t, m, str(live, "access_token"))
	_, _ = pool.Exec(ctx, `UPDATE api_keys SET expires_at = now() - interval '1 day' WHERE digest = $1`, z0.DigestOf(oldKey))
	// many expired rows not ended yet: one statement ends them
	_, err := pool.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
		SELECT encode(sha256(g::text::bytea), 'hex'), 'access', gen_random_uuid()::text, (SELECT id FROM users LIMIT 1), '', '', now(), '', now()
		FROM generate_series(1, 2500) g`)
	if err != nil {
		t.Fatal(err)
	}
	n, err := m.Prune(appCtx(m))     // the expired key is the module's delete through the engine: the context of an app
	if err != nil || n != 1+2500+1 { // the record of the expired family (its delete ends its tokens), the expired rows, and the expired key
		t.Errorf("pruned %d, %v", n, err)
	}
	if _, err := m.Verify(ctx, str(live, "access_token")); err != nil {
		t.Errorf("a live token was pruned: %v", err)
	}
	if _, err := m.Verify(ctx, liveKey); err != nil {
		t.Errorf("a live key was pruned: %v", err)
	}
	if code, _, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(live, "refresh_token")); code != 200 {
		t.Errorf("a live refresh token was pruned: %d", code)
	}
	if code, _, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(dead, "refresh_token")); code != 400 {
		t.Errorf("a pruned token refreshed")
	}
	// an expired key is deleted the way a z0 delete does it (deleted_at, deleted_by, a new version), not removed
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE deleted_at IS NULL`); n != 1 {
		t.Errorf("%d live keys left", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM api_keys WHERE deleted_at IS NOT NULL AND deleted_by IS NULL AND version = 2`); n != 1 {
		t.Errorf("the expired key is not soft-deleted at a new version")
	}
	if _, err := m.Verify(ctx, oldKey); err == nil {
		t.Errorf("an expired and pruned key verifies")
	}
	if n, err := m.Prune(ctx); err != nil || n != 0 {
		t.Errorf("a second prune: %d %v", n, err)
	}
	if _, err := m.Verify(ctx, str(revoked, "access_token")); err == nil {
		t.Errorf("a revoked token verifies")
	}
	// an ended row is kept, soft-deleted, until core's retention erases it (erase_after@token): the expired rows, bob's family, the revoked family
	// and the refresh token of the live family that the check above used
	if n := count(t, pool, `SELECT count(*) FROM token WHERE deleted_at IS NOT NULL`); n != 2500+2+2+1 {
		t.Errorf("%d ended rows kept, want %d", n, 2500+2+2+1)
	}
}

// The digest and the token never reach a log or an answer other than the one that makes them.
// It swaps slog.Default, so it stays serial (see logs in otp_test.go).
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestNoSecretInLogsOrOutput(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	_, tk := loginAs(t, m, "ann@example.com")
	acc, ref := str(tk, "access_token"), str(tk, "refresh_token")
	key := mintDirect(t, m, acc)
	var outputs []string
	for _, c := range [][]string{{"/auth/token", "grant_type", "refresh_token", "refresh_token", ref}, {"/auth/token", "grant_type", "refresh_token", "refresh_token", ref},
		{"/auth/token", "grant_type", "nope", "refresh_token", ref}, {"/auth/revoke", "token", key}, {"/auth/revoke", "token", ref}} {
		_, body, hdr := formPost(m, c[0], c[1:]...)
		b, _ := json.Marshal(body)
		outputs = append(outputs, string(b), hdr.Get("Location"))
	}
	pool2 := newDB(t, nil) // a failing path: a stopped pool logs the error of the pool, never the token
	m2 := tokModule(t, pool2)
	_, tk2 := loginAs(t, m2, "x@example.com")
	pool2.Close()
	_, err := m2.Verify(context.Background(), str(tk2, "access_token"))
	outputs = append(outputs, err.Error())
	formPost(m2, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk2, "refresh_token"))
	all := logs.String() + strings.Join(outputs[1:], "\n")
	for name, tok := range map[string]string{"access": acc, "refresh": ref, "key": key, "access2": str(tk2, "access_token"), "refresh2": str(tk2, "refresh_token")} {
		for _, form := range []string{tok, tok[5:], z0.DigestOf(tok)} {
			if strings.Contains(all, form) {
				t.Errorf("the %s token (or its digest) is in a log or an output", name)
			}
		}
	}
}

// An expired access token, an expired key and a key with an expiry in the past are refused; a key with a future expiry and one with none work.
func TestExpiry(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	ctx := context.Background()
	_, tk := loginAs(t, m, "ann@example.com")
	acc := str(tk, "access_token")
	k1, k2 := mintDirect(t, m, acc), mintDirect(t, m, acc)
	_, _ = pool.Exec(ctx, `UPDATE api_keys SET expires_at = now() + interval '1 day' WHERE digest = $1`, z0.DigestOf(k1))
	if _, err := m.Verify(ctx, k1); err != nil {
		t.Errorf("a key that expires tomorrow: %v", err)
	}
	if _, err := m.Verify(ctx, k2); err != nil {
		t.Errorf("a key that never expires: %v", err)
	}
	_, _ = pool.Exec(ctx, `UPDATE api_keys SET expires_at = now() - interval '1 second' WHERE digest = $1`, z0.DigestOf(k1))
	_, err := m.Verify(ctx, k1)
	refused(t, err, "an expired key")
	_, _ = pool.Exec(ctx, `UPDATE token SET expires_at = now() - interval '1 second' WHERE kind = 'access'`)
	_, err = m.Verify(ctx, acc)
	refused(t, err, "an expired access token")
}

// A used refresh token presented after its own expiry revokes nothing: the family has nothing of it left to protect.
func TestReuseOfAnExpiredTokenRevokesNothing(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := tokModule(t, pool)
	_, tk := loginAs(t, m, "ann@example.com")
	_, tk2, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk, "refresh_token"))
	_, _ = pool.Exec(context.Background(), `UPDATE token SET used_at = now() - interval '1 hour', expires_at = now() - interval '1 second' WHERE used_at IS NOT NULL`)
	if code, _, _ := formPost(m, "/auth/token", "grant_type", "refresh_token", "refresh_token", str(tk, "refresh_token")); code != 400 {
		t.Fatalf("%d", code)
	}
	if _, err := m.Verify(context.Background(), str(tk2, "access_token")); err != nil {
		t.Errorf("an expired used token revoked the family: %v", err)
	}
}

// A refresh gives a client's family what the parent had and no more, though the module's list has grown and the client may have more; it never gives an audience
// the parent did not have. A person's own login is the whole of the module's list, and is brought up to it.
func TestRefreshNeverWidensAClient(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithScopes("notes:read", "notes:write"))
	m.grantsBy(&asker{kinds: map[z0.Kind]bool{z0.KindPerson: true}})
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.scopes = "notes:read notes:write memos:read offline_access" })
	tk := issued(t, m, c, "ann@example.com", "scope", "notes:read offline_access")
	_, login := loginAs(t, m, "bob@example.com")
	m.opt.scopes = append(m.opt.scopes, "memos:read")
	st, tk2, _ := formPost(m, "/token", "grant_type", "refresh_token", "refresh_token", str(tk, "refresh_token"), "client_id", c.id)
	if st != 200 || tk2["scope"] != "notes:read offline_access" {
		t.Errorf("a client's refresh: %d %v, want the scopes it was consented", st, tk2)
	}
	if p, err := m.Verify(context.Background(), str(tk2, "access_token")); err != nil || strings.Join(p.Scopes, " ") != "notes:read offline_access" || !p.CheckScopes {
		t.Errorf("the client's token: %+v %v", p, err)
	}
	if st, body, _ := formPost(m, "/token", "grant_type", "refresh_token", "refresh_token", str(login, "refresh_token"), "resource", "https://other.example.com"); st != 400 || body["error"] != "invalid_target" {
		t.Errorf("an audience the parent never had: %d %v", st, body)
	}
	if st, login, _ = formPost(m, "/token", "grant_type", "refresh_token", "refresh_token", str(login, "refresh_token")); st != 200 || login["scope"] != "notes:read notes:write memos:read" {
		t.Errorf("a person's refresh: %d %v, want the whole list", st, login)
	}
	if p, err := m.Verify(context.Background(), str(login, "access_token")); err != nil || p.CheckScopes {
		t.Errorf("a person's login: %+v %v, want it unchecked", p, err)
	}
}
