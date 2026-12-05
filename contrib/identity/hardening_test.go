// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The body of a route: at most 16 KiB, one JSON object, no unknown field, nothing after it. Every refusal is a problem+json that is not
// cached, with the status and the code the core gives the same fault (413 body_too_large, 400 invalid_body, 400 invalid_record). Each
// body would be a 200 or a 202 for a good user if the rule were missing.
func TestBodyRules(t *testing.T) {
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	good := `{"email":"ann@example.com","password":"` + goodPassword + `"}`
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"over 16 KiB":    {good + strings.Repeat(" ", 20<<10), 413, "body_too_large"},
		"unknown field":  {`{"email":"ann@example.com","password":"` + goodPassword + `","admin":true}`, 400, "invalid_record"},
		"trailing data":  {good + ` {}`, 400, "invalid_body"},
		"two objects":    {good + good, 400, "invalid_body"},
		"trailing junk":  {good + `x`, 400, "invalid_body"},
		"an array":       {`[` + good + `]`, 400, "invalid_body"},
		"empty":          {``, 400, "invalid_body"},
		"not json":       {`email=ann`, 400, "invalid_body"},
		"null":           {`null`, 400, "invalid_body"}, // core: null is no object
		"number as text": {`{"email":1,"password":"` + goodPassword + `"}`, 400, "invalid_record"},
	} {
		for _, path := range []string{"/auth/login", "/auth/signup"} {
			c, b, h := post(m, path, "192.0.2.77:1", rawJSON(tc.body))
			if c != tc.status || !strings.Contains(b, `"code":"`+tc.code+`"`) || h.Get("Cache-Control") != "no-store" || !strings.HasPrefix(h.Get("Content-Type"), "application/problem+json") {
				t.Errorf("%s %s: %d %s %v, want %d %s", name, path, c, b, h, tc.status, tc.code)
			}
		}
	}
	// the good body still passes: the table above fails for the right reason
	if c, b, _ := post(m, "/auth/login", "192.0.2.78:1", rawJSON(good+"\n  ")); c != 200 {
		t.Errorf("a good body with white space after it: %d %s", c, b)
	}
}

// No answer is cached: errors and the token alike.
func TestNoStore(t *testing.T) {
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	seed(t, m, keyOf("login", "pair", "busy@example.com", "192.0.2.9"), 6, time.Second)
	for name, tc := range map[string]struct {
		path, remote string
		body         creds
		want         int
	}{
		"token":         {"/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword), 200},
		"wrong":         {"/auth/login", "192.0.2.2:1", cr("ann@example.com", "a wrong password"), 401},
		"throttled":     {"/auth/login", "192.0.2.9:1", cr("busy@example.com", goodPassword), 429},
		"signup":        {"/auth/signup", "192.0.2.3:1", cr("new@example.com", goodPassword), 202},
		"signup refuse": {"/auth/signup", "192.0.2.4:1", cr("bad", goodPassword), 400},
	} {
		c, b, h := post(m, tc.path, tc.remote, tc.body)
		if c != tc.want || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %s %v", name, c, b, h)
		}
	}
}

// Retry-After is whole seconds rounded UP, never 0; the throttle never asks for less than a second.
func TestRetryAfter(t *testing.T) {
	for retry, want := range map[time.Duration]string{time.Millisecond: "1", 999 * time.Millisecond: "1", time.Second: "1", 1001 * time.Millisecond: "2", 1500 * time.Millisecond: "2", 61 * time.Second: "61"} {
		w := httptest.NewRecorder()
		problem(w, http.StatusTooManyRequests, "x", "y", retry)
		if got := w.Header().Get("Retry-After"); got != want {
			t.Errorf("Retry-After for %v = %q, want %q", retry, got, want)
		}
	}
	w := httptest.NewRecorder()
	problem(w, http.StatusBadRequest, "x", "y", 0)
	if w.Header().Get("Retry-After") != "" {
		t.Error("a Retry-After of 0")
	}
	// a window about to open again still says one second
	m := newModule(t, newDB(t, nil), nil)
	key := keyOf("floor")
	seed(t, m, key, 6, 59*time.Minute+59*time.Second+800*time.Millisecond)
	ok, retry, err := m.thr.pass(context.Background(), keyed{key, rule{5, time.Hour}})
	if ok || err != nil || retry != time.Second {
		t.Errorf("ok=%v retry=%v err=%v: the least a refusal asks is one second", ok, retry, err)
	}
	seed(t, m, keyOf("login", "pair", "ann@example.com", "192.0.2.1"), 6, time.Second)
	_, _, h := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword))
	if n, err := strconv.Atoi(h.Get("Retry-After")); err != nil || n < 1 || n > 15*60 {
		t.Errorf("Retry-After of a 429 = %q", h.Get("Retry-After"))
	}
}

