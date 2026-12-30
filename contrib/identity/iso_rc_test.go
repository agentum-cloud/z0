// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// The logout, the touch of a browser session and the store of an authorization request run at READ
// COMMITTED, each one statement that reads nothing it decides by, or re-checks its row on the row's latest version.

// waitingOn returns once a backend of pool's database waits for a lock; it fails when done ends first (the statement under test did not wait).
func waitingOn(t *testing.T, pool *pgxpool.Pool, done <-chan struct{}) {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(10 * time.Millisecond) {
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		select {
		case <-done:
			t.Fatal("it ended without waiting for the row's lock")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waits for the row's lock")
		}
	}
}

// heldTx begins a transaction at iso on pool, runs q in it and leaves it open; it answers the transaction's now(). The test commits it.
func heldTx(t *testing.T, pool *pgxpool.Pool, iso pgx.TxIsoLevel, q string, args ...any) (pgx.Tx, time.Time) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: iso})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	var at time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if ct, err := tx.Exec(ctx, q, args...); err != nil || ct.RowsAffected() == 0 {
		t.Fatalf("%s: %d rows, %v", q, ct.RowsAffected(), err)
	}
	return tx, at
}

// endedAt is the instant the browser token of digest was ended (zero while it is live).
func endedAt(t *testing.T, pool *pgxpool.Pool, digest string) (at time.Time) {
	t.Helper()
	var ended *time.Time
	if err := pool.QueryRow(context.Background(), `SELECT deleted_at FROM token WHERE digest = $1`, digest).Scan(&ended); err != nil {
		t.Fatal(err)
	}
	if ended != nil {
		at = *ended
	}
	return at
}

// signOutOf runs the logout of the browser that holds cookie: its status and whether the page says signed out.
func signOutOf(m *Identity, cookie string) (int, bool) {
	w := httptest.NewRecorder()
	m.signOut(w, withCookie(cookie), logoutReq{})
	return w.Code, strings.Contains(w.Body.String(), "You are signed out")
}

