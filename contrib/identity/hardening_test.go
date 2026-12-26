// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The body of a route: at most 16 KiB, one JSON object, no unknown field, nothing after it. Every refusal is a problem+json that is not
// cached, with the status and the code the core gives the same fault (413 body_too_large, 400 invalid_body, 400 invalid_record). Each
// body would be a 200 or a 202 for a good user if the rule were missing.
func TestBodyRules(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// A sign-up and CreateUser write through the engine, which knows the columns of the User the app declares. An app whose table has a column that
// is NOT NULL and has no default and that User does not declare cannot create a user at all: the app refuses to start, naming the column (it was
// a 503 at every sign-up before), until the field is declared or the column has a default.
func TestARequiredFieldOfTheAppBreaksSignupUntilItHasADefault(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a column
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `ALTER TABLE users ADD COLUMN display_name text NOT NULL DEFAULT 'x'; ALTER TABLE users ALTER COLUMN display_name DROP DEFAULT`); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if v := fmt.Sprint(recover()); !strings.Contains(v, "display_name") {
				t.Errorf("the app started, or did not name the column: %q", v)
			}
		}()
		served(m)
	}()
	if _, err := pool.Exec(ctx, `ALTER TABLE users ALTER COLUMN display_name SET DEFAULT ''`); err != nil {
		t.Fatal(err)
	}
	body := cr("ann@example.com", goodPassword)
	if c, b, _ := post(m, "/auth/signup", "192.0.2.2:1", body); c != 202 {
		t.Errorf("signup once the field has a default: %d %s, want 202", c, b)
	}
	if _, err := m.CreateUser(appCtx(m), "bob@example.com", false); err != nil {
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
	// slowThen40001 spends the whole 2 s budget in the first try, then fails to serialize: core's 503 timeout.
	slowThen40001 = `PERFORM pg_sleep(2.2); RAISE EXCEPTION 'serialization' USING ERRCODE = '40001';`
)

// The answer for a write that ran out of tries is core's 409 contention, for one whose first try spent the budget core's 503 timeout with its
// Retry-After, and for a COMMIT whose answer was lost core's 503 outcome_unknown with no Retry-After (a client that retries blindly may
// write twice); any other database failure stays 503 unavailable.
func TestABusyWriteAnswersAsCoreDoes(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds triggers
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
		retry  bool
	}{
		"contention":      {raise40001, 409, "contention", false},
		"timeout":         {slowThen40001, 503, "timeout", true}, // the first try spends the 2 s budget: slow, not contended
		"outcome unknown": {killSelf, 503, "outcome_unknown", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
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
		m.Close() // before it is bound there is nothing to stop
		if err := m.bind(z0.Host{}); err != nil || m.pool != pool {
			t.Fatalf("bind: %v; the pool New was given is kept: %v", err, m.pool == pool)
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
