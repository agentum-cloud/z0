// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"

	"github.com/agentum-cloud/z0/contrib/identity"
)

type inbox chan mail.Message

// send keeps every message but the notices of recovery codes, one of which comes beside that of each first factor, in either order: [tokRig.toldOfCodes] reads them
// where a test asks for it.
func (i inbox) send(_ context.Context, m mail.Message) error {
	if m.Purpose != identity.PurposeRecoveryCodesMade && m.Purpose != identity.PurposeRecoveryCodesRenewed {
		i <- m
	}
	return nil
}

func (i inbox) next(t *testing.T) mail.Message {
	t.Helper()
	select {
	case m := <-i:
		return m
	case <-time.After(pgtest.Patience): // the mail comes by the outbox and a flow run: a loaded gate takes more than 3 s
		t.Fatal("no message was sent")
		return mail.Message{}
	}
}

func (i inbox) none(t *testing.T, why string) {
	t.Helper()
	select {
	case m := <-i:
		t.Errorf("%s: a message was sent: %s", why, m.Purpose)
	case <-time.After(200 * time.Millisecond):
	}
}

// stale makes every token of the user look like a login of an hour ago.
func (r *tokRig) stale(t *testing.T, id string) {
	t.Helper()
	if _, err := r.pool.Exec(context.Background(), `UPDATE token SET auth_time = now() - interval '1 hour' WHERE actor_id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

// A password change needs the current password or a login within 10 minutes; it revokes the other sessions and keeps the caller's family;
// it is a credential change (Accounts.lean credReset), so the keys made before it end at the change; a key and a refresh token cannot change
// it; the user is told.
func TestPasswordChange(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "ann@example.com")
	<-mails // the mail of the signup
	access, refresh := s(tk, "access_token"), s(tk, "refresh_token")
	_, other := r.do2(t, "ann@example.com") // a second session
	key := s(r.mint(t, access, `{"name":"k","kind":"agent","scopes":["notes:read","users:read"],"audience":["`+resource+`"]}`, 201), "key")

	body := func(cur, nw string) string { return `{"current":"` + cur + `","new":"` + nw + `"}` }
	const newPw = "a brand new password"
	for _, bad := range []string{`{"new":"short"}`, `{"new":"password1"}`, `{"new":"ééééééé"}`, `{"new":"` + strings.Repeat("x", 1025) + `"}`, `{}`, `{"new":"` + newPw + `","x":1}`, `[]`} {
		if c, out, _ := r.do(t, "POST", "/auth/password", access, bad); c != 400 {
			t.Errorf("%.40s: %d %v", bad, c, out)
		}
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", key, body("", newPw)); c != 403 {
		t.Errorf("a key: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "POST", "/auth/password", refresh, body("", newPw)); c != 401 {
		t.Errorf("a refresh token: %d", c)
	}
	if c, _, _ := r.do(t, "POST", "/auth/password", "", body("", newPw)); c != 401 {
		t.Errorf("no token: %d", c)
	}
	if c, _, h := r.do(t, "GET", "/users/"+id+"/change_password", access, ""); c != 405 || h.Get("Allow") != "POST" { // the route itself: the new path, not the shim
		t.Errorf("GET: %d %v", c, h)
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", access, body("wrong password!", newPw)); c != 403 || s(out, "code") != "invalid_credentials" {
		t.Errorf("a wrong current password: %d %v", c, out)
	}
	mails.none(t, "refused changes")

	// stale login: the current password is needed
	r.stale(t, id)
	if c, out, h := r.do(t, "POST", "/auth/password", access, body("", newPw)); c != 401 || s(out, "code") != "insufficient_user_authentication" || !strings.Contains(h.Get("WWW-Authenticate"), "insufficient_user_authentication") {
		t.Errorf("stale without current: %d %v %v", c, out, h)
	}
	if c, _, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+refresh); c != 200 {
		t.Fatalf("refresh: %d", c)
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", access, body("correct horse battery", newPw)); c != 204 {
		t.Fatalf("stale with the current password: %d %v", c, out)
	}
	if m := mails.next(t); m.Purpose != identity.PurposePasswordChanged || m.To != "ann@example.com" || m.Code != "" {
		t.Errorf("message: %+v", m)
	}
	// the other session is revoked and the key made before the change ends with it (credentials_changed_at cuts keys); this session is not
	if c, _, _ := r.do(t, "GET", "/users/"+id, other, ""); c != 401 {
		t.Errorf("the other session after a change: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, key, ""); c != 401 {
		t.Errorf("the key made before the change: %d, want 401", c)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+id, access, ""); c != 200 {
		t.Errorf("this session after a change: %d", c)
	}
	if c, _, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`); c != 401 {
		t.Errorf("the old password after a change: %d", c)
	}
	if c, _, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"`+newPw+`"}`); c != 200 {
		t.Errorf("the new password: %d", c)
	}
}

// do2 logs in again and returns the answer; a second session of the user.
func (r *tokRig) do2(t *testing.T, email string) (int, string) {
	t.Helper()
	identity.PastMarks(t, r.pool)
	c, tk, _ := r.do(t, "POST", "/auth/login", "", `{"email":"`+email+`","password":"correct horse battery"}`)
	if c != 200 {
		t.Fatal(c, tk)
	}
	return c, s(tk, "access_token")
}

// A change of password takes the user's row before it writes, as a proof does: without that the two can deadlock on each other.
func TestPasswordChangeTakesTheUserFirst(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, nil)
	id, tk := r.user(t, "eve@example.com")
	release := identity.HoldPasswordRow(t, r.pool, id)
	done := make(chan int, 1)
	go func() {
		c, _, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"new":"a brand new password"}`)
		done <- c
	}()
	identity.WaitForLocks(t, r.pool, 1)
	var free int
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM (SELECT FROM users WHERE id = $1 FOR NO KEY UPDATE SKIP LOCKED) f`, id).Scan(&free); err != nil || free != 0 {
		t.Errorf("the user's row while the change waits: %d free %v", free, err)
	}
	release()
	if c := <-done; c != 204 {
		t.Errorf("the change: %d", c)
	}
}

// The lock of a verify tells nothing about who is known (ASVS V6.3.8): while another writer holds the user's row, a guess that cannot be
// judged (another address, 3 guesses spent, used, expired, the asking session revoked) answers at once, as one at a challenge of no user
// does; and a live change to a taken address waits as one to a free address does.
func TestVerifyLockTellsNothing(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	ctx := context.Background()
	id, tk := r.user(t, "eve@example.com")
	r.user(t, "taken@example.com")
	<-mails // the signups' mails
	<-mails
	ask := func(path, token, body string) string {
		c, out, _ := r.do(t, "POST", path, token, body)
		if c != 202 {
			t.Fatalf("%s: %d %v", path, c, out)
		}
		return s(out, "challenge")
	}
	reset := ask("/auth/otp", "", `{"email":"eve@example.com","purpose":"reset"}`)
	free := ask("/auth/email", s(tk, "access_token"), `{"email":"new@example.com"}`)
	taken := ask("/auth/email", s(tk, "access_token"), `{"email":"taken@example.com"}`)
	exec := func(sql string, args ...any) {
		if _, err := r.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	hold := func() (release func()) {
		tx, err := r.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		release = func() { _ = tx.Rollback(ctx) }
		t.Cleanup(release)
		if _, err := tx.Exec(ctx, `SELECT FROM users WHERE id = $1 FOR NO KEY UPDATE`, id); err != nil {
			t.Fatal(err)
		}
		return release
	}
	guess := func(ch, email, purpose string) chan int {
		pw := ""
		if purpose == "reset" {
			pw = "a brand new password"
		}
		done := make(chan int, 1)
		go func() {
			c, _ := r.prove(t, ch, email, purpose, "00000000", pw) // a right code is 1 in 10^8
			done <- c
		}()
		return done
	}
	atOnce := func(what, ch, email, purpose string) {
		release := hold()
		defer release()
		select {
		case c := <-guess(ch, email, purpose):
			if c != 401 {
				t.Errorf("%s: %d", what, c)
			}
		case <-time.After(pgtest.Patience):
			t.Errorf("%s: waits for the user's row", what)
		}
	}
	atOnce("another address", reset, "bob@example.com", "reset")
	for what, set := range map[string]string{
		"3 guesses spent": `attempts = 3`,
		"used":            `used_at = now()`,
		"expired":         `expires_at = now() - interval '1 second'`,
	} {
		exec(`UPDATE otp SET attempts = 0, used_at = NULL, expires_at = now() + interval '1 hour' WHERE purpose = 'reset'`)
		exec(`UPDATE otp SET ` + set + ` WHERE purpose = 'reset'`)
		atOnce(what, reset, "eve@example.com", "reset")
	}

	for ch, email := range map[string]string{free: "new@example.com", taken: "taken@example.com"} {
		release := hold()
		done := guess(ch, email, "change")
		identity.WaitForLocks(t, r.pool, 1)
		release()
		if got := <-done; got != 401 {
			t.Errorf("a change to %s: %d", email, got)
		}
	}

	exec(`UPDATE token SET deleted_at = now() WHERE actor_id = $1`, id)
	atOnce("a change of a revoked session", free, "new@example.com", "change")
}

// A fresh login needs no current password; a user with no password (the pre-hijack rule cleared it) sets one that way and only that way.
func TestPasswordChangeFreshAndNoPassword(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, nil)
	id, tk := r.user(t, "bob@example.com")
	access := s(tk, "access_token")
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"new":"first new password"}`); c != 204 {
		t.Fatalf("fresh, no current: %d %v", c, out)
	}
	if _, err := r.pool.Exec(context.Background(), `DELETE FROM password WHERE user_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"current":"first new password","new":"second new password"}`); c != 403 {
		t.Errorf("a current password that does not exist: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"new":"second new password"}`); c != 204 {
		t.Fatalf("no password, fresh: %d %v", c, out)
	}
	r.stale(t, id)
	if c, _, _ := r.do(t, "POST", "/auth/password", access, `{"new":"third new password"}`); c != 401 {
		t.Errorf("no password, stale: %d", c)
	}
	if c, _, _ := r.do(t, "POST", "/auth/login", "", `{"email":"bob@example.com","password":"second new password"}`); c != 200 {
		t.Errorf("login with the password set by a fresh login: %d", c)
	}
}

