// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

func kek(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

// provider starts the module with the provider on, over pool, with a key encryption key of its own unless opts bring one.
func provider(t *testing.T, pool *pgxpool.Pool, issuer string, opts ...Option) *Module {
	t.Helper()
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: issuer}, append([]Option{WithKeyEncryptionKey(kek(t))}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	t.Cleanup(func() { closeServed(m) }) // before m.Close and the pool's cleanup
	allowIssues(m)
	return m
}

func get(m *Module, path string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, req) // as deployed: the module's own writes go through the engine, which needs the app's context
	return w
}

func keysWhere(t *testing.T, pool *pgxpool.Pool, where string) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM signing_keys WHERE `+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestProviderRefusesToStartWithoutAKeyEncryptionKey(t *testing.T) {
	pool := newDB(t, nil)
	for name, opts := range map[string][]Option{"none": nil, "short": {WithKeyEncryptionKey(make([]byte, 16))}} {
		if _, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, opts...); err == nil || !strings.Contains(err.Error(), "WithKeyEncryptionKey") {
			t.Errorf("%s: started, or the wrong error: %v", name, err)
		}
	}
	if n := keysWhere(t, pool, "true"); n != 0 {
		t.Errorf("a refused start left %d keys", n)
	}
	// without an issuer there is no provider: no key is made, and the module starts as before
	m := newModule(t, pool, nil)
	if n := keysWhere(t, pool, "true"); n != 0 || len(m.PublicPaths()) != 9 {
		t.Errorf("provider off: %d keys, %d paths", n, len(m.PublicPaths()))
	}
}

func TestIssuerIsCheckedAtStart(t *testing.T) {
	for issuer, ok := range map[string]bool{
		"https://id.example.com": true, "https://example.com/auth": true, "http://localhost:8080": true, "http://127.0.0.1": true,
		"http://id.example.com": false, "https://id.example.com/": false, "https://id.example.com?x=1": false, "https://id.example.com/#f": false,
		"https://": false, "id.example.com": false, "ftp://id.example.com": false, "https://u@id.example.com": false, "https://id.example.com/a//b": false,
		"https://id.example.com/{x}": false, "https://id.example.com/%2e": false, "https://id.example.com/a?": false,
	} {
		if err := checkIssuer(issuer); (err == nil) != ok {
			t.Errorf("%q: %v", issuer, err)
		}
	}
}

func TestTwentyReplicasStartingTogetherMakeOneActiveKey(t *testing.T) {
	pool := newDB(t, nil)
	k := kek(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(k))
			if err == nil {
				m.Close()
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if n := keysWhere(t, pool, "status = 'active' AND alg = 'RS256'"); n != 1 {
		t.Fatalf("%d active keys", n)
	}
	if n := keysWhere(t, pool, "true"); n != 1 {
		t.Errorf("%d rows", n)
	}
}

// PostgreSQL reports a deadlock only after deadlock_timeout (1 s by default), so replicas that start together and deadlock on the unique index
// of the first key spend one second for each victim try: the start-up write is retried for several of them, as the owner's rule says (40001 and
// 40P01). Two tries that each end in a deadlock after 1.1 s do not fail the start (a budget of 2 s did, TestTwentyReplicas... under load).
func TestFirstKeyStartSurvivesSlowDeadlocks(t *testing.T) {
	pool := newDB(t, nil)
	ctx := context.Background()
	for _, q := range []string{
		`CREATE SEQUENCE slow_deadlocks`,
		`CREATE FUNCTION slow_deadlock() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_deadlocks') <= 2 THEN PERFORM pg_sleep(1.1); RAISE EXCEPTION 'deadlock detected' USING ERRCODE = '40P01'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_deadlock BEFORE INSERT ON signing_keys FOR EACH ROW EXECUTE FUNCTION slow_deadlock()`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(kek(t)))
	if err != nil {
		t.Fatalf("the start after two deadlocks of 1.1 s each: %v", err)
	}
	m.Close()
	if n := keysWhere(t, pool, "status = 'active' AND alg = 'RS256'"); n != 1 {
		t.Errorf("%d active keys", n)
	}
	var tries int64
	if err := pool.QueryRow(ctx, `SELECT last_value FROM slow_deadlocks`).Scan(&tries); err != nil || tries != 3 {
		t.Errorf("the insert was tried %d times (%v), want 3: two deadlocks and the one that wrote", tries, err)
	}
}