// Each runs at READ COMMITTED, named by its BEGIN (the database's default is serializable here): a trigger notes the level of every write of
// token and auth_request.
func TestTheLogoutTheTouchAndTheRequestRunAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	for _, q := range []string{
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = serializable', current_database()); END $$`,
		`CREATE TABLE identity.iso_log (op text, iso text)`,
		`CREATE FUNCTION identity.iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO identity.iso_log VALUES (TG_TABLE_NAME || ' ' || TG_OP, current_setting('transaction_isolation')); RETURN NULL; END $$`,
		`CREATE TRIGGER iso_note AFTER UPDATE ON token FOR EACH ROW EXECUTE FUNCTION identity.iso_note()`,
		`CREATE TRIGGER iso_note AFTER INSERT OR UPDATE ON auth_request FOR EACH ROW EXECUTE FUNCTION identity.iso_note()`,
	} {
		exec(t, pool, q)
	}
	pool.Reset() // the new connections take the database's default
	checkIsolation := func(name, want string, fn func()) {
		t.Helper()
		exec(t, pool, `DELETE FROM identity.iso_log`)
		fn()
		rows, err := pool.Query(ctx, `SELECT op, iso FROM identity.iso_log`)
		if err != nil {
			t.Fatal(err)
		}
		ops, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Op, Iso string }])
		if err != nil {
			t.Fatal(err)
		}
		if len(ops) == 0 {
			t.Errorf("%s wrote nothing", name)
		}
		for _, o := range ops {
			if o.Iso != want {
				t.Errorf("%s: a %s ran at %s, want %s", name, o.Op, o.Iso, want)
			}
		}
	}
	step := func(name string, fn func()) { checkIsolation(name, "read committed", fn) }
	cookie, d, _ := browserOf(t, m, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '90 seconds' WHERE digest = $1`, d)
	step("the touch", func() {
		if _, live, err := m.browser(withCookie(cookie).WithContext(appCtx(m))); !live || err != nil {
			t.Fatalf("the touch: live %v, %v", live, err)
		}
	})
	step("the logout", func() {
		if code, out := signOutOf(m, cookie); code != 200 || !out || endedAt(t, pool, d).IsZero() {
			t.Fatalf("the logout: %d %v", code, out)
		}
	})
	step("the store of a request", func() {
		if _, err := m.storeRequest(ctx, areq{client: "c-1", redirect: "https://app.example.com/cb", scopes: []string{"openid"}, audience: []string{"https://api.example.com"}}, nil); err != nil {
			t.Fatal(err)
		}
	})
	// the consume of a request stored with its error (answerStored), one conditional UPDATE by digest
	stored := areq{client: "c-1", redirect: "https://app.example.com/cb", state: "s", reqErr: "request_not_supported"}
	id, err := m.storeRequest(ctx, stored, nil)
	if err != nil {
		t.Fatal(err)
	}
	step("the consume of a stored error", func() {
		w := httptest.NewRecorder()
		m.answerStored(w, httptest.NewRequest("GET", "/login", nil), id, stored, client{id: "c-1", source: sourceStatic})
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "error=request_not_supported") {
			t.Fatalf("the consume: %d %v", w.Code, w.Header())
		}
	})
	// the consume of a refused consent (consentSubmit's deny), the same conditional UPDATE by digest
	cl := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	rid := reqID(a.do("GET", authz(cl, chal), nil))
	if w := a.login(rid, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the login of the consent: %d", w.Code)
	}
	checkIsolation("the consume of a refused consent", "serializable", func() {
		if w := a.consent(rid, "deny"); !strings.Contains(w.Header().Get("Location"), "error=access_denied") {
			t.Fatalf("the deny: %d %v", w.Code, w.Header())
		}
	})
	var consumed bool
	if err := pool.QueryRow(ctx, `SELECT consumed_at IS NOT NULL FROM auth_request WHERE digest = $1`, z0.DigestOf(rid)).Scan(&consumed); err != nil || !consumed {
		t.Errorf("the refused request is not consumed: %v %v", consumed, err)
	}
}

// The deny's error (consentSubmit): a consume of a refused consent that the database refuses answers 503 with no redirect, and the request
// stays unconsumed, so the client is told nothing it could take for the person's answer.
func TestADenyWhoseConsumeFailsRedirectsNothing(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	cl := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	rid := reqID(a.do("GET", authz(cl, chal), nil))
	if w := a.login(rid, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the login of the consent: %d", w.Code)
	}
	for _, q := range []string{
		`CREATE FUNCTION identity.no_consume() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the consume is refused'; END $$`,
		`CREATE TRIGGER no_consume BEFORE UPDATE ON auth_request FOR EACH ROW EXECUTE FUNCTION identity.no_consume()`,
	} {
		exec(t, pool, q)
	}
	if w := a.consent(rid, "deny"); w.Code != http.StatusServiceUnavailable || w.Header().Get("Location") != "" {
		t.Errorf("a deny whose consume failed: %d %q, want 503 and no redirect", w.Code, w.Header().Get("Location"))
	}
	var consumed bool
	if err := pool.QueryRow(context.Background(), `SELECT consumed_at IS NOT NULL FROM auth_request WHERE digest = $1`, z0.DigestOf(rid)).Scan(&consumed); err != nil || consumed {
		t.Errorf("the request after a failed deny: consumed %v, %v", consumed, err)
	}
}