// A revoked token cannot change anything; the throttle stops guesses of the current password.
func TestPasswordChangeRevokedAndThrottled(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, nil)
	_, tk := r.user(t, "cy@example.com")
	access := s(tk, "access_token")
	for i := 0; i < 5; i++ {
		if c, _, _ := r.do(t, "POST", "/auth/password", access, `{"current":"not the password","new":"a brand new password"}`); c != 403 {
			t.Fatalf("guess %d: %d", i, c)
		}
	}
	if c, _, h := r.do(t, "POST", "/auth/password", access, `{"current":"correct horse battery","new":"a brand new password"}`); c != 429 || h.Get("Retry-After") == "" {
		t.Errorf("past the limit even the right current password waits: %d", c)
	}
	r2 := newMailRig(t, nil)
	_, tk2 := r2.user(t, "di@example.com")
	a2 := s(tk2, "access_token")
	r2.do(t, "POST", "/auth/revoke", "", "token="+a2)
	if c, _, _ := r2.do(t, "POST", "/auth/password", a2, `{"new":"a brand new password"}`); c != 401 {
		t.Errorf("a revoked token: %d", c)
	}
}

var codeRe = regexp.MustCompile(`^[0-9]{8}$`)

// POST /email sends a verify code to the NEW address and answers the same for a free and a taken one; a key, a stale login with no
// current password and a refused address change nothing and send nothing. The code of the free one then changes the address.
func TestEmailChangeStarts(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "eve@example.com")
	r.user(t, "taken@example.com")
	<-mails // the signups' mails
	<-mails
	access := s(tk, "access_token")
	key := s(r.mint(t, access, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")

	c1, free, _ := r.do(t, "POST", "/auth/email", access, `{"email":"New@Example.com"}`)
	m := mails.next(t)
	if c1 != 202 || m.To != "New@Example.com" || m.Purpose != identity.PurposeChange || !codeRe.MatchString(m.Code) {
		t.Fatalf("free: %d %v %+v", c1, free, m)
	}
	c2, taken, _ := r.do(t, "POST", "/auth/email", access, `{"email":"taken@example.com"}`)
	mails.none(t, "a taken address")
	if c2 != 202 || len(s(taken, "challenge")) != 43 || taken["expires_in"] != free["expires_in"] || len(taken) != len(free) {
		t.Errorf("taken: %d %v, free: %v", c2, taken, free)
	}
	var withUser, noUser int
	_ = r.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE user_id = $1), count(*) FILTER (WHERE user_id IS NULL) FROM otp WHERE purpose = 'change'`, id).Scan(&withUser, &noUser)
	if withUser != 1 || noUser != 1 {
		t.Errorf("rows for the user %d, with no user %d", withUser, noUser)
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE purpose = 'change' AND email = 'new@example.com'`); n != 1 { // as core keeps an Email; the mail went to the typed one
		t.Errorf("%d codes of the change keep the new address as its key, want 1", n)
	}
	if c, _, _ := r.do(t, "POST", "/auth/email", key, `{"email":"k@example.com"}`); c != 403 {
		t.Errorf("a key: %d", c)
	}
	for _, bad := range []string{`{"email":"nope"}`, `{}`, `{"email":"a@b.co","x":1}`} {
		if c, _, _ := r.do(t, "POST", "/auth/email", access, bad); c != 400 {
			t.Errorf("%s: %d", bad, c)
		}
	}
	r.stale(t, id)
	if c, out, _ := r.do(t, "POST", "/auth/email", access, `{"email":"late@example.com"}`); c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("stale: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/auth/email", access, `{"email":"late@example.com","current":"correct horse battery"}`); c != 202 {
		t.Errorf("stale with the current password: %d %v", c, out)
	}
	if m := mails.next(t); m.To != "late@example.com" {
		t.Errorf("%+v", m)
	}
	if c, out, _ := r.do(t, "POST", "/auth/email", access, `{"email":"late2@example.com","current":"wrong password"}`); c != 403 {
		t.Errorf("a wrong current password: %d %v", c, out)
	}
	mails.none(t, "refused changes")
	var email string
	_ = r.pool.QueryRow(context.Background(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email)
	if email != "eve@example.com" {
		t.Errorf("the address changed before the code: %s", email)
	}
	if c, out := r.prove(t, s(free, "challenge"), "new@example.com", "change", m.Code, ""); c != 204 || r.userID(t, "new@example.com") != id {
		t.Errorf("the code of the free address: %d %v, want 204 and the address changed", c, out)
	}
}