// A user who was deleted cannot log in, even when a live user took the same address and the deleted row is still there.
func TestDeletedUserCannotLogIn(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	old := signed(t, m, "ann@example.com", "the old password 1", true)
	if c, _, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", "the old password 1")); c != 200 {
		t.Fatal(c)
	}
	if _, err := m.pool.Exec(context.Background(), `UPDATE users SET deleted_at = now() WHERE id = $1`, old); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.2:1", cr("ann@example.com", "the old password 1")); c != 401 {
		t.Errorf("a deleted user logged in: %d", c)
	}
	signed(t, m, "ann@example.com", "the new password 2", true) // a live user with the address of the deleted one
	for i := 0; i < 5; i++ {
		if c, _, _ := post(m, "/auth/login", fmt.Sprintf("192.0.2.%d:1", 10+i), cr("ann@example.com", "the old password 1")); c != 401 {
			t.Fatalf("the deleted user's password works again: %d", c)
		}
		if c, _, _ := post(m, "/auth/login", fmt.Sprintf("192.0.2.%d:1", 30+i), cr("ann@example.com", "the new password 2")); c != 200 {
			t.Fatalf("the live user: %d", c)
		}
	}
}

// An address that is not an email is throttled too, or sending garbage would cost a hash each with no limit.
func TestInvalidEmailIsThrottled(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	var n429, n401 int
	for i := 0; i < 60; i++ {
		switch c, _, _ := post(m, "/auth/login", "192.0.2.50:1", cr(fmt.Sprintf("not an email %d", i), goodPassword)); c {
		case 401:
			n401++
		case 429:
			n429++
		default:
			t.Fatalf("attempt %d: %d", i, c)
		}
	}
	if n401 != 50 || n429 != 10 {
		t.Errorf("401 %d, 429 %d: the address key allows 50", n401, n429)
	}
	// the same garbage again and again is stopped by the pair key too
	var last int
	for i := 0; i < 8; i++ {
		last, _, _ = post(m, "/auth/login", "192.0.2.51:1", cr("not an email", goodPassword))
	}
	if last != 429 {
		t.Errorf("one invalid address 8 times: %d", last)
	}
}

// serializable runs again after 40001 and 40P01 (while the time budget lasts) and once after 23505 and 23P01, not after anything else, and returns the last error.
func TestSerializableRetries(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	pgErr := func(code string) error { return &pgconn.PgError{Code: code} }
	for _, tc := range []struct {
		name  string
		code  string
		fails int // how many calls fail before one succeeds
		calls int
		err   bool
	}{
		{"serialization failure", "40001", 3, 4, false},
		{"deadlock", "40P01", 3, 4, false},
		{"a unique violation once", "23505", 1, 2, false},
		{"an exclusion violation once", "23P01", 1, 2, false},
		{"a unique violation that stays: one retry only", "23505", 100, 2, true},
		{"no retry for a foreign key violation", "23503", 1, 1, true},
		{"no retry for a refusal", "23514", 1, 1, true},
		{"more than ten runs are made", "40001", 25, 26, false},
	} {
		calls := 0
		err := m.serializable(context.Background(), false, func(pgx.Tx) error {
			calls++
			if calls <= tc.fails {
				return pgErr(tc.code)
			}
			return nil
		})
		if calls != tc.calls || (err != nil) != tc.err {
			t.Errorf("%s: %d calls (want %d), err %v", tc.name, calls, tc.calls, err)
		}
		var pg *pgconn.PgError
		if tc.err && !errors.As(err, &pg) {
			t.Errorf("%s: the error is %v", tc.name, err)
		}
		// only the end of the budget is the module's contention error (TestSerializableEndsInContentionAtTheBudget)
		if errors.Is(err, errContention) {
			t.Errorf("%s: %v is errContention", tc.name, err)
		}
	}
}

