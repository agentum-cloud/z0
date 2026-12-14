// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// G5a P2, the doors of an outside identity (Accounts.lean link_needs_both, door_names_new_account, unlinked_never_acts): a sign-up with the proof of
// another provider (and an accept of an invitation with one) through a client whose mode admits it. The proof is verified first and binds this API by its
// aud; the code mailed to the address proves the address; the pair is linked to the NEW user only, when the code is verified, and a taken address, a pair
// that is linked already and an address match link nothing.

// newDoorRig is a rig of the provider with the mail plugin and a verifier of another provider; its helpers send the open client.
func newDoorRig(t *testing.T) (*tokRig, inbox) {
	t.Helper()
	mails := make(inbox, 20)
	return newCfgRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, mails.send, newKEK()), mails
}

// signupProof is a sign-up with the proof, through the client given ("" is the rig's open one).
func (r *tokRig) signupProof(t *testing.T, email, proof, clientID string) (int, map[string]any) {
	t.Helper()
	body := map[string]string{"email": email, "proof": proof}
	if clientID != "" {
		body["client_id"] = clientID
	}
	c, out, _ := r.do(t, "POST", "/auth/signup", "", jsonOf(body))
	return c, out
}

// otpRows counts the challenges of an address.
func (r *tokRig) otpRows(t *testing.T, email string) int {
	t.Helper()
	return r.count(t, fmt.Sprintf(`SELECT count(*) FROM identity.otp WHERE email = '%s'`, email))
}

// Law: Accounts.link_needs_both, door_names_new_account. A sign-up with a proof through an open client answers 202 and mails the code; the right code
// verifies the address and links the pair to the new user, who has no password, and Linked then acts as that user; a wrong code links nothing.
func TestIdPSignupLinksAtProof(t *testing.T) {
	t.Parallel()
	r, mails := newDoorRig(t)
	d, lv := linkWorld(r)
	const email = "ann@example.com"
	c, out := r.signupProof(t, email, d.token(idpIssuer, "sub-ann", ""), "")
	if c != 202 || s(out, "challenge") == "" {
		t.Fatalf("the sign-up with a proof: %d %v, want 202 with a challenge", c, out)
	}
	m := mails.next(t)
	if m.To != email || m.Purpose != "verify" || m.Code == "" {
		t.Fatalf("the mail of the sign-up: %+v", m)
	}
	id := r.userID(t, email)
	if r.liveLinks(t, id) != 0 || actsAs(t, lv, d.token(idpIssuer, "sub-ann", ""), id) {
		t.Fatal("the pair acts before the code is verified")
	}
	wrong := strings.Repeat("0", len(m.Code))
	if wrong == m.Code {
		wrong = strings.Repeat("1", len(m.Code))
	}
	if c, out := r.prove(t, s(out, "challenge"), email, "verify", wrong, ""); c != 401 || r.liveLinks(t, id) != 0 {
		t.Errorf("a wrong code: %d %v with %d links, want 401 and none", c, out, r.liveLinks(t, id))
	}
	c, ans := r.prove(t, s(out, "challenge"), email, "verify", m.Code, "")
	if c != 200 || s(ans, "access_token") == "" {
		t.Fatalf("the right code: %d %v", c, ans)
	}
	if n := r.liveLinks(t, id); n != 1 {
		t.Errorf("%d links after the right code, want 1", n)
	}
	if !actsAs(t, lv, d.token(idpIssuer, "sub-ann", ""), id) {
		t.Error("the linked pair does not act as the new user")
	}
	if n := r.count(t, `SELECT count(*) FROM identity.password WHERE user_id = '`+id+`'`); n != 0 {
		t.Errorf("a sign-up with a proof made %d password rows", n)
	}
	if c, out := r.login(t, email, modePassword); c == 200 {
		t.Errorf("a password logs in a user who signed up with a proof: %v", out)
	}
	if !r.alive(t, id, s(ans, "access_token")) {
		t.Error("the token of the proof does not work")
	}
}

