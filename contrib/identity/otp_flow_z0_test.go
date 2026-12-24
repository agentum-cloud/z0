// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

func jsonOf(v map[string]string) string { b, _ := json.Marshal(v); return string(b) }

// ask makes a challenge for an address and returns it with the code from the mail.
func (r *tokRig) ask(t *testing.T, mails inbox, email, purpose string) (challenge, code string) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": purpose}))
	if c != 202 {
		t.Fatalf("otp: %d %v", c, out)
	}
	return s(out, "challenge"), mails.next(t).Code
}

// prove is POST /auth/otp/verify; pw is the new password of a reset.
func (r *tokRig) prove(t *testing.T, ch, email, purpose, code, pw string) (int, map[string]any) {
	t.Helper()
	body := map[string]string{"challenge": ch, "email": email, "purpose": purpose, "code": code}
	if pw != "" {
		body["password"] = pw
	}
	c, out, _ := r.do(t, "POST", "/auth/otp/verify", "", jsonOf(body))
	return c, out
}

func (r *tokRig) login(t *testing.T, email, pw string) (int, map[string]any) {
	t.Helper()
	identity.PastMarks(t, r.pool)
	c, out, _ := r.do(t, "POST", "/auth/login", "", jsonOf(map[string]string{"email": email, "password": pw}))
	return c, out
}

// alive says a token still opens the record of the user.
func (r *tokRig) alive(t *testing.T, id, token string) bool {
	t.Helper()
	c, _, _ := r.do(t, "GET", "/users/"+id, token, "")
	return c == 200
}

// signs up an address with a password the way a stranger can: the answer holds the challenge, the mail goes to the address.
func (r *tokRig) signup(t *testing.T, mails inbox, email, pw string) (challenge, code string) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/auth/signup", "", jsonOf(map[string]string{"email": email, "password": pw}))
	if c != 202 {
		t.Fatalf("signup: %d %v", c, out)
	}
	return s(out, "challenge"), mails.next(t).Code
}

func (r *tokRig) userID(t *testing.T, email string) (id string) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email_key = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// The honest sign-up: the code of the mail verifies the address and answers a login; the password of the sign-up works.
func TestHonestSignupThenVerify(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	ch, code := r.signup(t, mails, "ann@example.com", "my own password 1")
	if c, _ := r.login(t, "ann@example.com", "my own password 1"); c != 401 {
		t.Errorf("login before the proof: %d", c)
	}
	c, out := r.prove(t, ch, "ann@example.com", "verify", code, "")
	if c != 200 || s(out, "access_token") == "" || s(out, "refresh_token") == "" {
		t.Fatalf("verify: %d %v", c, out)
	}
	id := r.userID(t, "ann@example.com")
	if !r.alive(t, id, s(out, "access_token")) {
		t.Error("the token of the proof does not work")
	}
	if c, _ := r.login(t, "ann@example.com", "my own password 1"); c != 200 {
		t.Errorf("the password of the sign-up after its proof: %d", c)
	}
}

// A reset: new password, address verified, every token and key of before dead, every other open code ended, a login of its own.
func TestResetEndsEverythingOfBefore(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "ann@example.com")
	<-mails
	access := s(tk, "access_token")
	key := s(r.mint(t, access, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")
	ch, code := r.ask(t, mails, "ann@example.com", "reset")
	ch2, code2 := r.ask(t, mails, "ann@example.com", "reset")
	c, out := r.prove(t, ch, "ann@example.com", "reset", code, "a brand new password")
	if c != 200 || s(out, "access_token") == "" {
		t.Fatalf("reset: %d %v", c, out)
	}
	for name, tok := range map[string]string{"the access token": access, "the key": key, "the refresh token": s(tk, "refresh_token")} {
		if r.alive(t, id, tok) {
			t.Errorf("%s of before still works", name)
		}
	}
	if !r.alive(t, id, s(out, "access_token")) {
		t.Error("the new session does not work")
	}
	if c, _ := r.login(t, "ann@example.com", "correct horse battery"); c != 401 {
		t.Errorf("the old password: %d", c)
	}
	if c, _ := r.login(t, "ann@example.com", "a brand new password"); c != 200 {
		t.Errorf("the new password: %d", c)
	}
	if c, _ := r.prove(t, ch2, "ann@example.com", "reset", code2, "a second new password"); c != 401 {
		t.Errorf("another open code after a reset: %d", c)
	}
	// a user the application made, never verified, has no password: a reset sets one and verifies the address
	if _, err := r.pool.Exec(context.Background(), `UPDATE users SET email_verified_at = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	ch3, code3 := r.ask(t, mails, "ann@example.com", "reset")
	if c, _ := r.prove(t, ch3, "ann@example.com", "reset", code3, "a third new password"); c != 200 {
		t.Errorf("a reset of an unverified user: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_verified_at IS NOT NULL`); n != 1 {
		t.Errorf("verified users: %d", n)
	}
}

// The pre-hijack: a stranger signs up with the address of the owner and a password of their own. The owner proves the address through
// a code of their own: the stranger's password and tokens die, and the stranger's challenge is not completed by the owner's code.
func TestPreHijackIsCleared(t *testing.T) {
	t.Parallel()
	for _, allow := range []bool{false, true} {
		mails := make(inbox, 20)
		r := newCfgRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = allow }, mails.send)
		const p = "the strangers password"
		chM, codeM := r.signup(t, mails, "bob@example.com", p) // the mail goes to the owner
		var strangerToken string
		if allow {
			c, out := r.login(t, "bob@example.com", p)
			if c != 200 {
				t.Fatalf("allowed: %d %v", c, out)
			}
			strangerToken = s(out, "access_token")
		}
		id := r.userID(t, "bob@example.com")
		chB, codeB := r.ask(t, mails, "bob@example.com", "verify")
		if c, _ := r.prove(t, chM, "bob@example.com", "verify", codeB, ""); c != 401 { // the owner's code on the stranger's challenge
			t.Errorf("allow=%v: the owner's code completed the stranger's challenge: %d", allow, c)
		}
		if c, out := r.prove(t, chB, "bob@example.com", "verify", codeB, ""); c != 200 {
			t.Fatalf("allow=%v: the owner's proof: %d %v", allow, c, out)
		}
		if c, _ := r.login(t, "bob@example.com", p); c != 401 {
			t.Errorf("allow=%v: the stranger's password after the owner's proof: %d", allow, c)
		}
		if strangerToken != "" && r.alive(t, id, strangerToken) {
			t.Errorf("allow=%v: the stranger's token lives", allow)
		}
		if c, _ := r.prove(t, chM, "bob@example.com", "verify", codeM, ""); c != 401 {
			t.Errorf("allow=%v: the stranger's challenge completes after the proof: %d", allow, c)
		}
		if n := r.count(t, `SELECT count(*) FROM otp WHERE used_at IS NULL AND user_id IS NOT NULL`); n != 0 {
			t.Errorf("allow=%v: %d open challenges left", allow, n)
		}
	}
}

