// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Password and email are overrides of the actions change_password and request_email_change of the user (POST /users/{id}/change_password and
// /request_email_change). Every test here calls the new path; none goes through the shim of tokRig.ownRoute.

func poPath(id, action string) string { return "/users/" + id + "/" + action }

// poLog is a log destination the server's goroutines may write to while a test reads it.
type poLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *poLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *poLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// holding lists every table of the app and of the module that has a row whose text holds one of needles.
func (r *tokRig) holding(t *testing.T, needles ...string) (hits []string) {
	t.Helper()
	ctx := context.Background()
	rows, err := r.pool.Query(ctx, `SELECT quote_ident(schemaname) || '.' || quote_ident(tablename) FROM pg_tables WHERE schemaname IN ('public', 'identity')`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	for _, table := range tables {
		for _, n := range needles {
			var c int
			if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` x WHERE strpos(x::text, $1) > 0`, n).Scan(&c); err != nil {
				t.Fatal(err)
			}
			if c > 0 {
				hits = append(hits, table+" holds "+n)
			}
		}
	}
	return hits
}

// hashOf is the stored hash of the password of id.
func (r *tokRig) hashOf(t *testing.T, id string) string {
	t.Helper()
	var h string
	if err := r.pool.QueryRow(context.Background(), `SELECT hash FROM password WHERE user_id = $1`, id).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// The passwords of a change (the current, the new, a wrong one, one refused for its size) are in no table (the record, the outbox, the audit,
// the challenges), no answer (the 400 and 403 bodies, the headers) and no log line. Not parallel: it reads the
// default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestThePasswordsOfAChangeAreInNoTrace(t *testing.T) {
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	logs := &poLog{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	const first, second, wrong, short = "Zq7-unique-first-pw-C", "Zq7-unique-second-pw-D", "Zq7-unique-wrong-pw-E", "Zq7-sh"
	var seen strings.Builder
	step := func(action, body string, want int, hdr ...string) {
		t.Helper()
		r.sql(t, `DELETE FROM attempt`)
		c, out, h := r.do(t, "POST", poPath(id, action), access, body, hdr...)
		fmt.Fprintf(&seen, "%v %v\n", out, h)
		if c != want {
			t.Fatalf("%s %s: %d %v, want %d", action, body, c, out, want)
		}
	}
	step("change_password", `{"new":"`+first+`"}`, 204)                        // a fresh login: no current
	step("change_password", `{"current":"`+wrong+`","new":"`+second+`"}`, 403) // a wrong current
	step("change_password", `{"current":"`+first+`","new":"`+short+`"}`, 400)  // a new one that is too short
	step("change_password", `{"current":"`+first+`","new":"`+second+`"}`, 204) // the current password
	step("request_email_change", `{"email":"zq7-unique@example.com","current":"`+second+`"}`, 202)
	step("request_email_change", `{"email":"zq7-unique-2@example.com","current":"`+wrong+`"}`, 403)
	for _, secret := range []string{first, second, wrong, short} {
		if strings.Contains(seen.String(), secret) {
			t.Errorf("%s is in an answer", secret)
		}
		if strings.Contains(logs.String(), secret) {
			t.Errorf("%s is in the log", secret)
		}
	}
	if hits := r.holding(t, first, second, wrong, short); len(hits) > 0 {
		t.Errorf("a password is stored: %v", hits)
	}
}

// argon2id runs once for a change whatever the transaction does: it is made before the Do, so the run that the 40001 sends back writes the
// hash of the first. A trigger on the password row records (in notices, which a rollback does not undo) the fingerprint of the hash of each run
// and aborts the first with 40001: two runs wrote the same hash.
func TestThePasswordIsHashedOnceUnderA40001(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	var mu sync.Mutex
	var stamps []int64
	r := buildRig(t, rigSpec{tune: func(cfg *pgxpool.Config) {
		cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
			var f int64
			if _, err := fmt.Sscanf(n.Message, "po_hit %d", &f); err == nil {
				mu.Lock()
				stamps = append(stamps, f)
				mu.Unlock()
			}
		}
	}})
	id, tk := r.user(t, "ann@example.com")
	r.sql(t, `DELETE FROM attempt`)
	r.sql(t, `CREATE SEQUENCE po_hits`)

	r.sql(t, `CREATE FUNCTION po_force_40001() RETURNS trigger LANGUAGE plpgsql AS $$
		DECLARE f bigint := greatest(('x' || substr(md5(NEW.hash), 1, 12))::bit(48)::bigint, 1);
		BEGIN
		  RAISE NOTICE 'po_hit %', f;
		  IF nextval('po_hits') = 1 THEN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END IF;
		  RETURN NEW;
		END $$`)
	r.sql(t, `CREATE TRIGGER po_force_40001 BEFORE INSERT ON password FOR EACH ROW EXECUTE FUNCTION po_force_40001()`)
	before := r.hashOf(t, id)
	if c, out, _ := r.do(t, "POST", poPath(id, "change_password"), s(tk, "access_token"), `{"new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change under a 40001: %d %v", c, out)
	}
	var hits int64
	if err := r.pool.QueryRow(t.Context(), "SELECT last_value FROM po_hits").Scan(&hits); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(stamps) != 2 {
		t.Fatalf("got %d fingerprints, want two", len(stamps))
	}
	first, last := stamps[0], stamps[1]
	if hits != 2 {
		t.Errorf("the transaction ran %d times, want 2 (the forced 40001 and its retry)", hits)
	}
	if first != last || first == 1 {
		t.Errorf("the runs wrote different hashes (%d, %d): the password was hashed again", first, last)
	}
	if after := r.hashOf(t, id); after == before {
		t.Error("the hash is unchanged after the retry")
	}
	if c, _, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"a brand new password"}`); c != 200 {
		t.Errorf("the new password after the retry: %d", c)
	}
}