// Anomaly ruled out (request_error.go, answerStored): a stored request answered twice. Four consumes of one stored error race, in each of many
// rounds: at READ COMMITTED the row's lock and PostgreSQL's check of consumed_at IS NULL on the row's latest version let exactly one answer the
// error (303 to the client) and the three others get the page of a request already used (400).
func TestRacingConsumesOfAStoredErrorAnswerItOnce(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	ctx := context.Background()
	stored := areq{client: "c-1", redirect: "https://app.example.com/cb", state: "s", reqErr: "request_not_supported"}
	c := client{id: "c-1", source: sourceStatic}
	const rounds, racers = 30, 4
	for round := range rounds {
		id, err := m.storeRequest(ctx, stored, nil)
		if err != nil {
			t.Fatal(err)
		}
		codes := make(chan int, racers)
		start := make(chan struct{})
		for range racers {
			go func() {
				<-start
				w := httptest.NewRecorder()
				m.answerStored(w, httptest.NewRequest("GET", "/login", nil), id, stored, c)
				if w.Code == http.StatusSeeOther && !strings.Contains(w.Header().Get("Location"), "error=request_not_supported") {
					w.Code = 0 // a redirect without the error is no answer of it
				}
				codes <- w.Code
			}()
		}
		close(start)
		n := map[int]int{}
		for range racers {
			n[<-codes]++
		}
		if n[http.StatusSeeOther] != 1 || n[http.StatusBadRequest] != racers-1 {
			t.Fatalf("round %d: %v, want one 303 with the error and %d 400", round, n, racers-1)
		}
	}
}

// Anomaly ruled out (laws Logout, SessionAsk.rc_ends_keep_cut): a session ended twice, or a logout that fails because another end raced it. In
// both orders against an end of the user's sessions (a mark: users_cut_tokens, at SERIALIZABLE), both commit: a logout blocked by the mark
// reads the row again at its latest version, finds it ended, writes nothing and answers signed out; a mark blocked by the logout runs again
// (40001) and ends what is left. The token is ended once, by the first to commit.
func TestALogoutRacingAnEndOfTheSessionEndsItOnce(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	const mark = `UPDATE users SET sessions_valid_after = now() WHERE id = $1`

	t.Run("the end first", func(t *testing.T) {
		cookie, d, fam := browserOf(t, m, uid)
		end, at := heldTx(t, pool, pgx.Serializable, mark, uid)
		done := make(chan struct{})
		var code int
		var out bool
		go func() { defer close(done); code, out = signOutOf(m, cookie) }()
		waitingOn(t, pool, done)
		if err := end.Commit(context.Background()); err != nil {
			t.Fatal(err)
		}
		<-done
		if code != 200 || !out {
			t.Fatalf("a logout that waited for the end: %d, want 200 signed out", code)
		}
		if got := endedAt(t, pool, d); !got.Equal(at) || !recordEnded(t, pool, fam) {
			t.Errorf("the token ended at %v, want the end's %v (the logout writes nothing); record ended %v", got, at, recordEnded(t, pool, fam))
		}
	})

	t.Run("the logout first", func(t *testing.T) {
		_, d, fam := browserOf(t, m, uid)
		logout, at := heldTx(t, pool, pgx.ReadCommitted, endBrowserSQL, d)
		done := make(chan struct{})
		var err error
		go func() {
			defer close(done)
			err = m.serializable(context.Background(), false, func(tx pgx.Tx) error { _, e := tx.Exec(context.Background(), mark, uid); return e })
		}()
		waitingOn(t, pool, done)
		if err := logout.Commit(context.Background()); err != nil {
			t.Fatal(err)
		}
		<-done
		if err != nil {
			t.Fatalf("an end that waited for the logout: %v", err)
		}
		if got := endedAt(t, pool, d); !got.Equal(at) || !recordEnded(t, pool, fam) {
			t.Errorf("the token ended at %v, want the logout's %v; record ended %v", got, at, recordEnded(t, pool, fam))
		}
	})
}

// Anomaly ruled out (SessionAsk.rc_ends_keep_cut): an end that undoes an issue. A logout of the old session, open while a login of the same user
// issues a new one, ends the old family only: both commit, and the new session is live.
func TestALogoutRacingALoginOfTheSameUserEndsOnlyTheOld(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	_, old, oldFam := browserOf(t, m, uid)
	logout, _ := heldTx(t, pool, pgx.ReadCommitted, endBrowserSQL, old)
	type login struct {
		cookie string
		err    error
	}
	issued := make(chan login, 1)
	go func() { // the login of the pages (browserOf), with no t in this goroutine
		write, set := m.newBrowser(httptest.NewRequest("GET", "/", nil))
		err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error { return write(dtx, uid, []string{amrPassword}) })
		w := httptest.NewRecorder()
		set(w)
		var l login
		for _, c := range w.Result().Cookies() {
			if c.Name == cookieSession {
				l.cookie = c.Value
			}
		}
		l.err = err
		issued <- l
	}()
	var cookie string
	select {
	case l := <-issued:
		if l.err != nil {
			t.Fatal(l.err)
		}
		cookie = l.cookie
	case <-time.After(pgtest.Patience):
		t.Fatal("the login waited for the logout of another session")
	}
	if err := logout.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if endedAt(t, pool, old).IsZero() || !recordEnded(t, pool, oldFam) {
		t.Error("the old session is live after its logout")
	}
	if _, live, err := m.browser(withCookie(cookie)); !live || err != nil {
		t.Errorf("the new session after the logout of the old one: live %v, %v", live, err)
	}
}