// A change of address: the code goes to the new address, the proof swaps the address of the user who asked, answers 204 with no session,
// tells the old address, and ends the other open codes (a reset for the old address included).
func TestChangeOfAddress(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "ann@example.com")
	<-mails
	access := s(tk, "access_token")
	oldReset, oldCode := r.ask(t, mails, "ann@example.com", "reset")
	c, out, _ := r.do(t, "POST", "/auth/email", access, `{"email":"New.Typed@Example.com"}`)
	if c != 202 {
		t.Fatal(c, out)
	}
	ch, code := s(out, "challenge"), mails.next(t).Code
	if c, _ := r.prove(t, ch, "new.typed@example.com", "verify", code, ""); c != 401 {
		t.Errorf("a change code as a verify: %d", c)
	}
	if c, _ := r.prove(t, ch, "ann@example.com", "change", code, ""); c != 401 {
		t.Errorf("a change code for the old address: %d", c)
	}
	c, out = r.prove(t, ch, "new.typed@example.com", "change", code, "")
	if c != 204 || out["_raw"] != "" {
		t.Fatalf("change: %d %v", c, out)
	}
	if m := mails.next(t); m.Purpose != identity.PurposeEmailChanged || m.To != "ann@example.com" || m.Code != "" {
		t.Errorf("the old address is told: %+v", m)
	}
	var typed, key string
	if err := r.pool.QueryRow(context.Background(), `SELECT email, email_key FROM users WHERE id = $1`, id).Scan(&typed, &key); err != nil || typed != "new.typed@example.com" || key != "new.typed@example.com" { // core's Email keeps the address in lower case
		t.Errorf("the address %q, its key %q %v", typed, key, err)
	}
	if got := r.userID(t, "new.typed@example.com"); got != id {
		t.Errorf("the address of another user changed: %s", got)
	}
	if c, _ := r.login(t, "ann@example.com", "correct horse battery"); c != 401 {
		t.Errorf("login at the old address: %d", c)
	}
	if c, _ := r.login(t, "new.typed@example.com", "correct horse battery"); c != 200 {
		t.Errorf("login at the new address: %d", c)
	}
	if !r.alive(t, id, access) {
		t.Error("a change of address ended the session")
	}
	if c, _ := r.prove(t, oldReset, "ann@example.com", "reset", oldCode, "a brand new password"); c != 401 {
		t.Errorf("a reset code of the old address after the change: %d", c)
	}
	if c, _ := r.prove(t, ch, "new.typed@example.com", "change", code, ""); c != 401 {
		t.Errorf("a used change code: %d", c)
	}
}

// A change to an address that another user took in the meantime answers 409 only after the code proved the mailbox, and the code is spent.
func TestChangeFindsTheAddressTaken(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, tk := r.user(t, "ann@example.com")
	<-mails
	c, out, _ := r.do(t, "POST", "/auth/email", s(tk, "access_token"), `{"email":"race@example.com"}`)
	ch, code := s(out, "challenge"), mails.next(t).Code
	if c != 202 {
		t.Fatal(c, out)
	}
	r.user(t, "race@example.com")
	<-mails
	if c, _ := r.prove(t, ch, "race@example.com", "change", wrongCode(code), ""); c != 401 {
		t.Errorf("a wrong code: %d", c)
	}
	if c, out := r.prove(t, ch, "race@example.com", "change", code, ""); c != 409 || s(out, "code") != "email_taken" {
		t.Errorf("a right code: %d %v", c, out)
	}
	if c, _ := r.prove(t, ch, "race@example.com", "change", code, ""); c != 401 {
		t.Errorf("the code after the conflict: %d", c)
	}
	if got := r.userID(t, "ann@example.com"); got != id {
		t.Error("the address of ann changed")
	}
}