// A transaction that is never serialized ends in errContention (with PostgreSQL's error inside) when the 2 s budget is spent, as the core's
// write returns model.ErrContention: not before, not much after; the deadline of the request cuts it short, and a cancelled request is its
// own error.
func TestSerializableEndsInContentionAtTheBudget(t *testing.T) {
	m := newModule(t, newDB(t, nil), nil)
	never := func(calls *int) func(pgx.Tx) error {
		return func(pgx.Tx) error { *calls++; return &pgconn.PgError{Code: "40P01"} }
	}
	calls := 0
	start := time.Now()
	err := m.serializable(context.Background(), false, never(&calls))
	took := time.Since(start)
	var pg *pgconn.PgError
	if !errors.Is(err, errContention) || !errors.As(err, &pg) || pg.Code != "40P01" {
		t.Fatalf("err %v, want errContention with the deadlock inside", err)
	}
	if took < 1800*time.Millisecond || took > 3*time.Second || calls < 20 {
		t.Errorf("gave up after %v and %d calls; the budget is 2s", took, calls)
	}

	// The deadline of the request, put inside the transaction so that the answer does not depend on timing (a deadline that falls inside
	// BEGIN or inside the pause is the deadline's own error): the third run waits for it and clashes after it. Two clashes before are run again.
	calls = 0
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start = time.Now()
	err = m.serializable(ctx, false, func(pgx.Tx) error {
		if calls++; calls == 3 {
			<-ctx.Done()
		}
		return &pgconn.PgError{Code: "40P01"}
	})
	took = time.Since(start)
	if !errors.Is(err, errContention) || errors.Is(err, context.DeadlineExceeded) || calls != 3 {
		t.Errorf("at the deadline: %d calls, err %v; want 3 calls and errContention, not the deadline's error", calls, err)
	}
	if took < 300*time.Millisecond || took > time.Second {
		t.Errorf("gave up after %v; the deadline is 300ms and the budget 2s", took)
	}

	// A deadline that is over before the first run is the deadline's own error, and no run starts.
	calls = 0
	past, cancelPast := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelPast()
	err = m.serializable(past, false, func(pgx.Tx) error {
		calls++
		return &pgconn.PgError{Code: "40P01"}
	})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errContention) || calls != 0 {
		t.Errorf("a deadline already past: %d calls, err %v; want none and the deadline's error", calls, err)
	}

	// A cancelled request is its own error.
	calls = 0
	ctx, cancel = context.WithCancel(context.Background())
	err = m.serializable(ctx, false, func(pgx.Tx) error {
		if calls++; calls == 3 {
			cancel()
		}
		return &pgconn.PgError{Code: "40P01"}
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, errContention) || calls != 3 {
		t.Errorf("a cancelled request: %d calls, err %v; want 3 calls and context.Canceled", calls, err)
	}
}

// A backend that dies after the last statement and before COMMIT leaves the outcome unknown: serializable says so and runs fn once, as the core's
// write does (it was a plain connection error, which no retry rule matched, but nothing named it).
func TestSerializableLostCommitIsOutcomeUnknown(t *testing.T) {
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	runs := 0
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		runs++
		var pid int
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
			return err
		}
		for { // the signal is asynchronous: wait until the backend is gone
			var n int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	if !errors.Is(err, errOutcomeUnknown) || errors.Is(err, errContention) || runs != 1 {
		t.Fatalf("a backend killed before COMMIT: %v after %d runs, want errOutcomeUnknown and one run", err, runs)
	}
	// a context that is done before COMMIT was sent is the request ending, not an unknown outcome
	cctx, stop := context.WithCancel(context.Background())
	err = m.serializable(cctx, false, func(pgx.Tx) error { stop(); return nil })
	if errors.Is(err, errOutcomeUnknown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("a context done before COMMIT: %v", err)
	}
}

