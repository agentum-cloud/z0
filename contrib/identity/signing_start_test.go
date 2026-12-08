// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The first signing key is the start of the app's: the module's WithStart makes it through the engine as the module, in two transactions (a create
// of the next key, then the move rotate), after the app checked the rows of the module, on every start.

// firstKeys gives m the first key of each algorithm without an app, as the start of an app does: the rig of the tests that sign with no app (a raw
// insert of an active key). A key that exists is left alone.
func firstKeys(t *testing.T, m *Module) {
	t.Helper()
	if !m.provider() {
		return
	}
	ctx := context.Background()
	for _, alg := range m.algs() {
		var has bool
		if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM signing_keys WHERE alg = $1 AND status = 'active' AND deleted_at IS NULL)`, alg).Scan(&has); err != nil {
			t.Fatal(err)
		}
		if has {
			continue
		}
		row, err := m.newRow(alg, "active")
		if err != nil {
			t.Fatal(err)
		}
		exec(t, m.pool, `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, $3::jsonb, $4, 'active', now())`, row.kid, row.alg, row.jwk, row.sealed)
	}
}

// startApp is m in an app over its pool that is not stored: the start of the app, as a replica makes it.
func startApp(m *Module, opts ...z0.Option) (*z0.App, error) {
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	return z0.New(m.Resources(), append(m.Options(), append(opts, z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)...)
}

// keyHeard is a handler of signing_key that selects every write: an outbox row is made for each.
func keyHeard() z0.Option {
	return z0.WithHandler(z0.Handler{Name: "keys", Resources: []string{"signing_key"},
		Func:  func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(context.Context, z0.Request) []string { return []string{"heard"} }})
}

// rowsInForce puts the rows of the app (grantSeed: the module's rows of the grants and of the keys) in force over pool and makes no key: the
// state of a database whose first start was another app's, before replicas start together.
func rowsInForce(t *testing.T, pool *pgxpool.Pool, k []byte) {
	t.Helper()
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(k), WithoutFirstKey())
	if err != nil {
		t.Fatal(err)
	}
	app, err := startApp(m, z0.WithSeed([]byte(grantSeed)))
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	m.Close()
	if n := keysWhere(t, pool, "true"); n != 0 {
		t.Fatalf("the start without the first key made %d keys", n)
	}
}

// New makes no key, the start of the app makes the first one: through the engine, active at once (the default wait of the JWKS max-age is not
// waited for a key nobody was told of), with the outbox rows of its create and of its rotate, the module as who wrote.
func TestTheStartMakesTheFirstKeyThroughTheEngine(t *testing.T) {
	pool := newDB(t, nil)
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(kek(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	t.Cleanup(func() { closeServed(m) })
	if n := keysWhere(t, pool, "true"); n != 0 {
		t.Fatalf("New made %d keys: the start of the app makes the first one", n)
	}
	servedWith(m, z0.WithSeed([]byte(grantSeed)), keyHeard())
	if n := keysWhere(t, pool, "status = 'active' AND alg = 'RS256'"); n != 1 {
		t.Fatalf("%d active keys after the start", n)
	}
	if n := keysWhere(t, pool, "true"); n != 1 {
		t.Errorf("%d rows after the start", n)
	}
	rows := func(where string) (n int) {
		t.Helper()
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM z0_outbox WHERE resource = 'signing_key' AND handler = 'keys' AND internal_by = 'z0_identity' AND coalesce(actor, '') = '' AND `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := rows(`op = 'create'`); n != 1 {
		t.Errorf("%d outbox rows of the create of the first key, want 1", n)
	}
	if n := rows(`op = 'patch' AND action = 'rotate'`); n != 1 {
		t.Errorf("%d outbox rows of the rotate of the first key, want 1", n)
	}
	if n := keysWhere(t, pool, "version = 2 AND not_before <= now()"); n != 1 {
		t.Errorf("the first key is not the create and the move of the engine")
	}
	if _, err := m.Sign(context.Background(), []byte(`{}`), "at+jwt"); err != nil {
		t.Errorf("the module cannot sign after its start: %v", err)
	}
}

// A restart under rows that deny the module (an active key exists, as after a first start): the start is refused, naming each row, and writes
// nothing: the rows are checked on every start, first.
func TestARestartUnderDenyAllRowsFailsNamingThem(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com") // the rig: an active key exists
	app, err := startApp(m, z0.WithSeed([]byte(`[`+grantEntry+`,`+keysEntry("")+`]`)), keyHeard())
	if app != nil {
		app.Close()
	}
	if err == nil {
		t.Fatal("a restart under rows that deny the module started")
	}
	for _, op := range []string{"create", "rotate", "retire", "patch"} {
		if !strings.Contains(err.Error(), "table of signing_key admits it to "+op) {
			t.Errorf("the refusal does not name %s: %v", op, err)
		}
	}
	if n := keysWhere(t, pool, "true"); n != 1 {
		t.Errorf("%d rows after a refused restart", n)
	}
}