// Law: Accounts.link_needs_both, door_names_new_account, unlinked_never_acts. A wrong aud is 401, both or neither of a password and a proof is 400 and a
// closed client is 404: none of them writes anything. A taken address, a pair that is linked already and an address match give the same 202 and make
// no link, no user and no challenge that names a pair.
func TestIdPSignupRefusals(t *testing.T) {
	t.Parallel()
	r, mails := newDoorRig(t)
	d, lv := linkWorld(r)
	addModeClient(t, r.pool, "m-closed", "closed")
	writesNothing := func(what, email string) {
		t.Helper()
		if n := r.userCount(t, email); n != 0 || r.otpRows(t, email) != 0 {
			t.Errorf("%s wrote: %d users, %d challenges", what, n, r.otpRows(t, email))
		}
		mails.none(t, what)
	}
	exp := float64(time.Now().Unix() + 2)
	elsewhere := d.issue(map[string]any{"iss": idpIssuer, "sub": "s-aud", "iat": exp}, "https://another.example")
	if c, out := r.signupProof(t, "aud@example.com", elsewhere, ""); c != 401 || s(out, "code") != "invalid_proof" {
		t.Errorf("a proof for another audience: %d %v, want 401 invalid_proof", c, out)
	}
	writesNothing("a proof for another audience", "aud@example.com")
	if c, out := r.signupProof(t, "unk@example.com", "not-a-token", ""); c != 401 || s(out, "code") != "invalid_proof" {
		t.Errorf("a token the provider does not know: %d %v, want 401 invalid_proof", c, out)
	}
	writesNothing("a token the provider does not know", "unk@example.com")
	good := d.token(idpIssuer, "s-both", "")
	for what, body := range map[string]map[string]string{
		"a password and a proof": {"email": "both@example.com", "password": modePassword, "proof": good},
		"neither":                {"email": "none@example.com"},
	} {
		if c, out, _ := r.do(t, "POST", "/auth/signup", "", jsonOf(body)); c != 400 {
			t.Errorf("%s: %d %v, want 400", what, c, out)
		}
		writesNothing(what, body["email"])
	}
	if c, out := r.signupProof(t, "closed@example.com", d.token(idpIssuer, "s-closed", ""), "m-closed"); c != 404 {
		t.Errorf("a closed client: %d %v, want 404", c, out)
	}
	writesNothing("a closed client", "closed@example.com")

	// the answer of a new address, the one every case below must give
	c, fresh := r.signupProof(t, "fresh@example.com", d.token(idpIssuer, "s-fresh", ""), "")
	if c != 202 {
		t.Fatalf("a new address: %d %v", c, fresh)
	}
	mails.next(t)
	shape := func(m map[string]any) []string {
		var keys []string
		for k := range m {
			keys = append(keys, k)
		}
		return keys
	}
	// a taken address, with an address match in the proof: the owner is told, nothing is linked and no challenge names the pair
	bob, bobTk := r.user(t, "bob@example.com")
	mails.next(t)
	match := d.issue(map[string]any{"iss": idpIssuer, "sub": "s-bob", "email": "bob@example.com", "email_verified": true, "iat": exp}, resource)
	c, out := r.signupProof(t, "bob@example.com", match, "")
	if c != 202 || len(shape(out)) != len(shape(fresh)) {
		t.Errorf("a taken address: %d %v, want the 202 of a new one %v", c, out, fresh)
	}
	if m := mails.next(t); m.Purpose != "account_exists" || m.To != "bob@example.com" || m.Code != "" {
		t.Errorf("the mail to the owner of a taken address: %+v", m)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.otp WHERE link_issuer IS NOT NULL AND email = 'bob@example.com'`); n != 0 || r.liveLinks(t, bob) != 0 || r.userCount(t, "bob@example.com") != 1 {
		t.Errorf("a taken address kept a pair (%d challenges), a link (%d) or made a user", n, r.liveLinks(t, bob))
	}
	if actsAs(t, lv, d.token(idpIssuer, "s-bob", ""), bob) {
		t.Error("an address match acts as the account")
	}
	// a pair that is linked already: the same 202, no user, a dead challenge, no mail
	r.linked(t, d, bob, s(bobTk, "access_token"), "s-linked")
	mails.next(t) // the notice of the link
	c, out = r.signupProof(t, "dee@example.com", d.token(idpIssuer, "s-linked", ""), "")
	if c != 202 || len(shape(out)) != len(shape(fresh)) || s(out, "challenge") == "" {
		t.Errorf("a pair that is linked: %d %v, want the 202 of a new address", c, out)
	}
	mails.none(t, "a pair that is linked")
	if n := r.userCount(t, "dee@example.com"); n != 0 || r.count(t, `SELECT count(*) FROM identity.otp WHERE email = 'dee@example.com' AND user_id IS NULL AND link_issuer IS NULL`) != 1 {
		t.Errorf("a pair that is linked made %d users or no dead challenge", n)
	}
	if n := r.count(t, `SELECT count(*) FROM login_identities WHERE deleted_at IS NULL`); n != 1 {
		t.Errorf("%d live links, want bob's one", n)
	}
	if !actsAs(t, lv, d.token(idpIssuer, "s-linked", ""), bob) {
		t.Error("the pair no more acts as bob")
	}
}

// Law: Accounts.link_needs_both. An accept of an invitation with a proof links the user the accept MADE to the pair; for an address that has a user
// already it links nothing and answers the same 204; a bad proof is the one 401 of every refusal, with the invitation still pending; a pair that is
// linked already is a 409 that writes nothing.
func TestInviteAcceptWithProof(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, lv := linkWorld(r.tokRig)
	proof := func(sub string) string { return d.token(idpIssuer, sub, "") }
	// a new address: the user the accept made is linked
	_, tok := r.invite(t, "new@example.com")
	if c, out := r.acceptVia(t, tok, rigClientID, proof("s-new")); c != 204 {
		t.Fatalf("accept with a proof: %d %v, want 204", c, out)
	}
	id := r.userID(t, "new@example.com")
	if r.liveLinks(t, id) != 1 || !actsAs(t, lv, proof("s-new"), id) {
		t.Errorf("the user the accept made is not linked: %d links", r.liveLinks(t, id))
	}
	// an address that has a user: nothing is linked, the same 204
	ver, _ := r.user(t, "ver@example.com")
	_, tok = r.invite(t, "ver@example.com")
	if c, out := r.acceptVia(t, tok, rigClientID, proof("s-ver")); c != 204 {
		t.Fatalf("accept with a proof for a user who exists: %d %v, want 204", c, out)
	}
	if r.liveLinks(t, ver) != 0 || actsAs(t, lv, proof("s-ver"), ver) {
		t.Error("an invitation linked an account that existed")
	}
	// a bad proof is the one 401, and the invitation is not spent
	badID, badTok := r.invite(t, "bad@example.com")
	_, garbage := r.acceptVia(t, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", rigClientID, "")
	for what, p := range map[string]string{
		"a token the provider does not know": "not-a-token",
		"another audience":                   d.issue(map[string]any{"iss": idpIssuer, "sub": "s-bad", "iat": float64(time.Now().Unix() + 2)}, "https://another.example"),
	} {
		c, out := r.acceptVia(t, badTok, rigClientID, p)
		if c != 401 || !reflect.DeepEqual(out, garbage) {
			t.Errorf("%s: %d %v, want the 401 of every refusal %v", what, c, out, garbage)
		}
	}
	if st, h := r.state(t, badID); st != "pending" || !h || r.userCount(t, "bad@example.com") != 0 {
		t.Errorf("a bad proof wrote: %s %v", st, h)
	}
	// a pair that is linked already: 409, nothing written, the invitation stays
	if c, out := r.acceptVia(t, badTok, rigClientID, proof("s-new")); c != 409 {
		t.Errorf("a pair that is linked: %d %v, want 409", c, out)
	}
	if st, h := r.state(t, badID); st != "pending" || !h || r.userCount(t, "bad@example.com") != 0 {
		t.Errorf("the 409 wrote: %s %v", st, h)
	}
	if c, out := r.acceptVia(t, badTok, rigClientID, ""); c != 204 {
		t.Errorf("the token after the refusals: %d %v, want 204", c, out)
	}
}

// Law: Accounts.link_needs_both. The pair a sign-up's proof named is linked at the verify: when it was linked to another account in between, the
// verify is 409 and writes nothing (the address stays unverified, the code is not spent, no link of the new user).
func TestIdPSignupVerifyRace(t *testing.T) {
	t.Parallel()
	r, mails := newDoorRig(t)
	d, lv := linkWorld(r)
	const email = "ann@example.com"
	c, out := r.signupProof(t, email, d.token(idpIssuer, "s-race", ""), "")
	if c != 202 {
		t.Fatalf("the sign-up: %d %v", c, out)
	}
	code := mails.next(t).Code
	bob, tk := r.user(t, "bob@example.com")
	mails.next(t)
	r.linked(t, d, bob, s(tk, "access_token"), "s-race") // between the sign-up and the verify
	mails.next(t)
	c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, "")
	if c != 409 {
		t.Fatalf("the verify after the pair was linked: %d %v, want 409", c, ans)
	}
	id := r.userID(t, email)
	if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+id+`' AND email_verified_at IS NULL`); n != 1 {
		t.Error("the 409 verified the address")
	}
	if n := r.count(t, `SELECT count(*) FROM identity.otp WHERE email = '`+email+`' AND (used_at IS NOT NULL OR attempts <> 0)`); n != 0 {
		t.Error("the 409 spent or counted the code")
	}
	if r.liveLinks(t, id) != 0 || !actsAs(t, lv, d.token(idpIssuer, "s-race", ""), bob) || actsAs(t, lv, d.token(idpIssuer, "s-race", ""), id) {
		t.Error("the pair does not stay bob's alone")
	}
}

// userCount counts the live users of an address.
func (r *tokRig) userCount(t *testing.T, email string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+email+`' AND deleted_at IS NULL`)
}
