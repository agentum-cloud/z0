// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// W6-AF1 (z0-laws CredTx) through the app: the rest of the Go-must list is credtx_test.go.

// loginCode posts a password login to the rig's server and returns its status (0 when the request failed): no t, for a goroutine.
func loginCode(base, email, password string) int {
	req, err := http.NewRequest("POST", base+"/auth/login", strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`))
	if err != nil {
		return 0
	}
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

// T1 (probe RACE-1, CredTx.checked_before_cut_issues_nothing): a password login held between its check and its issue (the table sessions held in
// SHARE mode: it waits at the record of its session) while POST /users/{id}/change_password commits answers 401, and no token, browser session or
// pending step of the user comes from it. The old password then answers 401 and the new one 200.
func TestAPasswordLoginHeldAcrossAChangeIssuesNothing(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	ctx := context.Background()
	var family string
	if err := r.pool.QueryRow(ctx, `SELECT family FROM token WHERE digest = $1`, z0.DigestOf(access)).Scan(&family); err != nil {
		t.Fatal(err)
	}
	hold, err := r.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Rollback(ctx) })
	if _, err := hold.Exec(ctx, `LOCK TABLE sessions IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	r.sql(t, `DELETE FROM attempt`)
	done := make(chan int, 1)
	go func() { done <- loginCode(r.srv.URL, "ann@example.com", "correct horse battery") }()
	for end := time.Now().Add(pgtest.Patience); r.count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) != 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the login never reached the record of its session")
		}
	}
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/change_password", access, `{"new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change while the login is held: %d %v", c, out)
	}
	_ = hold.Rollback(ctx)
	select {
	case c := <-done:
		if c != 401 {
			t.Errorf("the login held across the change: %d, want 401", c)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("the login never ended")
	}
	var rows, records int
	if err := r.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM token WHERE actor_id = $1 AND family <> $2), (SELECT count(*) FROM sessions WHERE user_id = $1 AND id::text <> $2)`,
		id, family).Scan(&rows, &records); err != nil || rows != 0 || records != 0 {
		t.Errorf("the login held across the change made %d token rows and %d session records (%v)", rows, records, err)
	}
	r.sql(t, `DELETE FROM attempt`)
	if c := loginCode(r.srv.URL, "ann@example.com", "correct horse battery"); c != 401 {
		t.Errorf("the old password after the change: %d", c)
	}
	if c := loginCode(r.srv.URL, "ann@example.com", "a brand new password"); c != 200 {
		t.Errorf("the new password: %d", c)
	}
}

// Go-must 4 (CredTx: a pending step is a licensed row, ended by the cut): a password change between a login's pending step and its completion
// ends the step, so the completion with a right code answers 401 and issues nothing.
func TestAChangeBetweenAPendingStepAndItsCompletionIssuesNothing(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.midStep(t)
	pending := r.password(t)
	access := s(r.second(t, r.password(t), "recovery_code", r.codes[0], 200), "access_token") // a change of a user with a factor needs a login that used it
	r.pw = "a brand new password"
	if c, out, _ := r.do(t, "POST", "/users/"+r.id+"/change_password", access, `{"new":"`+r.pw+`"}`); c != 204 {
		t.Fatalf("the change: %d %v", c, out)
	}
	before := r.pairs(t)
	r.second(t, pending, "code", r.code(t, r.secret, 0), 401)
	if n := r.pairs(t); n != before {
		t.Errorf("the completion of a step made before the change issued %d rows", n-before)
	}
}