// What the module does not do (docs/identity.md): it writes users with its own SQL, which knows only the columns of the module's User. An
// app that adds a column that is NOT NULL and has no default (a required z0 field) to it makes every signup and CreateUser fail, as a 503,
// until the column has a default.
func TestARequiredFieldOfTheAppBreaksSignupUntilItHasADefault(t *testing.T) {
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `ALTER TABLE users ADD COLUMN display_name text NOT NULL DEFAULT 'x'; ALTER TABLE users ALTER COLUMN display_name DROP DEFAULT`); err != nil {
		t.Fatal(err)
	}
	body := cr("ann@example.com", goodPassword)
	if c, b, _ := post(m, "/auth/signup", "192.0.2.1:1", body); c != 503 {
		t.Errorf("signup with a required field of the app: %d %s, want 503", c, b)
	}
	if _, err := m.CreateUser(ctx, "bob@example.com", false); err == nil {
		t.Error("CreateUser with a required field of the app succeeded")
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE users ALTER COLUMN display_name SET DEFAULT ''`); err != nil {
		t.Fatal(err)
	}
	if c, b, _ := post(m, "/auth/signup", "192.0.2.2:1", body); c != 202 {
		t.Errorf("signup once the field has a default: %d %s, want 202", c, b)
	}
	if _, err := m.CreateUser(ctx, "bob@example.com", false); err != nil {
		t.Errorf("CreateUser once the field has a default: %v", err)
	}
}

// deferredTrigger makes the deferred constraint trigger "zz_deferred" on table, which runs body (plpgsql) for every inserted row at COMMIT:
// the place where PostgreSQL raises a serialization failure, and where a connection that dies leaves the outcome unknown.
func deferredTrigger(t *testing.T, pool *pgxpool.Pool, table, body string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `CREATE SEQUENCE zz_runs;
		CREATE FUNCTION zz_fn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN `+body+` RETURN NULL; END $$;
		CREATE CONSTRAINT TRIGGER zz_deferred AFTER INSERT ON `+table+` DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION zz_fn()`); err != nil {
		t.Fatal(err)
	}
}

const (
	raise40001 = `RAISE EXCEPTION 'serialization' USING ERRCODE = '40001';`
	killSelf   = `PERFORM pg_terminate_backend(pg_backend_pid()); PERFORM pg_sleep(5);`
)

// A serialization failure raised at COMMIT (where SSI raises it) is run again; a persistent one ends as errContention. A guard that took the
// error of COMMIT for a lost connection would run fn once and call the outcome unknown.
func TestSerializableRetriesA40001RaisedAtCommit(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body string
		runs int
		ok   bool
	}{
		"once":       {`IF nextval('zz_runs') = 1 THEN ` + raise40001 + ` END IF;`, 2, true},
		"persistent": {raise40001, 0, false}, // 0: run until the budget is spent
	} {
		t.Run(name, func(t *testing.T) {
			pool := newDB(t, nil)
			m := newModule(t, pool, nil)
			if _, err := pool.Exec(context.Background(), `CREATE TABLE zz_t (x int)`); err != nil {
				t.Fatal(err)
			}
			deferredTrigger(t, pool, "zz_t", tc.body)
			runs := 0
			err := m.serializable(context.Background(), false, func(tx pgx.Tx) error {
				runs++
				_, e := tx.Exec(context.Background(), `INSERT INTO zz_t VALUES (1)`)
				return e
			})
			if (tc.runs != 0 && runs != tc.runs) || (tc.runs == 0 && runs < 20) || (err == nil) != tc.ok || errors.Is(err, errOutcomeUnknown) || errors.Is(err, errContention) == tc.ok {
				t.Errorf("%d runs (want %d; 0 is at least 20), error %v", runs, tc.runs, err)
			}
		})
	}
}

// The answer for a write that ran out of tries is core's 409 contention, and for a COMMIT whose answer was lost core's 503 outcome_unknown
// with no Retry-After (a client that retries blindly may write twice); any other database failure stays 503 unavailable.
func TestABusyWriteAnswersAsCoreDoes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
		retry  bool
	}{
		"contention":      {raise40001, 409, "contention", false},
		"outcome unknown": {killSelf, 503, "outcome_unknown", false},
	} {
		t.Run(name, func(t *testing.T) {
			pool := newDB(t, nil)
			m := newModule(t, pool, nil)
			deferredTrigger(t, pool, "users", tc.body)
			c, b, h := post(m, "/auth/signup", "192.0.2.1:1", cr("ann@example.com", goodPassword))
			if c != tc.status || !strings.Contains(b, `"code":"`+tc.code+`"`) || (h.Get("Retry-After") != "") != tc.retry {
				t.Errorf("signup: %d %s %v, want %d %s", c, b, h, tc.status, tc.code)
			}
		})
	}
}

// Close returns only when the pruning goroutine has ended, and is safe to call twice.
func TestCloseWaitsForThePruner(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	for i := 0; i < 20; i++ {
		m, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		m.Close()
		select {
		case <-m.done:
		default:
			t.Fatal("Close returned before the pruning goroutine ended")
		}
		m.Close()
	}
}