// lockedOrDone returns once a backend of pool's database waits for a lock, or once done is closed (the statement under test did not wait).
func lockedOrDone(t *testing.T, pool *pgxpool.Pool, done <-chan struct{}) {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(10 * time.Millisecond) {
		select {
		case <-done:
			return
		default:
		}
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("it neither ended nor waits for a lock")
		}
	}
}

// The other order of the test above (laws SessionAsk.rc_ends_keep_cut, Logout): a login of the same user holds its transaction open, its new
// session written and not committed, while the logout of the old session runs. The logout ends the old family only (it waits for the login,
// if at all, never ends what the login made); the login then commits, and its session is live.
func TestALoginHeldWhileALogoutOfTheSameUserRunsEndsOnlyTheOld(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	oldCookie, old, oldFam := browserOf(t, m, uid)
	type login struct {
		cookie string
		err    error
	}
	written, release, issued := make(chan struct{}), make(chan struct{}), make(chan login, 1)
	go func() { // the login of the pages (browserOf), held after its writes on its first run; no t in this goroutine
		write, set := m.newBrowser(httptest.NewRequest("GET", "/", nil))
		first := true
		err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error {
			if err := write(dtx, uid, []string{amrPassword}); err != nil {
				return err
			}
			if first {
				first = false
				close(written)
				<-release
			}
			return nil
		})
		w := httptest.NewRecorder()
		set(w)
		var l login
		for _, c := range w.Result().Cookies() {
			if c.Name == cookieSession {
				l.cookie = c.Value
			}
		}
		l.err = err
		issued <- l
	}()
	select {
	case <-written:
	case l := <-issued:
		t.Fatalf("the login ended before it was held: %v", l.err)
	case <-time.After(pgtest.Patience):
		t.Fatal("the login never wrote")
	}
	done := make(chan struct{})
	var code int
	var out bool
	go func() { defer close(done); code, out = signOutOf(m, oldCookie) }()
	lockedOrDone(t, pool, done)
	close(release)
	<-done
	l := <-issued
	if l.err != nil || l.cookie == "" {
		t.Fatalf("the login held while the logout ran: %v (cookie %q)", l.err, l.cookie)
	}
	if code != 200 || !out {
		t.Errorf("the logout of the old session beside a login: %d, want 200 signed out", code)
	}
	if endedAt(t, pool, old).IsZero() || !recordEnded(t, pool, oldFam) {
		t.Error("the old session is live after its logout")
	}
	if _, live, err := m.browser(withCookie(l.cookie)); !live || err != nil {
		t.Errorf("the new session after a logout of the old one ran beside it: live %v, %v", live, err)
	}
}

