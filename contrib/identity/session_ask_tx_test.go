// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// W6-SA (SessionAsk.lean, the Go-must list): the table of session is asked in the issuing transaction, on its one connection, and the issue stays
// SERIALIZABLE, so that a writer that takes the allowance away and ends the user's families by a predicate never commits next to an issue the table
// now refuses.

// tagKey marks the context of a question: the statements and the acquires that carry it are the judge's own.
type tagKey struct{}

// questionTrace is the tracer and the acquire hook of a pool that sees what the judge's reads do: every statement whose context is tagged, with the
// backend that ran it, and the acquires of the pool made under a tagged context.
type questionTrace struct {
	mu       sync.Mutex
	pids     []uint32
	sqls     []string
	acquires atomic.Int32
}

func (q *questionTrace) TraceQueryStart(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if ctx.Value(tagKey{}) != nil {
		q.mu.Lock()
		q.pids, q.sqls = append(q.pids, c.PgConn().PID()), append(q.sqls, d.SQL)
		q.mu.Unlock()
	}
	return ctx
}

func (*questionTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (q *questionTrace) prepareConn(ctx context.Context, _ *pgx.Conn) (bool, error) {
	if ctx.Value(tagKey{}) != nil {
		q.acquires.Add(1)
	}
	return true, nil
}

// tagged puts the question of every issue of m in a tagged context, and records for each one the backend of its transaction (an ask is put in
// the transaction that issues, so the judge's statements must run on it).
func (q *questionTrace) tagged(m *Identity, pids *[]uint32, mu *sync.Mutex) {
	next := m.askIn
	m.askIn = func(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal) error {
		var pid uint32
		_ = tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid)
		mu.Lock()
		*pids = append(*pids, pid)
		mu.Unlock()
		return next(context.WithValue(ctx, tagKey{}, true), tx, req, who)
	}
}

// pmOn is pm over a pool the test made.
func pmOn(t *testing.T, pool *pgxpool.Pool) (*Identity, *asker) {
	t.Helper()
	m := provider(t, pool, "https://id.example.com", WithScopes("notes:read", "notes:write"))
	a := &asker{kinds: map[z0.Kind]bool{z0.KindPerson: true}}
	m.grantsBy(a)
	m.Spy(a.heard)
	return m, a
}

// loginAt is the password login of email at the public route of through, from its own address (the throttle is per address): the status.
func loginAt(through http.Handler, email string, n int) int {
	req := httptest.NewRequest("POST", "/auth/login", strings.NewReader(`{"email":"`+email+`","password":"`+goodPassword+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Host, req.RemoteAddr = "localhost", "192.0.2."+string(rune('0'+n%10))+":1"
	w := httptest.NewRecorder()
	through.ServeHTTP(w, req)
	return w.Code
}

// Go-must 1: a login, a code redemption (and the code's issue before it) and a refresh each succeed on a pool of ONE connection: no issue holds
// its transaction's connection while it takes a second one for the question.
func TestEveryIssueNeedsOneConnection(t *testing.T) {
	t.Parallel()
	pool := newDBWith(t, nil, func(c *pgxpool.Config) { c.MaxConns = 1 })
	m, _ := pmOn(t, pool)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	if st, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); st != 200 {
		t.Fatalf("a login on a pool of one connection: %d %s", st, body)
	}
	_, refresh := issuedTo(t, m, c, "ann@example.com") // the browser login, the code's issue, the code's redemption
	st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}})
	if st != 200 || str(out, "access_token") == "" {
		t.Errorf("a refresh on a pool of one connection: %d %v", st, out)
	}
}

// Go-must 2: every read the judge makes is a statement of the issuing transaction: on its backend (the pid of the transaction), with no acquire of
// the pool of its own; for a login (a Do), a code's issue and redemption and a refresh (a z0.Serializable of the module).
func TestTheQuestionIsReadOnTheIssuingConnection(t *testing.T) {
	t.Parallel()
	trace := &questionTrace{}
	pool := newDBWith(t, trace, func(c *pgxpool.Config) { c.PrepareConn = trace.prepareConn })
	m, _ := pmOn(t, pool)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	var mu sync.Mutex
	var pids []uint32
	trace.tagged(m, &pids, &mu)
	if st, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); st != 200 {
		t.Fatalf("login: %d %s", st, body)
	}
	_, refresh := issuedTo(t, m, c, "ann@example.com")
	if st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}}); st != 200 {
		t.Fatalf("refresh: %d %v", st, out)
	}
	mu.Lock()
	defer mu.Unlock()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if len(pids) < 4 { // a login, the browser login, the code, the redemption, the refresh: each asks at least once
		t.Fatalf("%d questions were put", len(pids))
	}
	if len(trace.pids) == 0 {
		t.Fatal("the judge read nothing: the test sees none of its statements")
	}
	if n := trace.acquires.Load(); n != 0 {
		t.Errorf("the judge's reads took %d connections of the pool: the question must read through the issuing transaction", n)
	}
	for i, p := range trace.pids {
		if !contains(pids, p) {
			t.Errorf("a read of the judge ran on backend %d, which is no issuing transaction's (%v): %s", p, pids, trace.sqls[i])
		}
	}
	for i, s := range trace.sqls {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), "begin") {
			t.Errorf("the judge began a transaction of its own: %s (read %d)", s, i)
		}
	}
}

