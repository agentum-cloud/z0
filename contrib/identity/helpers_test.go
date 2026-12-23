// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/pgtest"
)

// recorder is a pgx tracer that keeps the SQL of every statement, in order.
type recorder struct {
	mu  sync.Mutex
	sql []recorded
}

// recorded is one statement and the connection it ran on.
type recorded struct {
	conn *pgx.Conn
	sql  string
}

// actorLiteral is the hex of the actor the engine's transaction start sets as a text literal (set_config('z0.actor', ...)): one request's own id,
// so it is masked, and the statements of two requests of different actors are compared by their shape.
var actorLiteral = regexp.MustCompile(`decode\('[0-9a-f]*', 'hex'\)`)

func (r *recorder) TraceQueryStart(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	r.sql = append(r.sql, recorded{c, actorLiteral.ReplaceAllString(d.SQL, `decode('<actor>', 'hex')`)})
	r.mu.Unlock()
	return ctx
}
func (r *recorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the engine's writes go in a batch (an announcement and the write): each statement queued is kept, in order
func (r *recorder) TraceBatchStart(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	for _, q := range d.Batch.QueuedQueries {
		r.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: q.SQL})
	}
	return ctx
}
func (*recorder) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*recorder) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// take returns the recorded statements in order and forgets them, without the transactions of the outbox runner (a background claim or
// settle that runs on its own connection and falls between the statements of a request under load): a transaction, from its begin to the next
// begin, commit or rollback on the same connection, whose statements are all on "z0_outbox" or a bare begin, commit or rollback.
func (r *recorder) take() []string {
	r.mu.Lock()
	all := r.sql
	r.sql = nil
	r.mu.Unlock()
	drop := make([]bool, len(all))
	open := map[*pgx.Conn][]int{} // the indexes of each connection's current transaction
	flush := func(c *pgx.Conn) {
		other := false // a statement that is neither on "z0_outbox" nor a bare begin, commit or rollback (the begin of a runner's transaction whose statements fall after take, and its commit that falls before, are no request's)
		for _, i := range open[c] {
			if s := all[i].sql; !strings.Contains(s, `"z0_outbox"`) && !isTxControl(s) {
				other = true
			}
		}
		for _, i := range open[c] {
			drop[i] = !other
		}
		delete(open, c)
	}
	for i, x := range all {
		l := strings.ToLower(strings.TrimSpace(x.sql))
		if strings.HasPrefix(l, "begin") { // the engine's own begin is one statement with its set_config: a pooled connection runs it next
			flush(x.conn)
		}
		open[x.conn] = append(open[x.conn], i)
		if l == "commit" || l == "rollback" {
			flush(x.conn)
		}
	}
	for c := range open {
		flush(c)
	}
	var s []string
	for i, x := range all {
		if !drop[i] {
			s = append(s, x.sql)
		}
	}
	return s
}

// isTxControl is a bare begin, commit or rollback (the engine's own "BEGIN ...; SELECT set_config(...)" has a second statement and is not).
func isTxControl(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	// a begin of a transaction with no actor carries only the two bounds of every transaction (idle_in_transaction_session_timeout, transaction_timeout)
	bounded := strings.HasPrefix(l, "begin") && strings.Contains(l, "; select set_config('idle_in_transaction_session_timeout'") && !strings.Contains(l, "'z0.")
	return bounded || !strings.Contains(l, ";") && (strings.HasPrefix(l, "begin") || l == "commit" || l == "rollback")
}

func adminURL() string {
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		return u
	}
	return "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
}

// AtEnd is t.Cleanup for an f that holds an app, a module, a server or a pool: it lets go of f once it has run. testing keeps the cleanups of
// a parallel test that is over until the last parallel test is over, and with them the app of every one: 13 GB of them killed a machine of 16.
func AtEnd(t testing.TB, f func()) {
	t.Helper()
	t.Cleanup(func() { f(); f = nil })
}

// newDB lends a database of pgtest's pool with the tables of the widest app of the tests and the module's SQL file (testdata/schema.sql: what
// `ddl` prints for a provider with the mail plugin, the module's identity.sql last) and the statements extra (the tables of a test's app), and
// returns a pool on it.
func newDB(t *testing.T, tr pgx.QueryTracer, extra ...string) *pgxpool.Pool {
	t.Helper()
	return newDBWith(t, tr, nil, extra...)
}

// newDBWith is newDB with the config of the pool changed by edit (nil: none): a test that wants a pool of one connection, or a hook of its acquires.
func newDBWith(t *testing.T, tr pgx.QueryTracer, edit func(*pgxpool.Config), extra ...string) *pgxpool.Pool {
	t.Helper()
	schema, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(pgtest.FromDDL(t, append([]string{string(schema)}, extra...)...)) // the module's tests share the template of a list
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 12          // GOMAXPROCS tests at once, each with this pool and one admin connection, must fit max_connections=300 (compose.yaml) with the other module's job
	cfg.ConnConfig.Tracer = tr // the setup ran elsewhere: the recorder sees the module's statements only
	if edit != nil {
		edit(cfg)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, pool.Close)
	return pool
}