// Anomaly ruled out (law Otp.rc_send_survives_change): a code bound to a user and sent to the address that user has just left. A
// send of a reset code for the old address runs while a change of the address (the user's open challenges deleted, then the address swapped, at
// SERIALIZABLE) is open; the change then commits, run again once if it is the one PostgreSQL aborted (40001), as Run would. After both, no open
// challenge of the user names the old address: the send read the user row the change writes and the change's delete missed the send's insert,
// so at SERIALIZABLE one of the two runs again; at READ COMMITTED the send's challenge, bound to the user, would outlive the delete.
func TestASendRacingAChangeOfAddressLeavesNoCodeForTheOldAddress(t *testing.T) {
	t.Parallel()
	m, _ := mailedModule(t, nil)
	pool, ctx := m.pool, context.Background()
	uid := signed(t, m, "old@example.com", goodPassword, true)
	change := func(tx pgx.Tx) error {
		for _, q := range []string{`DELETE FROM otp WHERE user_id = $1 AND used_at IS NULL`,
			`UPDATE users SET email = 'new@example.com' WHERE id = $1`} {
			if _, err := tx.Exec(ctx, q, uid); err != nil {
				return err
			}
		}
		return nil
	}
	held, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Rollback(ctx) })
	if err := change(held); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var code int
	go func() {
		defer close(done)
		code, _, _ = post(m, "/auth/otp", "192.0.2.1:1", otpBodyOf("old@example.com", "reset"))
	}()
	lockedOrDone(t, pool, done)
	if err := held.Commit(ctx); err != nil {
		if pe := (*pgconn.PgError)(nil); !errors.As(err, &pe) || pe.Code != "40001" {
			t.Fatalf("the change: %v", err)
		}
		if err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, change); err != nil { // the one PostgreSQL aborted, run again
			t.Fatalf("the change run again: %v", err)
		}
	}
	<-done
	if code != 202 {
		t.Fatalf("the send: %d, want 202", code)
	}
	var open int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM otp WHERE user_id = $1 AND used_at IS NULL AND email = 'old@example.com'`, uid).Scan(&open); err != nil {
		t.Fatal(err)
	}
	if open != 0 {
		t.Errorf("%d open challenges of the user for the old address after the change of address committed", open)
	}
	var key string
	if err := pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, uid).Scan(&key); err != nil || key != "new@example.com" {
		t.Errorf("the user's address after the change: %q %v", key, err)
	}
}

// Anomaly ruled out (IdentityPredicates.touch_rc_check_sound): a use that revives a session an end has just ended. The touch reads users at its
// statement's snapshot, but every writer that ends a session through users ends its token row too: a touch blocked on that row by an
// uncommitted end_sessions (the mark), which then commits, checks session_live again on the row's latest version, writes nothing, and the
// session is not live.
func TestATouchBlockedByAnEndWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	cookie, d, _ := browserOf(t, m, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '90 seconds' WHERE digest = $1`, d)
	var before time.Time
	if err := pool.QueryRow(context.Background(), `SELECT used_at FROM token WHERE digest = $1`, d).Scan(&before); err != nil {
		t.Fatal(err)
	}
	end, _ := heldTx(t, pool, pgx.Serializable, `UPDATE users SET sessions_valid_after = now() WHERE id = $1`, uid)
	done := make(chan struct{})
	var live bool
	var err error
	go func() { defer close(done); _, live, err = m.browser(withCookie(cookie).WithContext(appCtx(m))) }()
	waitingOn(t, pool, done)
	if err := end.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-done
	if live || err != nil {
		t.Fatalf("a touch that waited for the end: live %v, %v", live, err)
	}
	var after time.Time
	if err := pool.QueryRow(context.Background(), `SELECT used_at FROM token WHERE digest = $1`, d).Scan(&after); err != nil || !after.Equal(before) {
		t.Errorf("the touch wrote the use of an ended session: %v, was %v (%v)", after, before, err)
	}
}