func contains(s []uint32, v uint32) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Go-must 3: the issue runs SERIALIZABLE whatever the database's default says: pinned in its BEGIN, for the module's z0.Serializable (a code's
// redemption, a refresh) and for its Do (a login).
func TestTheIssueIsSerializableWhateverTheDefaultIs(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes the default of its database
	pool := newDB(t, nil)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation TO %L', current_database(), 'read committed'); END $$`); err != nil {
		t.Fatal(err)
	}
	pool.Reset() // the connections that are open keep the old default
	var def string
	if err := pool.QueryRow(ctx, `SHOW default_transaction_isolation`).Scan(&def); err != nil || def != "read committed" {
		t.Fatalf("the default of the database: %q %v, the test needs read committed", def, err)
	}
	m, _ := pmOn(t, pool)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	var mu sync.Mutex
	var levels []string
	next := m.askIn
	m.askIn = func(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal) error {
		var level, readOnly string
		if err := tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&level, &readOnly); err != nil {
			return err
		}
		if readOnly == "on" { // askCode, the one asker that is no issue: REPEATABLE READ READ ONLY, which routes the user and writes nothing
			level = "read only " + level
		}
		mu.Lock()
		levels = append(levels, level)
		mu.Unlock()
		return next(ctx, tx, req, who)
	}
	if st, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); st != 200 {
		t.Fatalf("login: %d %s", st, body)
	}
	_, refresh := issuedTo(t, m, c, "ann@example.com")
	if st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}}); st != 200 {
		t.Fatalf("refresh: %d %v", st, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(levels) < 4 {
		t.Fatalf("%d questions were put", len(levels))
	}
	n := 0
	for i, l := range levels {
		switch l {
		case "serializable":
			n++
		case "read only repeatable read": // askCode
		default:
			t.Errorf("question %d was put in a %s transaction", i, l)
		}
	}
	if n < 5 { // the login, the browser's login, the code's issue, its redemption and the refresh
		t.Errorf("%d questions at serializable: %v", n, levels)
	}
}

// raceTable is a table of session whose issue row needs a user who is a member (a count of the user's rows in login_identity) and live, so
// that a writer that removes the user's membership takes the allowance away; the module's own rows and the rule that ends a record with its user stay.
// The membership is a row of login_identity (issuer members), which no issue of the module reads itself: the ask is the only reader of what the
// writer writes, so only the ask's own reads can make the issue and the writer conflict.
const raceTable = `[{"name":"session","resource":"session","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":[` +
	userLiveInput + `,{"name":"member","value":{"count":{"resource":"login_identity","where":{"all":[{"field":"user_id","eq":{"ref":"$record.user_id"}},{"field":"issuer","eq":"members"}]}}}}],"rows":[` +
	`{"key":"identity-writes-session","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},` +
	`{"key":"module-ends-sessions","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":false}]},"then":{"effect":"allow"}},` +
	`{"key":"issue","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.member","eq":1},{"field":"$input.user_live","eq":1}]},"then":{"effect":"allow"}},` + endsWithUserRow + `]}}]`

// member makes the user email, with a password, a member: the row the issue row of raceTable counts.
func member(t *testing.T, m *Identity, pool *pgxpool.Pool, email string) string {
	t.Helper()
	uid := signed(t, m, email, goodPassword, true)
	exec(t, pool, `INSERT INTO login_identities (id, version, created_at, updated_at, issuer, subject, user_id) VALUES (gen_random_uuid(), 1, now(), now(), 'members', $1::text, $1::uuid)`, uid)
	return uid
}

// raceApp is a provider in an assembled app on raceTable, with a row that lets the module delete a user (the user's own sweep).
func raceApp(t *testing.T, m *Identity) (*z0.App, http.Handler) {
	t.Helper()
	const moduleDeletesUser = `{"key":"t-module-deletes-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`
	seed := ShippedSeed(nil, nil, map[string][]func([]Row) []Row{"user": {After(moduleDeletesUser)}})
	app, err := NewApp(m.Resources(), append(m.optionsWithStart(), z0.WithSeed([]byte(raceTable)), z0.WithSeed([]byte(seed)), linkOpt(), z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, noTokens, "https://idp.example"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "localhost"
		app.ServeHTTP(w, r)
	})
}

// sweepOf is a sweeping writer written by hand, one SERIALIZABLE transaction: it removes what the rows of session require of the user (their
// membership) and ends the user's API logins (their tokens and their records) by a predicate over the user with no time bound. It writes no row the
// issue reads for itself (the code's own row, the browser session), so only the ask's reads can put the issue before it in the serial order.
func sweepOf(ctx context.Context, pool *pgxpool.Pool, uid string) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE login_identities SET deleted_at = now() WHERE user_id = $1 AND deleted_at IS NULL`,
			`UPDATE token SET deleted_at = now() WHERE actor_id = $1 AND deleted_at IS NULL AND kind IN ('access', 'refresh')`,
			`UPDATE sessions SET deleted_at = now() WHERE user_id = $1 AND deleted_at IS NULL AND kind = 'login'`,
		} {
			if _, err := tx.Exec(ctx, q, uid); err != nil {
				return err
			}
		}
		return nil
	})
}

// seam runs a writer once, after the answer of the first question of an issue that comes once armed and before the issue's first write.
type seam struct {
	armed, wrote atomic.Bool
	asks         atomic.Int32
	failed       atomic.Value // error of the writer
}

func (s *seam) install(m *Identity, writer func(context.Context) error) {
	next := m.askIn
	m.askIn = func(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal) error {
		err := next(ctx, tx, req, who)
		if s.armed.Load() && req.Resource == "session" {
			s.asks.Add(1)
			if s.wrote.CompareAndSwap(false, true) {
				wctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // no Do of the issue's context: the writer is another request
				defer cancel()
				if e := writer(wctx); e != nil {
					s.failed.Store(e)
				}
			}
		}
		return err
	}
}

func (s *seam) check(t *testing.T) {
	t.Helper()
	if e, _ := s.failed.Load().(error); e != nil {
		t.Errorf("the sweeping writer failed: %v", e)
	}
	if !s.wrote.Load() {
		t.Error("the sweeping writer never ran: the seam was not reached")
	}
}

// liveFamilies counts what a table that refuses the user must not leave live: the access and refresh tokens that the verifier takes for live, and the
// records of sessions.
func liveFamilies(t *testing.T, pool *pgxpool.Pool, uid string) (tokens, records int) {
	t.Helper()
	return countWhere(t, pool, "token t", "t.actor_id = $1 AND t.kind IN ('access', 'refresh') AND identity.session_live(t, NULL::float8)", uid),
		countWhere(t, pool, "sessions", "user_id = $1 AND deleted_at IS NULL", uid)
}

// writers are the sweeping writers of the race, each a SERIALIZABLE transaction that takes the allowance of the user away and ends the user's families
// by a predicate over the user: one written by hand, and z0's own (a password reset, identity.end_credentials; the delete of the user, whose
// cascade ends its sessions).
var writers = map[string]func(m *Identity, app *z0.App, uid string) func(context.Context) error{
	"a sweep by hand": func(m *Identity, _ *z0.App, uid string) func(context.Context) error {
		return func(ctx context.Context) error { return sweepOf(ctx, m.pool, uid) }
	},
	"end_credentials": func(m *Identity, app *z0.App, uid string) func(context.Context) error {
		return func(ctx context.Context) error {
			return z0.Do(app.Context(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error { return m.endCredentialsOf(tx, uid, "proof", nil, false) })
		}
	},
	"the user's delete": func(m *Identity, app *z0.App, uid string) func(context.Context) error {
		return func(ctx context.Context) error {
			return z0.Do(app.Context(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error { _, err := tx.Delete("user", uid); return err })
		}
	},
}

// Go-must 4 (asked_keeps_cut, red on 150a4857 by put_breaks): a SERIALIZABLE writer that removes what the rows of session require of a user and ends
// that user's live families by a predicate commits after the redemption's ask and before its insert. The two never both commit: the redemption
// fails with 40001, runs again and is refused. On 150a4857 the ask is read on another connection, the redemption reads nothing the writer writes,
// and both commit.
func TestARedemptionIsNeverLiveUnderATableThatNowRefuses(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := member(t, m, pool, "ann@example.com")
	c := newClient(t, pool, nil)
	app, through := raceApp(t, m)
	a := newAgent(t, m)
	a.through = through
	v, chal := pkce()
	code, w := a.code(c, "ann@example.com", chal)
	if code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	var s seam
	s.install(m, writers["a sweep by hand"](m, app, uid))
	s.armed.Store(true)
	st, out, _ := a.token(exchange(code, v, c))
	s.check(t)
	if tokens, _ := liveFamilies(t, pool, uid); tokens != 0 || st == 200 {
		t.Errorf("the redemption answered %d %v and left %d live tokens of a user the table now refuses", st, out, tokens)
	}
}

// Go-must 4 and 5 for a login (the module's Do): the same race with the hand-written sweep and with z0's own sweeping writers, the password reset
// (identity.end_credentials) and the delete of the user (the cascade into its sessions, read by a predicate over the user). The login that lost
// runs again, asks again and is refused; no record and no token of the user is left live.
func TestALoginIsNeverLiveUnderATableThatNowRefuses(t *testing.T) {
	t.Parallel()
	for name, writer := range writers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			uid := member(t, m, pool, "ann@example.com")
			app, through := raceApp(t, m)
			var s seam
			s.install(m, writer(m, app, uid))
			s.armed.Store(true)
			st := loginAt(through, "ann@example.com", 3)
			s.check(t)
			tokens, records := liveFamilies(t, pool, uid)
			if tokens != 0 || records != 0 || st == 200 {
				t.Errorf("the login answered %d and left %d live tokens and %d live records of a user the table now refuses", st, tokens, records)
			}
			if n := s.asks.Load(); n < 2 && name != "the user's delete" {
				t.Errorf("%d questions: the login that lost the race must run again and ask again", n)
			}
		})
	}
}

// The control of Go-must 3 (skew_needs_ssi, snapshot_isolation_breaks): the same race with the issue at REPEATABLE READ commits both, and leaves a live
// family the table refuses (write skew, which only SSI sees); at SERIALIZABLE the issue fails with 40001. At SERIALIZABLE it asks through
// z0.AllowedIn on a transaction of the test's own, as the module does; at REPEATABLE READ the seam refuses to ask (it reads the level from the
// database: W6-ISO part 2, DL1), so the control reads there what the table's input reads (the user's live links), in the issue's snapshot.
func TestTheIssueAtRepeatableReadIsWriteSkew(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := member(t, m, pool, "ann@example.com")
	app, _ := raceApp(t, m)
	ctx := app.Context(context.Background())
	req := z0.Request{Resource: "session", Op: z0.OpCreate, New: map[string]any{"user_id": uid}}
	who := z0.Principal{Actor: uid, Kind: z0.KindPerson, Claims: map[string]any{"amr": []string{"pwd"}, "auth_time": time.Now().Unix()}}
	race := func(iso pgx.TxIsoLevel) error {
		exec(t, pool, `UPDATE login_identities SET deleted_at = NULL WHERE user_id = $1`, uid)
		exec(t, pool, `UPDATE sessions SET deleted_at = now() WHERE user_id = $1 AND deleted_at IS NULL`, uid) // ended, never removed live (session_kept)
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: iso})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if iso == pgx.Serializable {
			if err := z0.AllowedIn(ctx, tx, req, who); err != nil {
				t.Fatalf("the question before the writer: %v", err)
			}
		} else {
			if err := z0.AllowedIn(ctx, tx, req, who); !errors.Is(err, z0.ErrForbidden) {
				t.Fatalf("the seam at REPEATABLE READ: %v, want a refusal of the level", err)
			}
			var links int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM login_identities WHERE user_id = $1 AND deleted_at IS NULL`, uid).Scan(&links); err != nil || links == 0 {
				t.Fatalf("the read the table makes, in the issue's snapshot: %d %v", links, err)
			}
		}
		if err := sweepOf(ctx, pool, uid); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sessions (id, version, created_at, updated_at, kind, user_id) VALUES (gen_random_uuid(), 1, now(), now(), 'login', $1)`, uid); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err := race(pgx.RepeatableRead); err != nil {
		t.Fatalf("at REPEATABLE READ the issue and the writer must both commit (that is the skew): %v", err)
	}
	if n := countWhere(t, pool, "sessions", "user_id = $1 AND deleted_at IS NULL", uid); n != 1 {
		t.Errorf("at REPEATABLE READ %d live records, want the one the table refuses", n)
	}
	if err := z0.Allowed(ctx, req, who); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("the table in force at the end allows the user: %v, so the control shows no refused family", err)
	}
	err := race(pgx.Serializable)
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "40001" {
		t.Errorf("at SERIALIZABLE the issue must fail with 40001: %v", err)
	}
	if n := countWhere(t, pool, "sessions", "user_id = $1 AND deleted_at IS NULL", uid); n != 0 {
		t.Errorf("at SERIALIZABLE %d live records", n)
	}
}