func TestThePrivateKeyIsSealedAndBoundToItsKidAndKey(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com")
	var kid, alg, sealed, jwk string
	if err := pool.QueryRow(context.Background(), `SELECT kid, alg, private_enc, public_jwk::text FROM signing_keys`).Scan(&kid, &alg, &sealed, &jwk); err != nil {
		t.Fatal(err)
	}
	der, err := m.open(kid, alg, sealed)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(sealed)
	if bytes.Contains(raw, der[:32]) || strings.Contains(sealed, base64.StdEncoding.EncodeToString(der[:24])) {
		t.Error("the private key is in the row in the clear")
	}
	if _, err := jose.ParsePrivate(der, alg, kid); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func() error{
		"another kid": func() error { _, err := m.open("other", alg, sealed); return err },
		"another alg": func() error { _, err := m.open(kid, "ES256", sealed); return err },
		"tampered": func() error {
			b := []byte(raw)
			b[len(b)-1] ^= 1
			_, err := m.open(kid, alg, base64.StdEncoding.EncodeToString(b))
			return err
		},
		"truncated":   func() error { _, err := m.open(kid, alg, sealed[:20]); return err },
		"another key": func() error { o := &Module{opt: options{kek: kek(t)}}; _, err := o.open(kid, alg, sealed); return err },
		"not sealed":  func() error { _, err := m.open(kid, alg, "AAAA"); return err },
		"wrong format": func() error {
			b := []byte(raw)
			b[0] = 2
			_, err := m.open(kid, alg, base64.StdEncoding.EncodeToString(b))
			return err
		},
	} {
		if f() == nil {
			t.Errorf("%s: the sealed key opened", name)
		}
	}
	// a nonce for each row: two seals of one plaintext differ
	a, _ := m.seal(kid, alg, der)
	b, _ := m.seal(kid, alg, der)
	if a == b {
		t.Error("the nonce repeats")
	}
	// the row cannot be edited into another kid, and never goes back
	for _, sql := range []string{`UPDATE signing_keys SET kid = 'x'`, `UPDATE signing_keys SET private_enc = 'x', kid = 'y'`, `UPDATE signing_keys SET private_enc = 'x', public_jwk = '{}'`, `UPDATE signing_keys SET status = 'next'`, `UPDATE signing_keys SET status = 'retired'`} {
		if _, err := pool.Exec(context.Background(), sql); err == nil {
			t.Errorf("%s was accepted", sql)
		}
	}
}

func TestTheJWKSListsPublicKeysOnlyAndIsCacheable(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithSigningAlgorithms("RS256", "ES256"), WithJWKSMaxAge(0), WithRetiredKeyWindow(time.Hour))
	w := get(m, "/.well-known/jwks.json")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=0" || w.Header().Get("ETag") == "" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	etag := w.Header().Get("ETag")
	if w2 := get(m, "/.well-known/jwks.json", "If-None-Match", etag); w2.Code != 304 {
		t.Errorf("If-None-Match: %d", w2.Code)
	}
	noPrivate := func(label string) {
		t.Helper()
		var d struct{ Keys []map[string]any }
		body := get(m, "/.well-known/jwks.json").Body.Bytes()
		if err := json.Unmarshal(body, &d); err != nil || len(d.Keys) == 0 {
			t.Fatalf("%s: %s %v", label, body, err)
		}
		for _, k := range d.Keys {
			for _, member := range []string{"d", "p", "q", "dp", "dq", "qi", "k", "oth"} {
				if _, ok := k[member]; ok {
					t.Errorf("%s: private member %s", label, member)
				}
			}
		}
		if _, err := jose.ParseJWKS(body); err != nil {
			t.Errorf("%s: the document is not a JWKS a verifier reads: %v", label, err)
		}
	}
	noPrivate("start")
	for _, alg := range []string{"RS256", "ES256"} {
		if _, err := m.AddNextKey(appCtx(m), alg); err != nil {
			t.Fatal(err)
		}
		noPrivate("next " + alg)
		if _, err := m.Rotate(appCtx(m), alg); err != nil {
			t.Fatal(err)
		}
		noPrivate("rotated " + alg)
	}
	if n := keysWhere(t, pool, "status = 'retired'"); n != 2 {
		t.Errorf("%d retired", n)
	}
}