// The logout's end also runs identity.session_settle at its COMMIT (a deferred trigger), which locks the session's record after the token row;
// a writer that locks the record first and the token after deadlocks with it (40P01). The logout is the victim here (the other one waits ten
// seconds before it looks for a deadlock), and is run again: it answers signed out, not 503, once the other one has committed.
func TestALogoutThatDeadlocksIsRunAgain(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	cookie, d, fam := browserOf(t, m, uid)
	other, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Rollback(ctx) })
	if _, err := other.Exec(ctx, `SET LOCAL deadlock_timeout = '10s'`); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(ctx, `UPDATE sessions SET last_used_at = now() WHERE id = $1::uuid`, fam); err != nil { // the record first
		t.Fatal(err)
	}
	done := make(chan struct{})
	var code int
	var out bool
	go func() { defer close(done); code, out = signOutOf(m, cookie) }()
	waitingOn(t, pool, done) // the logout's settle waits for the record
	otherDone := make(chan error, 1)
	go func() { // then the token, which the logout holds: a cycle
		_, err := other.Exec(ctx, `UPDATE token SET used_at = now() WHERE digest = $1`, d)
		if err == nil {
			err = other.Commit(ctx)
		}
		otherDone <- err
	}()
	if err := <-otherDone; err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "40P01" {
			t.Fatalf("the other writer was the deadlock's victim, not the logout: %v", err)
		}
		t.Fatal(err)
	}
	<-done
	if code != 200 || !out {
		t.Fatalf("a logout that was a deadlock's victim: %d, want 200 signed out (run again)", code)
	}
	if endedAt(t, pool, d).IsZero() || !recordEnded(t, pool, fam) {
		t.Error("the session is live after the logout ran again")
	}
}

// authRequestSQL is what a statement may read of auth_request: by its digest, the blind insert's column list, or the prune's expiry.
// The prune's expiry is a chunk: the rows whose ctid its subselect of the expiry picks (a ctid names rows read, never a predicate a fresh row matches).
var authRequestSQL = regexp.MustCompile(`^(?:INTO auth_request \(digest,|(?:FROM|UPDATE) auth_request (?:SET consumed_at = now\(\) )?WHERE digest = \$1\b|FROM auth_request WHERE ctid = ANY \(ARRAY \(SELECT ctid FROM auth_request WHERE expires_at <= now\(\) LIMIT \$1\)\)$|FROM auth_request WHERE expires_at <= now\(\) LIMIT \$1\)\)$)`)

// Fence: storeRequest inserts at READ COMMITTED, so no SERIALIZABLE transaction may read auth_request by a predicate a fresh
// row can match (PostgreSQL would not see the conflict with a READ COMMITTED writer). Every statement of the module that names the table reads it
// by its digest (the consume, the peek), inserts it, or is the prune's DELETE … WHERE expires_at <= now(), which a row younger than its life never
// matches. Core never reads the table but by id (an erase of a deleted row; the prune deletes them for good, so there are none).
func TestAuthRequestIsReadByDigestOrByThePruneOnly(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(x ast.Node) bool {
			lit, ok := x.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(s, " ") { // a statement, not the resource's name
				return true
			}
			s = strings.Join(strings.Fields(s), " ")
			for i := strings.Index(s, "auth_request"); i >= 0; i = next(s, i) {
				n++
				kw := strings.Fields(s[:i]) // the keyword before the table: FROM, INTO, UPDATE
				if len(kw) == 0 || !authRequestSQL.MatchString(kw[len(kw)-1]+" "+s[i:]) {
					t.Errorf("%s: a statement reads auth_request by something else than its digest or the prune's expiry: %s", path, s)
				}
			}
			return true
		})
	}
	if n < 4 { // the insert, the peek, the two consumes and the prune
		t.Fatalf("the scan found %d statements on auth_request: it finds nothing", n)
	}
	sql, err := os.ReadFile("identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sql), "auth_request") {
		t.Error("identity.sql names auth_request: the fence above does not read its functions")
	}
}

// passkeyChallengeSQL is what a statement may do to passkey_challenge: the two blind inserts, the spends by digest (deletes) and the prune's expiry.
// The prune's expiry is a chunk, as auth_request's (authRequestSQL). Every statement is matched to its end, so a predicate added to a spend or the
// prune (an OR, a second condition), or an ON CONFLICT added to an insert, is not one of them.
var passkeyChallengeSQL = regexp.MustCompile(`^(?:` + regexp.QuoteMeta(`INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at) `+
	`SELECT $1, 'registration', u.id::text, $3, $4, now() + $5::float8 * interval '1 second' FROM users u WHERE u.id = $2::uuid AND identity.can_login(u.id) `+
	`RETURNING (SELECT email FROM users WHERE id = $2::uuid)`) + `$|` + regexp.QuoteMeta(`INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at) `+
	`VALUES ($1, 'authentication', $2, '', $3, now() + $4::float8 * interval '1 second')`) + `$|FROM passkey_challenge WHERE (?:` +
	`digest = \$1 AND purpose = '(?:registration|authentication)' AND bound = \$2 AND session = (?:\$3|'') RETURNING rp_id, expires_at > now\(\)|` +
	`ctid = ANY \(ARRAY \(SELECT ctid FROM passkey_challenge WHERE expires_at <= now\(\) LIMIT \$1\)\)|expires_at <= now\(\) LIMIT \$1\)\))$)`)