// The mail of an address change says what its code is for: its purpose is the word POST /otp/verify takes it with, and a sign-up's stays verify, so
// a transport can write two texts and an app can hand the word of the mail back.
func TestTheMailOfAnAddressChangeSaysChange(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "gus@example.com")
	if m := mails.next(t); m.Purpose != "verify" || m.Code == "" {
		t.Errorf("the mail of a sign-up: %+v, want a code of the purpose verify", m)
	}
	c, out, _ := r.do(t, "POST", "/users/"+id+"/request_email_change", s(tk, "access_token"), `{"email":"gus2@example.com"}`)
	m := mails.next(t)
	if c != 202 || m.To != "gus2@example.com" || m.Purpose != "change" || !codeRe.MatchString(m.Code) {
		t.Fatalf("the mail of a change: %d %v %+v, want a code of the purpose change", c, out, m)
	}
	if c, out := r.prove(t, s(out, "challenge"), m.To, m.Purpose, m.Code, ""); c != 204 || r.userID(t, m.To) != id {
		t.Errorf("the code with the purpose of its mail: %d %v, want 204 and the address changed", c, out)
	}
}

// The send of a code to one address is throttled whoever asks: six users from one address ask for a code to the same new address.
func TestEmailChangeSendsAreThrottled(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, nil)
	var got []int
	for i := 0; i < 6; i++ {
		_, tk := r.user(t, "u"+string(rune('a'+i))+"@example.com")
		c, _, _ := r.do(t, "POST", "/auth/email", s(tk, "access_token"), `{"email":"target@example.com"}`)
		got = append(got, c)
	}
	if got[4] != 202 || got[5] != 429 {
		t.Errorf("%v", got)
	}
}