func newModule(t *testing.T, pool *pgxpool.Pool, edit func(*Config)) *Identity {
	t.Helper()
	cfg := Config{Prefix: "/auth", Resource: "https://api.example.com", SignupOpen: true}
	if edit != nil {
		edit(&cfg)
	}
	m, err := New(context.Background(), pool, cfg)
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, m.Close)
	AtEnd(t, func() { closeServed(m) }) // before m.Close and the pool's cleanup
	poolModules.Store(pool, m)
	if rec, ok := pool.Config().ConnConfig.Tracer.(*recorder); ok { // a test that counts statements counts the module's, not the start of the app a write needs
		warm(t, m)
		rec.take()
	}
	return m
}

// warm makes the app of m and runs one sign-up through it, so that what the first write of an app reads once (the policy in force, the flows
// that match) is read before a test counts statements; the user it made is removed, with its code and password.
func warm(t *testing.T, m *Identity) {
	t.Helper()
	const warmed = "warm-up@example.net"
	if m.cfg.SignupOpen {
		post(m, "/auth/signup", "192.0.2.254:1", cr(warmed, goodPassword))
	}
	for _, q := range []string{`DELETE FROM attempt WHERE $1::text <> ''`, `DELETE FROM otp WHERE email = $1`, `DELETE FROM password WHERE user_id IN (SELECT id FROM users WHERE email_key = $1)`, `DELETE FROM users WHERE email_key = $1`} {
		if _, err := m.pool.Exec(context.Background(), q, warmed); err != nil {
			t.Fatal(err)
		}
	}
}

// post sends a JSON body to the public handler of m, as if from remote.
func post(m *Identity, path, remote string, body any, hdr ...string) (int, string, http.Header) {
	b, _ := json.Marshal(body)
	if raw, ok := body.(rawJSON); ok {
		b = []byte(raw)
	}
	req := httptest.NewRequest("POST", path, strings.NewReader(string(b)))
	req.RemoteAddr = remote
	req.Header.Set("Content-Type", "application/json") // a declared Body is 415 without it; a caller's pair below wins
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	if strings.HasSuffix(path, "/otp/verify") || strings.HasSuffix(path, "/signup") { // a proof and a sign-up write as z0.Do: the request has the app in it
		req = req.WithContext(appCtx(m))
	}
	w := httptest.NewRecorder()
	publicApp(m).ServeHTTP(w, req)
	out, _ := io.ReadAll(w.Result().Body)
	return w.Code, string(out), w.Header()
}

// rawJSON is a body sent as it is.
type rawJSON string

type creds map[string]string

func cr(email, password string) creds { return creds{"email": email, "password": password} }

const goodPassword = "correct horse battery"

// hashed is the stored hash of a password, made once per test binary at the production cost: a test that only needs a user who
// has a password stored (signed) shares it, and the tests whose subject is hashing (password_test.go, the login, signup and
// change paths) still run argon2id at that cost through the module.
var hashed struct {
	sync.Mutex
	by map[string]string
}

func hashedOnce(t *testing.T, m *Identity, password string) string {
	t.Helper()
	hashed.Lock()
	defer hashed.Unlock()
	if h, ok := hashed.by[password]; ok {
		return h
	}
	h, err := m.hash.make(context.Background(), password)
	if err != nil {
		t.Fatal(err)
	}
	if hashed.by == nil {
		hashed.by = map[string]string{}
	}
	hashed.by[password] = h
	return h
}

// signed makes a user with a password, verified or not, and returns its id.
func signed(t *testing.T, m *Identity, email, password string, verified bool) string {
	t.Helper()
	key, err := EmailKey(email)
	if err != nil {
		t.Fatal(err)
	}
	id, made, err := insertSigned(context.Background(), m, key, hashedOnce(t, m, password), verified)
	if err != nil || !made {
		t.Fatalf("insertSigned: %v %v", made, err)
	}
	return id
}

// insertSignedSQL makes a user and its password row by one statement, as the tests' fixture (the bootstrap's statement makes the first user only).
// The address is stored as its key ($1), as the engine's create stores an Email: in lower case.
const insertSignedSQL = `
WITH u AS (
  INSERT INTO users (id, version, created_at, updated_at, email, email_key, email_verified_at, person)
  VALUES (gen_random_uuid(), 1, now(), now(), $1, $1, CASE WHEN $3 THEN now() END, true)
  ON CONFLICT DO NOTHING
  RETURNING id)
, p AS (
  INSERT INTO password (user_id, hash, changed_at) SELECT id, $2, now() FROM u WHERE $2 <> '' RETURNING 1)
SELECT id FROM u`

// insertSigned runs insertSignedSQL in a SERIALIZABLE transaction: made is false for a taken key.
func insertSigned(ctx context.Context, m *Identity, key, hash string, verified bool) (id string, made bool, err error) {
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		id, made = "", false
		e := tx.QueryRow(ctx, insertSignedSQL, key, hash, verified).Scan(&id)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		made = e == nil
		return e
	})
	return id, made, err
}