// A restart with the rows and an active key changes nothing: the same key, its version, no write of the engine.
func TestARestartWithAnActiveKeyChangesNothing(t *testing.T) {
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com")
	var kid string
	if err := pool.QueryRow(context.Background(), `SELECT kid FROM signing_keys`).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	servedWith(m, z0.WithSeed([]byte(grantSeed)), keyHeard())
	var again string
	if err := pool.QueryRow(context.Background(), `SELECT kid FROM signing_keys`).Scan(&again); err != nil || again != kid || keysWhere(t, pool, "true") != 1 {
		t.Errorf("a restart with an active key changed the keys: %q then %q, %v", kid, again, err)
	}
	var written int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM z0_outbox WHERE resource = 'signing_key'`).Scan(&written); err != nil || written != 0 || keysWhere(t, pool, "version = 1") != 1 {
		t.Errorf("a restart wrote the key: %d outbox rows, %v", written, err)
	}
}

// Replicas that start together (the rows of the app in force already): all of them end running, one active key, no next key left over.
func TestReplicasStartingTogetherMakeOneActiveKeyThroughTheEngine(t *testing.T) {
	for name, n := range map[string]int{"two": 2, "twenty": 20} {
		t.Run(name, func(t *testing.T) {
			pool := newDB(t, nil)
			k := kek(t)
			rowsInForce(t, pool, k)
			var wg sync.WaitGroup
			errs := make(chan error, n)
			apps := make(chan *z0.App, n)
			for range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(k))
					if err == nil {
						t.Cleanup(m.Close)
						var app *z0.App
						if app, err = startApp(m); err == nil {
							apps <- app
						}
					}
					errs <- err
				}()
			}
			wg.Wait()
			close(errs)
			close(apps)
			for err := range errs {
				if err != nil {
					t.Error(err)
				}
			}
			for app := range apps {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "/.well-known/jwks.json", nil)
				r.Host = "localhost"
				app.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Errorf("a started replica answers %d to the JWKS", w.Code)
				}
				app.Close()
			}
			if got := keysWhere(t, pool, "status = 'active' AND alg = 'RS256'"); got != 1 {
				t.Fatalf("%d active keys", got)
			}
			if got := keysWhere(t, pool, "true"); got != 1 {
				t.Errorf("%d rows: a key was left over", got)
			}
		})
	}
}

// PostgreSQL reports a deadlock only after deadlock_timeout (1 s by default), so replicas that start together and deadlock on the unique index
// of the first key spend one second for each victim try: the create of the first key is retried for several of them, as the owner's rule says
// (40001 and 40P01). Two tries that each end in a deadlock after 1.1 s do not fail the start.
func TestFirstKeyStartSurvivesSlowDeadlocks(t *testing.T) {
	pool := newDB(t, nil)
	ctx := context.Background()
	k := kek(t)
	rowsInForce(t, pool, k)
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
	m, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(k))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := startApp(m)
	if err != nil {
		t.Fatalf("the start after two deadlocks of 1.1 s each: %v", err)
	}
	app.Close()
	if n := keysWhere(t, pool, "status = 'active' AND alg = 'RS256'"); n != 1 {
		t.Errorf("%d active keys", n)
	}
	var tries int64
	if err := pool.QueryRow(ctx, `SELECT last_value FROM slow_deadlocks`).Scan(&tries); err != nil || tries != 3 {
		t.Errorf("the insert was tried %d times (%v), want 3: two deadlocks and the one that wrote", tries, err)
	}
}

// A next key that a replica left (it stopped between the create and the rotate of the first key) is the key the move takes: the start makes no
// second one.
func TestTheStartRotatesTheNextKeyAReplicaLeft(t *testing.T) {
	pool := newDB(t, nil)
	k := kek(t)
	rowsInForce(t, pool, k)
	left, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(k), WithJWKSMaxAge(0), WithoutFirstKey())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(left.Close)
	t.Cleanup(func() { closeServed(left) })
	kid, err := left.AddNextKey(appCtx(left), "RS256") // the create of the first key, and nothing after it
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithKeyEncryptionKey(k), WithJWKSMaxAge(0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := startApp(m)
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	if n := keysWhere(t, pool, "status = 'active' AND kid = '"+kid+"'"); n != 1 {
		t.Errorf("the next key left was not rotated")
	}
	if n := keysWhere(t, pool, "true"); n != 1 {
		t.Errorf("%d rows: the start made another key", n)
	}
}