func TestANextKeyIsPublishedBeforeItSignsAndOnlyOneAtATime(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com") // the default 10 minutes
	ctx := appCtx(m)                                 // the module's own write of a key needs the app's context
	if _, err := m.Rotate(ctx, "RS256"); !errors.Is(err, ErrNoNextKey) {
		t.Fatalf("no next key: %v", err)
	}
	next, err := m.AddNextKey(ctx, "RS256")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddNextKey(ctx, "RS256"); !errors.Is(err, ErrNextKeyExists) {
		t.Errorf("a second next key: %v", err)
	}
	if _, err := m.AddNextKey(ctx, "ES256"); err == nil {
		t.Error("a key of an algorithm the module does not sign with")
	}
	if !strings.Contains(get(m, "/.well-known/jwks.json").Body.String(), next) {
		t.Error("the next key is not in the JWKS")
	}
	if _, err := m.Rotate(ctx, "RS256"); !errors.Is(err, ErrKeyNotPublished) {
		t.Errorf("rotating before the key was published long enough: %v", err)
	}
	tok, err := m.Sign(ctx, []byte(`{"sub":"u"}`), "at+jwt")
	if err != nil || strings.Contains(tok, next) {
		t.Fatal("a next key signed", err)
	}
	if n := keysWhere(t, pool, "status = 'active'"); n != 1 {
		t.Errorf("%d active", n)
	}
}