// Fence (Passkey.opts_commutes): the options insert of a login runs at READ COMMITTED, one blind INSERT ... VALUES, so no SERIALIZABLE
// transaction may read passkey_challenge by a predicate a fresh row can match (PostgreSQL would not see the conflict with a READ COMMITTED writer). Every
// statement of the module that names the table inserts a row, deletes one by its digest (the ceremony's spend), or is the prune's chunk (at READ
// COMMITTED too, Passkey.prune_invisible_run), which deletes rows with expires_at <= now() only. identity.sql never names it. The match is of the
// whole statement: a spend or a prune widened by a predicate is refused (the controls below).
func TestPasskeyChallengeIsReadByDigestOrByThePruneOnly(t *testing.T) {
	t.Parallel()
	for _, widened := range []string{
		`FROM passkey_challenge WHERE digest = $1 OR expires_at > now()`,
		`FROM passkey_challenge WHERE digest = $1 AND purpose = 'authentication' AND bound = $2 AND session = '' OR expires_at > now() RETURNING rp_id, expires_at > now()`,
		`FROM passkey_challenge WHERE digest = $1 AND purpose = 'authentication' AND bound = $2 AND session = '' RETURNING rp_id, expires_at > now() OR true`,
		`FROM passkey_challenge WHERE ctid = ANY (ARRAY (SELECT ctid FROM passkey_challenge WHERE expires_at <= now() LIMIT $1)) OR bound = $2`,
		`FROM passkey_challenge WHERE expires_at <= now() OR purpose = 'authentication' LIMIT $1))`,
		`UPDATE passkey_challenge SET expires_at = now()`,
		`INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at) VALUES ($1, 'authentication', $2, '', $3, now() + $4::float8 * interval '1 second') ON CONFLICT (digest) DO UPDATE SET expires_at = excluded.expires_at`,
		`INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at) SELECT $1, 'registration', u.id::text, $3, $4, now() + $5::float8 * interval '1 second' FROM users u WHERE u.id = $2::uuid AND identity.can_login(u.id) RETURNING (SELECT email FROM users WHERE id = $2::uuid), (SELECT 1)`,
	} {
		if passkeyChallengeSQL.MatchString(widened) {
			t.Errorf("the fence admits a widened statement: %s", widened)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(x ast.Node) bool {
			lit, ok := x.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(s, " ") { // a statement, not the resource's name
				return true
			}
			s = strings.Join(strings.Fields(s), " ")
			for from := 0; ; {
				j := strings.Index(s[from:], "passkey_challenge")
				if j < 0 {
					break
				}
				i := from + j
				from = i + 1
				n++
				kw := strings.Fields(s[:i]) // the keyword before the table: FROM, INTO
				if len(kw) == 0 || !passkeyChallengeSQL.MatchString(kw[len(kw)-1]+" "+s[i:]) {
					t.Errorf("%s: a statement names passkey_challenge other than by an insert, a spend by digest or the prune's expiry: %s", path, s)
				}
			}
			return true
		})
	}
	if n != 6 { // the two inserts, the two spends and the prune's chunk, which names the table twice
		t.Fatalf("the scan found %d names of passkey_challenge, want the six", n)
	}
	sql, err := os.ReadFile("identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sql), "passkey_challenge") {
		t.Error("identity.sql names passkey_challenge: the fence above does not read its functions")
	}
}

// next is the index of the next "auth_request" in s after the one at i, -1 for none.
func next(s string, i int) int {
	j := strings.Index(s[i+1:], "auth_request")
	if j < 0 {
		return -1
	}
	return i + 1 + j
}