// A row of the user's table that refuses the action, or no row that lets the module make it, answers 403 and leaves everything: the hash, the other
// sessions, the address, the outbox and the challenges. The refused one has written nothing; when the row is let through, the event carries the person.
func TestARefusedChangeLeavesTheHashAndTheSessions(t *testing.T) {
	t.Parallel()
	r := eventRig(t, &userEvents{}, nil)
	id, access := r.signedUp(t)
	login := `{"email":"` + r.email + `","password":"` + r.pw + `"}`
	_, tk, _ := r.do(t, "POST", "/auth/login", "", login)
	other := s(tk, "access_token")
	hash := r.hashOf(t, id)
	events, otps := len(r.userRows(t)), r.count(t, `SELECT count(*) FROM otp`)
	deny := `{"key":"no-account-changes","when":{"field":"$request.action","in":["change_password","request_email_change"]},"then":{"effect":"deny"}}`
	for _, c := range []struct {
		name string
		rows []string
	}{
		{"a deny row", []string{deny, ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers}},
		{"no row for the action", []string{ownUserRow, moduleWritesUser, moduleReadsUsers}},
	} {
		setTable(t, r.srv.URL, "user", rowsTable("", c.rows...))
		for action, body := range map[string]string{"change_password": `{"current":"` + r.pw + `","new":"a brand new password"}`, "request_email_change": `{"email":"new@example.com","current":"` + r.pw + `"}`} {
			r.sql(t, `DELETE FROM attempt`)
			if code, out, _ := r.do(t, "POST", poPath(id, action), access, body); code != 403 || s(out, "code") != "forbidden" {
				t.Errorf("%s, %s: %d %v", c.name, action, code, out)
			}
		}
		if got := r.hashOf(t, id); got != hash {
			t.Errorf("%s: the hash changed", c.name)
		}
		if code, _, _ := r.do(t, "GET", "/users/"+id, other, ""); code != 200 {
			t.Errorf("%s: the other session ended: %d", c.name, code)
		}
		if n := len(r.userRows(t)); n != events {
			t.Errorf("%s: %d outbox rows of users, were %d", c.name, n, events)
		}
		if n := r.count(t, `SELECT count(*) FROM otp`); n != otps {
			t.Errorf("%s: a challenge was made (%d, were %d)", c.name, n, otps)
		}
	}
	r.mails.none(t, "refused changes")
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers))
	r.sql(t, `DELETE FROM attempt`)
	if code, out, _ := r.do(t, "POST", poPath(id, "change_password"), access, `{"current":"`+r.pw+`","new":"a brand new password"}`); code != 204 {
		t.Fatalf("with the row: %d %v", code, out)
	}
	r.newest(t, events, "patch", id, 3, id)
	if code, _, _ := r.do(t, "GET", "/users/"+id, other, ""); code != 401 {
		t.Errorf("the other session after the change: %d", code)
	}
}

// An override is never replayed, so an Idempotency-Key on it is refused (400 invalid_header) before anything runs: no change, no stored answer.
func TestAnIdempotencyKeyIsRefusedByAPasswordChange(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	hash := r.hashOf(t, id)
	body := `{"current":"correct horse battery","new":"a brand new password"}`
	for _, action := range []string{"change_password", "request_email_change"} {
		b := body
		if action == "request_email_change" {
			b = `{"email":"new@example.com","current":"correct horse battery"}`
		}
		if c, out, _ := r.do(t, "POST", poPath(id, action), s(tk, "access_token"), b, "Idempotency-Key", "po-key-2"); c != 400 || s(out, "code") != "invalid_header" {
			t.Errorf("%s with a key: %d %v, want 400 invalid_header", action, c, out)
		}
	}
	if r.hashOf(t, id) != hash {
		t.Error("a refused request changed the hash")
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE purpose = 'change'`); n != 0 {
		t.Errorf("a refused request made %d challenges", n)
	}
}

// A stolen login ends the other sessions while the person changes the password, at the same time. The two revoke each other's family, so
// exactly one commits (SERIALIZABLE, the token read again inside the Do); the other is refused (401) or aborted, and its token is dead.
func TestAPasswordChangeAgainstEndOtherSessionsOneWins(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, _ := r.user(t, "ann@example.com")
	for round := range 6 {
		r.sql(t, `DELETE FROM attempt`)
		_, a := r.do2(t, "ann@example.com")
		_, b := r.do2(t, "ann@example.com")
		var codes [2]int
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			codes[0], _, _ = r.do(t, "POST", poPath(id, "change_password"), a, `{"new":"correct horse battery"}`)
		}()
		go func() {
			defer wg.Done()
			<-start
			codes[1], _, _ = r.do(t, "POST", poPath(id, "end_other_sessions"), b, "")
		}()
		close(start)
		wg.Wait()
		changed, ended := codes[0] == 204, codes[1] == 200
		if changed == ended {
			t.Fatalf("round %d: the change %d and the end of the others %d: exactly one must commit", round, codes[0], codes[1])
		}
		winner, loser, lost := a, b, codes[1]
		if ended {
			winner, loser, lost = b, a, codes[0]
		}
		if lost != 401 && lost != 409 && lost != 503 {
			t.Errorf("round %d: the loser got %d, want 401 (refused) or an abort", round, lost)
		}
		if c, _, _ := r.do(t, "GET", "/users/"+id, winner, ""); c != 200 {
			t.Errorf("round %d: the winner's session: %d", round, c)
		}
		if c, _, _ := r.do(t, "GET", "/users/"+id, loser, ""); c != 401 {
			t.Errorf("round %d: the loser's session lives: %d", round, c)
		}
	}
}