func wrongCode(code string) string {
	if code == "00000000" {
		return "00000001"
	}
	return "00000000"
}

// A stranger who signed up with the owner's address and asked for a change to an address of their own holds a challenge that dies when the
// owner proves the address: the owner's proof ends every open code and every session.
func TestStrangersChangeDiesWithTheOwnersProof(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newCfgRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, mails.send)
	r.signup(t, mails, "bob@example.com", "the strangers password")
	c, tk := r.login(t, "bob@example.com", "the strangers password")
	if c != 200 {
		t.Fatal(c, tk)
	}
	c, out, _ := r.do(t, "POST", "/auth/email", s(tk, "access_token"), `{"email":"mallory@example.com"}`)
	if c != 202 {
		t.Fatal(c, out)
	}
	chM, codeM := s(out, "challenge"), mails.next(t).Code
	chB, codeB := r.ask(t, mails, "bob@example.com", "verify")
	if c, _ := r.prove(t, chB, "bob@example.com", "verify", codeB, ""); c != 200 {
		t.Fatal(c)
	}
	if c, _ := r.prove(t, chM, "mallory@example.com", "change", codeM, ""); c != 401 {
		t.Errorf("the stranger's change after the owner's proof: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'mallory@example.com'`); n != 0 {
		t.Error("the address was swapped")
	}
}

// A change code is judged only while the session that asked for it lives: revoke the session and the right code is refused and not even
// counted.
func TestChangeNeedsItsSession(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	r.user(t, "ann@example.com")
	<-mails
	_, second := r.do2(t, "ann@example.com")
	c, out, _ := r.do(t, "POST", "/auth/email", second, `{"email":"new@example.com"}`)
	ch, code := s(out, "challenge"), mails.next(t).Code
	if c != 202 {
		t.Fatal(c, out)
	}
	r.do(t, "POST", "/auth/revoke", "", "token="+second)
	if c, _ := r.prove(t, ch, "new@example.com", "change", code, ""); c != 401 {
		t.Errorf("a change of a revoked session: %d", c)
	}
	if n := r.count(t, `SELECT attempts FROM otp WHERE purpose = 'change' AND used_at IS NULL`); n != 0 {
		t.Errorf("a dead challenge judged a guess: %d", n)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'new@example.com'`); n != 0 {
		t.Error("the address was swapped")
	}
}

// A change clears nothing, even for a user whose address was not verified: the one who asks is logged in and proves the NEW mailbox, so
// the password and the session stay; only the other open codes end.
func TestChangeOnAnUnverifiedUserClearsNothing(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newCfgRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, mails.send)
	r.signup(t, mails, "bob@example.com", "the strangers password")
	_, tk := r.login(t, "bob@example.com", "the strangers password")
	id := r.userID(t, "bob@example.com")
	ask := func(email string) (string, string) {
		c, out, _ := r.do(t, "POST", "/auth/email", s(tk, "access_token"), `{"email":"`+email+`"}`)
		if c != 202 {
			t.Fatal(c, out)
		}
		return s(out, "challenge"), mails.next(t).Code
	}
	ch, code := ask("mine@example.com")
	ch2, code2 := ask("other@example.com")
	if c, _ := r.prove(t, ch, "mine@example.com", "change", code, ""); c != 204 {
		t.Fatalf("change: %d", c)
	}
	if c, _ := r.login(t, "mine@example.com", "the strangers password"); c != 200 {
		t.Errorf("the password after a change of address: %d", c)
	}
	if !r.alive(t, id, s(tk, "access_token")) {
		t.Error("a change of address ended the session")
	}
	if c, _ := r.prove(t, ch2, "other@example.com", "change", code2, ""); c != 401 {
		t.Errorf("the other open change after the first: %d", c)
	}
}

// The proof of one change ends the other change challenges of the user.
func TestChangeEndsTheOtherChanges(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	_, tk := r.user(t, "ann@example.com")
	<-mails
	var chs, codes [2]string
	for i, e := range []string{"x@example.com", "y@example.com"} {
		c, out, _ := r.do(t, "POST", "/auth/email", s(tk, "access_token"), `{"email":"`+e+`"}`)
		if c != 202 {
			t.Fatal(c, out)
		}
		chs[i], codes[i] = s(out, "challenge"), mails.next(t).Code
	}
	if c, _ := r.prove(t, chs[0], "x@example.com", "change", codes[0], ""); c != 204 {
		t.Fatal(c)
	}
	if c, _ := r.prove(t, chs[1], "y@example.com", "change", codes[1], ""); c != 401 {
		t.Errorf("the other change after the first: %d", c)
	}
}