func TestARotationUnderASigningLoopNeverSignsWithAKeyThatWasNotPublished(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithJWKSMaxAge(150*time.Millisecond), WithRetiredKeyWindow(time.Hour))
	ctx := appCtx(m)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	published := map[string]bool{} // every kid a JWKS fetched before the signing listed
	type signed struct{ tok string }
	var tokens []signed
	var failure error
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				keys, err := m.Keys(ctx)
				if err != nil {
					mu.Lock()
					failure = err
					mu.Unlock()
					return
				}
				mu.Lock()
				for _, k := range keys {
					published[k.KID] = true
				}
				mu.Unlock()
				tok, err := m.Sign(ctx, []byte(`{"sub":"u"}`), "at+jwt")
				mu.Lock()
				if err != nil {
					failure = err
				} else {
					tokens = append(tokens, signed{tok})
				}
				mu.Unlock()
			}
		}()
	}
	for range 3 {
		if _, err := m.AddNextKey(ctx, "RS256"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if _, err := m.Rotate(ctx, "RS256"); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if failure != nil {
		t.Fatal(failure)
	}
	keys, _ := m.Keys(ctx)
	set, err := jose.NewSet(keys...)
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, s := range tokens {
		h, _, err := set.Verify(s.tok, "RS256")
		if err != nil {
			t.Fatalf("a token the JWKS cannot verify: %v", err)
		}
		var hdr struct{ KID string }
		_ = json.Unmarshal(h, &hdr)
		used[hdr.KID] = true
	}
	if len(used) < 2 {
		t.Fatalf("the loop signed with %d keys: the rotation was not exercised", len(used))
	}
	for kid := range used {
		if !published[kid] {
			t.Errorf("signed with %s, never seen in a JWKS before", kid)
		}
	}
}

func TestARetiredKeyLeavesTheJWKSOnlyAfterItsWindow(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithJWKSMaxAge(0), WithRetiredKeyWindow(1200*time.Millisecond))
	ctx := appCtx(m)
	var old string
	_ = pool.QueryRow(ctx, `SELECT kid FROM signing_keys WHERE status = 'active'`).Scan(&old)
	tok, _ := m.Sign(ctx, []byte(`{}`), "at+jwt")
	if _, err := m.AddNextKey(ctx, "RS256"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rotate(ctx, "RS256"); err != nil {
		t.Fatal(err)
	}
	in := func() bool { return strings.Contains(get(m, "/.well-known/jwks.json").Body.String(), old) }
	keys, _ := m.Keys(ctx)
	if set, _ := jose.NewSet(keys...); !in() {
		t.Fatal("the retired key left at once")
	} else if _, _, err := set.Verify(tok, "RS256"); err != nil {
		t.Errorf("what the retired key signed no longer verifies in its window: %v", err)
	}
	for end := time.Now().Add(5 * time.Second); in() && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	if in() {
		t.Error("the retired key is still listed after its window")
	}
	if n := keysWhere(t, pool, "status = 'retired'"); n != 1 {
		t.Errorf("the row is kept for the record: %d", n)
	}
}

func TestSignWithoutAnActiveKeyRefuses(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com")
	if _, err := pool.Exec(context.Background(), `UPDATE signing_keys SET status = 'retired', retire_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Sign(context.Background(), []byte(`{}`), "at+jwt"); !errors.Is(err, ErrNoSigningKey) {
		t.Errorf("%v", err)
	}
	off := newModule(t, pool, nil)
	if _, err := off.Sign(context.Background(), []byte(`{}`), "at+jwt"); err == nil {
		t.Error("a module without the provider signed")
	}
}

func TestTheSigningKeyResourceAcceptsNoWriteFromTheAPI(t *testing.T) {
	h := SigningKey{}.Hook()
	for _, op := range []z0.Op{z0.OpCreate, z0.OpUpdate, z0.OpPatch, z0.OpDelete, z0.OpRestore} {
		if h(context.Background(), z0.Request{Op: op}, map[string]any{}) == nil {
			t.Errorf("%v accepted", op)
		}
	}
}

func TestAddUserMakesAVerifiedUserWhoLogsIn(t *testing.T) {
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx := context.Background()
	a, err := AddUser(ctx, pool, "Boss@Example.com", goodPassword)
	if err != nil || a.ID == "" {
		t.Fatalf("%v", err)
	}
	if code, body, _ := post(m, "/auth/login", "203.0.113.9:1", cr("boss@example.com", goodPassword)); code != http.StatusOK {
		t.Fatalf("the first user cannot log in: %d %s", code, body)
	}
	for name, f := range map[string]func() error{
		"taken":    func() error { _, err := AddUser(ctx, pool, "boss@example.com", goodPassword); return err },
		"short":    func() error { _, err := AddUser(ctx, pool, "b@example.com", "short"); return err },
		"long":     func() error { _, err := AddUser(ctx, pool, "b@example.com", strings.Repeat("a", 1025)); return err },
		"bad mail": func() error { _, err := AddUser(ctx, pool, "not-an-address", goodPassword); return err },
	} {
		want := map[string]error{"taken": ErrEmailTaken, "short": ErrInvalidPassword, "long": ErrInvalidPassword, "bad mail": ErrInvalidEmail}[name]
		if err := f(); !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestProviderRefusesToStartOnADatabaseWithoutTheKeyTable(t *testing.T) {
	pool := newDB(t, nil)
	if _, err := pool.Exec(context.Background(), `ALTER TABLE signing_keys DROP CONSTRAINT signing_keys_one_live`); err != nil {
		t.Fatal(err)
	}
	_, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(kek(t)))
	if err == nil || !strings.Contains(err.Error(), "20261203000004_identity_signing_keys_index.sql") {
		t.Errorf("%v", err)
	}
	if m := newModule(t, pool, nil); len(m.Resources()) != 3 {
		t.Error("a module without the provider lists the key resource")
	}
}

// The publication wait lives only in the trigger of 20261216000000: a database whose trigger function is still the one of 20261212000000
// (every file up to 20261215000000 applied) is refused at start, or a next key would sign at once.
func TestTheStartRefusesADatabaseWithoutTheNotBeforeTrigger(t *testing.T) {
	pool := newDB(t, nil)
	old, err := fs.ReadFile(Migrations(), "20261212000000_identity_signing_key_fixed.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), string(old)); err != nil {
		t.Fatal(err)
	}
	_, err = New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(kek(t)))
	if err == nil || !strings.Contains(err.Error(), "20261218000004_identity_mfa_challenge.sql") {
		t.Errorf("%v", err)
	}
}

func TestAWrongKeyEncryptionKeyRefusesTheStartAndWritesNoKey(t *testing.T) {
	pool := newDB(t, nil)
	right := kek(t)
	first := provider(t, pool, "https://id.example.com", WithKeyEncryptionKey(right))
	if _, err := first.AddNextKey(appCtx(first), "RS256"); err != nil {
		t.Fatal(err)
	}
	before := keysWhere(t, pool, "true")
	_, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(kek(t)))
	if err == nil || !strings.Contains(err.Error(), "does not open signing key") {
		t.Fatalf("a module with another key encryption key started: %v", err)
	}
	if n := keysWhere(t, pool, "true"); n != before {
		t.Errorf("%d rows, were %d", n, before)
	}
	// a refused start makes no key of a second algorithm either, and the right key still starts the module
	if _, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(kek(t)), WithSigningAlgorithms("RS256", "ES256")); err == nil {
		t.Fatal("started with another key")
	}
	if n := keysWhere(t, pool, "alg = 'ES256'"); n != 0 {
		t.Errorf("a refused start made %d ES256 keys", n)
	}
	// the right key still starts the app, after the refused starts, and nothing it made is sealed under another key
	again, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(right))
	if err != nil {
		t.Fatalf("the right key cannot start the module after a refused start: %v", err)
	}
	again.Close()
	// the module that holds the right key still signs
	if _, err := first.Sign(context.Background(), []byte(`{}`), "at+jwt"); err != nil {
		t.Error(err)
	}
}
