// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"testing"
)

// A new password is none of the words of its context, after case folding (ASVS V6.1.2 and V6.2.11): the local part of the user's address and
// the host of the site (the rig's Resource, http://localhost: it has no provider). Each word is refused at each door that sets a password: the
// sign-up, the change and the reset. Only equality is refused: a password that holds a word among others is a password.
func TestANewPasswordIsNoWordOfItsContext_Spec_ASVS_6_1_2_and_6_2_11(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	words := map[string]string{"the local part of the address": "WENDELL.Park", "the host of the site": "LocalHost"}
	invalid := func(what string, c int, out map[string]any) {
		t.Helper()
		if c != 400 || s(out, "code") != "invalid_record" {
			t.Errorf("%s: %d %v, want 400 invalid_record", what, c, out)
		}
	}

	for word, pw := range words {
		c, out, _ := r.do(t, "POST", "/auth/signup", "", jsonOf(map[string]string{"email": "wendell.park@example.com", "password": pw}))
		invalid("the sign-up, "+word, c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email = 'wendell.park@example.com'`); n != 0 {
		t.Fatalf("a refused sign-up made a user: %d", n)
	}

	id, tk := r.user(t, "wendell.park@example.com")
	<-mails // the mail of the sign-up
	access := s(tk, "access_token")
	for word, pw := range words {
		c, out, _ := r.do(t, "POST", "/auth/password", access, jsonOf(map[string]string{"new": pw}))
		invalid("the change, "+word, c, out)
	}
	mails.none(t, "a refused change")

	ch, code := r.ask(t, mails, "wendell.park@example.com", "reset")
	for word, pw := range words {
		c, out := r.prove(t, ch, "wendell.park@example.com", "reset", code, pw)
		invalid("the reset, "+word, c, out)
	}
	// the code stayed good (the password is judged before it) and a password that only holds the words is one
	const holds = "wendell.park at localhost"
	if c, out := r.prove(t, ch, "wendell.park@example.com", "reset", code, holds); c != 200 {
		t.Fatalf("a reset with a password that holds the words: %d %v", c, out)
	}
	if c, _ := r.login(t, "wendell.park@example.com", holds); c != 200 {
		t.Errorf("the login with the reset's password: %d", c)
	}
	if r.alive(t, id, access) {
		t.Error("the reset left the session of before alive")
	}
}
