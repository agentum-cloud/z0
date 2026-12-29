// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The first signing key is the start of the app's: the module's WithStart makes it through the engine as the module, in two transactions (a create
// of the next key, then the move rotate), after the app checked the rows of the module, on every start.

// firstKeys gives m the first key of each algorithm without an app, as the start of an app does: the rig of the tests that sign with no app (a raw
// insert of an active key, its private key sealed as core seals it under AppKEK). A key that exists is left alone.
func firstKeys(t *testing.T, m *Identity) {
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
		id := newUUID()
		sealed, err := SealAsCore("signing_key", "private_enc", id, row.private)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, m.pool, `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
			VALUES ($5, 1, now(), now(), $1, $2, $3::jsonb, $4, 'active', now())`, row.kid, row.alg, row.jwk, sealed, id)
	}
}

// startApp is m in an app over its pool that is not stored: the start of the app, as a replica makes it.
func startApp(m *Identity, opts ...z0.Option) (*z0.App, error) {
	return NewApp(m.Resources(), append([]z0.Option{m.Plugin()}, append(opts, z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, noTokens, "https://idp.example"))...)...)
}

// keyHeard is heard of signing_key.
func keyHeard() z0.Option { return heard("keys", "signing_key") }

// rowsInForce puts the rows of the app (grantSeed: the module's rows of the grants and of the keys) in force over pool and makes no key: the
// state of a database whose first start was another app's, before replicas start together.
func rowsInForce(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	verify := noTokens
	app, err := NewApp(m.Resources(), append(m.options(), platformtest.Fixture([]byte(sessionSeed)), platformtest.Fixture([]byte(grantSeed)), linkOpt(), z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...) // no start: no first key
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
	t.Parallel()
	pool := newDB(t, nil)
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, m.Close)
	AtEnd(t, func() { closeServed(m) })
	if n := keysWhere(t, pool, "true"); n != 0 {
		t.Fatalf("New made %d keys: the start of the app makes the first one", n)
	}
	servedWith(m, platformtest.Fixture([]byte(grantSeed)), keyHeard())
	if n := keysWhere(t, pool, "status = 'active' AND alg = 'RS256'"); n != 1 {
		t.Fatalf("%d active keys after the start", n)
	}
	if n := keysWhere(t, pool, "true"); n != 1 {
		t.Errorf("%d rows after the start", n)
	}
	rows := func(where string) (n int) {
		t.Helper()
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM z0_outbox WHERE resource = 'signing_key' AND handler = 'keys' AND internal_by = 'identity' AND coalesce(actor, '') = '' AND `+where).Scan(&n); err != nil {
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

// The database's clock gives the first key its not_before, never the host's: with the host's clock ahead of PostgreSQL's (the instant of a request
// is the host's), the first key of each algorithm is active when the start ends and the module signs. ES256 first: its key is drawn at once, so
// nothing between the instant of the Do and the insert hides the lead.
func TestTheFirstKeySignsAtOnceWithTheHostClockAhead(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a schema
	for name, lead := range map[string]string{"50 ms": "50 milliseconds", "5 s": "5 seconds"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := hostAhead(t, newDB(t, nil), lead)
			m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"},
				WithSigningAlgorithms("ES256", "RS256"))
			if err != nil {
				t.Fatal(err)
			}
			AtEnd(t, m.Close)
			AtEnd(t, func() { closeServed(m) })
			servedWith(m, platformtest.Fixture([]byte(grantSeed)))
			if n := keysWhere(t, pool, "status = 'active'"); n != 2 || keysWhere(t, pool, "true") != 2 {
				t.Fatalf("%d active keys of 2 after the start with the host %s ahead: a first key waits on the host's clock", n, lead)
			}
			if _, err := m.Sign(context.Background(), []byte(`{}`), "at+jwt"); err != nil {
				t.Errorf("the module cannot sign after its start: %v", err)
			}
		})
	}
}

// A rotate retires the active key for the retired window counted from the database's clock, the one the JWKS compares published_until with (893): with
// the host 5 minutes ahead of PostgreSQL, published_until is the window after the database's now(), not after the host's instant (5 minutes later).
func TestARetiredKeysEndIsTheDatabasesClock(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a schema
	pool := hostAhead(t, newDB(t, nil), "5 minutes")
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"},
		WithJWKSMaxAge(0), WithRetiredKeyWindow(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, m.Close)
	AtEnd(t, func() { closeServed(m) })
	servedWith(m, platformtest.Fixture([]byte(grantSeed)))
	if _, err := m.addNextKey(appCtx(m), "RS256"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.rotateKey(appCtx(m), "RS256"); err != nil {
		t.Fatal(err)
	}
	if n := keysWhere(t, pool, "status = 'retired' AND abs(extract(epoch FROM published_until - (now() + interval '1 hour'))) < 60"); n != 1 {
		t.Errorf("the retired key does not leave the JWKS an hour after the database's clock: %d", n)
	}
}

// The private key of the module's own create is drawn before its transaction: no draw runs while a transaction of the module holds a
// lock on signing_keys or signing_horizon (the start's reads under its advisory lock, AddNextKey's sight of the max-age), so a slow draw of an RSA
// key (up to a second, longer on a starved CPU) holds no transaction open past the idle-in-transaction bound. The start draws one key, AddNextKey
// one, and a restart that finds the key active draws none. A SIReadLock is not counted: a committed SERIALIZABLE transaction keeps its own for as
// long as one that began before its end is open anywhere on the server, another database included.
//
//testhygiene:serial drawKey is the process's
func TestTheModuleDrawsItsKeyBeforeTheTransaction(t *testing.T) {
	pool := newDB(t, nil)
	db := pool.Config().ConnConfig.Database
	var draws, inside atomic.Int64
	was := drawKey.Load()
	draw := func(p *pgxpool.Pool, alg string) (*jose.Private, error) {
		if p.Config().ConnConfig.Database == db {
			draws.Add(1)
			var held int
			if err := p.QueryRow(context.Background(), `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
				WHERE l.pid <> pg_backend_pid() AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
				AND c.relname IN ('signing_keys', 'signing_horizon') AND l.mode <> 'SIReadLock'`).Scan(&held); err != nil || held != 0 {
				inside.Add(1)
			}
		}
		if was != nil {
			return (*was)(p, alg)
		}
		return jose.Generate(alg)
	}
	drawKey.Store(&draw)
	t.Cleanup(func() { drawKey.Store(was) })
	start := func() *Identity {
		m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithJWKSMaxAge(0))
		if err != nil {
			t.Fatal(err)
		}
		AtEnd(t, m.Close)
		AtEnd(t, func() { closeServed(m) })
		servedWith(m, platformtest.Fixture([]byte(grantSeed)))
		return m
	}
	m := start()
	if _, err := m.addNextKey(appCtx(m), "RS256"); err != nil {
		t.Fatal(err)
	}
	start()
	if n, in := draws.Load(), inside.Load(); n != 2 || in != 0 {
		t.Errorf("%d draws (want 2: the start's and AddNextKey's; the restart's none), %d of them inside a transaction of the keys", n, in)
	}
}

// hostAhead is a pool on the database of pool whose clock lags PostgreSQL's by lead, as a database does whose host is behind the app's: its
// search_path reads now() and clock_timestamp() of the schema lag (pg_catalog's less lead) before pg_catalog's, and the trigger of the keys calls
// them by name.
func hostAhead(t *testing.T, pool *pgxpool.Pool, lead string) *pgxpool.Pool {
	t.Helper()
	exec(t, platformtest.Migrator(t, pool), `CREATE SCHEMA lag;
		CREATE FUNCTION lag.now() RETURNS timestamptz LANGUAGE sql STABLE AS $$ SELECT pg_catalog.now() - interval '`+lead+`' $$;
		CREATE FUNCTION lag.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS $$ SELECT pg_catalog.clock_timestamp() - interval '`+lead+`' $$`)
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] = `"$user", public, lag, pg_catalog`
	lagged, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	platformtest.Reconnect(t, pool, lagged)
	AtEnd(t, lagged.Close)
	return lagged
}

// A restart under rows that deny the module (an active key exists, as after a first start): the start is refused, naming each row, and writes
// nothing: the rows are checked on every start, first.
func TestARestartUnderDenyAllRowsFailsNamingThem(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com") // the rig: an active key exists
	app, err := startApp(m, platformtest.Fixture([]byte(RigSeed(nil, moduleSigns("")))), keyHeard())
	if app != nil {
		app.Close()
	}
	if err == nil {
		t.Fatal("a restart under rows that deny the module started")
	}
	for _, op := range []string{"create", "rotate", "retire"} {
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
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com")
	var kid string
	if err := pool.QueryRow(context.Background(), `SELECT kid FROM signing_keys`).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	servedWith(m, platformtest.Fixture([]byte(grantSeed)), keyHeard())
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
	t.Parallel()
	for name, n := range map[string]int{"two": 2, "twenty": 20} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := newDB(t, nil)
			rowsInForce(t, pool)
			var wg sync.WaitGroup
			errs := make(chan error, n)
			apps := make(chan *z0.App, n)
			for range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"})
					if err == nil {
						AtEnd(t, m.Close)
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
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	pool := newDB(t, nil)
	ctx := context.Background()
	rowsInForce(t, pool)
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
	m, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, m.Close)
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

// An algorithm added to a running app (the horizon row exists, so a new key waits for the max-age the JWKS announced): the start ends OK with the
// next key made and published, logs the algorithm and the instant it can sign, and an issue with that algorithm fails loudly with the error of no
// active key, never with another algorithm's key; a start again changes nothing, and the key is not rotated before its time.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAnAlgorithmAddedLaterStartsWithItsNextKeyPublishedAndUnsigned(t *testing.T) {
	pool := newDB(t, nil)
	ctx := context.Background()
	first := provider(t, pool, "https://id.example.com")          // RS256 alone, its key active
	if w := get(first, "/.well-known/jwks.json"); w.Code != 200 { // the first sight of the max-age: the horizon row is written
		t.Fatalf("the JWKS answers %d", w.Code)
	}
	logs := logInto(t)
	late, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithSigningAlgorithms("RS256", "ES256"))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, late.Close)
	app, err := startApp(late)
	if err != nil {
		t.Fatalf("the start with an algorithm added later failed: %v", err)
	}
	AtEnd(t, app.Close)
	if n := keysWhere(t, pool, "alg = 'ES256' AND status = 'next'"); n != 1 {
		t.Fatalf("%d next keys of the new algorithm after the start", n)
	}
	if n := keysWhere(t, pool, "alg = 'RS256' AND status = 'active'"); n != 1 || keysWhere(t, pool, "true") != 2 {
		t.Errorf("the key of the first algorithm changed, or a key was left over")
	}
	var kid string
	var notBefore time.Time
	if err := pool.QueryRow(ctx, `SELECT kid, not_before FROM signing_keys WHERE alg = 'ES256'`).Scan(&kid, &notBefore); err != nil {
		t.Fatal(err)
	}
	if !notBefore.After(time.Now().Add(time.Minute)) {
		t.Fatalf("the late key can sign at %v: the test needs a wait", notBefore)
	}
	m := regexp.MustCompile(`can_sign_at=(\S+)`).FindStringSubmatch(logs.String())
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "alg=ES256") || m == nil {
		t.Fatalf("the start did not warn naming the algorithm and the instant: %q", logs.String())
	}
	if at, err := time.Parse(time.RFC3339, m[1]); err != nil || at.Sub(notBefore).Abs() > time.Second {
		t.Errorf("the logged instant %s is not the key's not_before %v: %v", m[1], notBefore, err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/.well-known/jwks.json", nil)
	r.Host = "localhost"
	app.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), kid) {
		t.Errorf("the next key is not published in the JWKS: %d %s", w.Code, w.Body)
	}
	if _, err := late.signWith(ctx, "ES256", []byte(`{}`), "at+jwt"); !errors.Is(err, ErrNoSigningKey) {
		t.Errorf("an issue with the algorithm that cannot sign yet: %v, want ErrNoSigningKey", err)
	}
	if _, err := late.signWith(ctx, "RS256", []byte(`{}`), "at+jwt"); err != nil {
		t.Errorf("the first algorithm stopped signing: %v", err)
	}
	if _, err := late.Rotate(app.Context(ctx), "ES256"); !errors.Is(err, ErrKeyNotPublished) {
		t.Errorf("the rotate before its time: %v, want ErrKeyNotPublished", err)
	}
	again, err := startApp(late) // a restart while the key still waits
	if err != nil {
		t.Fatalf("a restart with the late key still waiting failed: %v", err)
	}
	again.Close()
	if n := keysWhere(t, pool, "alg = 'ES256'"); n != 1 {
		t.Errorf("%d keys of the new algorithm after a restart", n)
	}
}

// A next key that a replica left (it stopped between the create and the rotate of the first key) is the key the move takes: the start makes no
// second one.
func TestTheStartRotatesTheNextKeyAReplicaLeft(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	rowsInForce(t, pool)
	left, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithJWKSMaxAge(0))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, left.Close)
	verify := noTokens
	noStart, err := NewApp(left.Resources(), append(left.options(), z0.WithPool(pool), z0.WithAuth(left.cfg.Resource, verify, "https://idp.example"))...) // no start: the replica stopped
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, noStart.Close)
	kid, err := left.AddNextKey(noStart.Context(context.Background()), "RS256") // the create of the first key, and nothing after it
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithJWKSMaxAge(0))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, m.Close)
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