// A change of password ends the open challenges of the user; a change of address records the session that asked for it.
func TestPasswordChangeEndsOpenChallenges(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, nil)
	id, tk := r.user(t, "fay@example.com")
	access := s(tk, "access_token")
	if c, _, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"fay@example.com","purpose":"reset"}`); c != 202 {
		t.Fatal(c)
	}
	if c, _, _ := r.do(t, "POST", "/auth/email", access, `{"email":"fay2@example.com"}`); c != 202 {
		t.Fatal(c)
	}
	var fam, tokFam string
	if err := r.pool.QueryRow(context.Background(), `SELECT o.family, t.family FROM otp o, token t
		WHERE o.purpose = 'change' AND o.user_id = $1 AND t.actor_id = $1 AND t.kind = 'access'`, id).Scan(&fam, &tokFam); err != nil || fam != tokFam {
		t.Errorf("the family of a change: %q, the session's %q: %v", fam, tokFam, err)
	}
	if r.count(t, `SELECT count(*) FROM otp WHERE used_at IS NULL AND user_id IS NOT NULL`) != 3 {
		t.Fatal("expected the signup, reset and change challenges")
	}
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"new":"a brand new password"}`); c != 204 {
		t.Fatal(c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE used_at IS NULL AND user_id IS NOT NULL`); n != 0 {
		t.Errorf("%d open challenges after a change of password", n)
	}
}

// A wrong and a right current password of a change are each recorded (ASVS V16.3.1), never the password. Not parallel: it reads the
// default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheCurrentPasswordOfAChangeIsLogged_Spec_ASVS_16_3_1(t *testing.T) {
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const wrong, next, oldPw = "not the password at all", "a brand new password", "correct horse battery"
	for current, want := range map[string]int{wrong: 403, oldPw: 204} {
		if c, out, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"current":"`+current+`","new":"`+next+`"}`); c != want {
			t.Fatalf("%d, want %d: %v", c, want, out)
		}
	}
	log := buf.String()
	for _, outcome := range []string{"refused", "ok"} {
		if !strings.Contains(log, "event=reauth outcome="+outcome+" address=127.0.0.1 user="+id+" kind=password") {
			t.Errorf("no %s record in:\n%s", outcome, log)
		}
	}
	if strings.Contains(log, wrong) || strings.Contains(log, oldPw) {
		t.Errorf("a password is logged:\n%s", log)
	}
}
