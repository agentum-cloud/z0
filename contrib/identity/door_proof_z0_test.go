// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// The review of G5a (VERDICT-w5-g5a): the proof of an outside identity at a door works once and while fresh (M1, ASVS 5.0 V10.5.1), a closed client
// costs no verifier call (L2), a client closed since the sign-up refuses the verify (L4), a resend carries no pair (L5, on purpose), and an app with no
// row for the module's get of a user refuses the sign-up with a proof at the sign-up itself (L1).

// Law: Accounts.link_needs_both. A proof of a sign-up is refused when it was issued longer ago than identity.proof.max_age (5 minutes) or as long ahead,
// and when it was used once: each is the one 401 invalid_proof with nothing written, no mail and no challenge.
func TestSignupProofWorksOnceAndWhileFresh(t *testing.T) {
	t.Parallel()
	r, mails := newDoorRig(t)
	d, _ := linkWorld(r)
	writesNothing := func(what, email string) {
		t.Helper()
		if n := r.userCount(t, email); n != 0 || r.otpRows(t, email) != 0 {
			t.Errorf("%s wrote: %d users, %d challenges", what, n, r.otpRows(t, email))
		}
		mails.none(t, what)
	}
	for what, iat := range map[string]time.Time{"a proof ten minutes old": time.Now().Add(-10 * time.Minute), "a proof dated ten minutes ahead": time.Now().Add(10 * time.Minute)} {
		email := fmt.Sprintf("stale%d@example.com", len(what))
		if c, out := r.signupProof(t, email, d.tokenAt(idpIssuer, "s-stale", "", iat), ""); c != 401 || s(out, "code") != "invalid_proof" {
			t.Errorf("%s: %d %v, want 401 invalid_proof", what, c, out)
		}
		writesNothing(what, email)
	}
	if c, out := r.signupProof(t, "late@example.com", d.tokenAt(idpIssuer, "s-late", "", time.Now().Add(-4*time.Minute)), ""); c != 202 {
		t.Errorf("a proof four minutes old (inside the bound): %d %v, want 202", c, out)
	}
	mails.next(t)
	once := d.token(idpIssuer, "s-once", "")
	if c, out := r.signupProof(t, "once@example.com", once, ""); c != 202 {
		t.Fatalf("the first use of a proof: %d %v", c, out)
	}
	mails.next(t)
	if c, out := r.signupProof(t, "again@example.com", once, ""); c != 401 || s(out, "code") != "invalid_proof" {
		t.Errorf("the second use of a proof: %d %v, want 401 invalid_proof", c, out)
	}
	writesNothing("the second use of a proof", "again@example.com")
	if n := r.count(t, `SELECT count(*) FROM proof_used`); n != 2 {
		t.Errorf("%d proofs kept as used, want the two that were accepted", n)
	}
}

// Prune deletes the digest of a proof whose end has passed and keeps the one that is still good.
func TestPruneEndsUsedProofs(t *testing.T) {
	t.Parallel()
	r, _ := newDoorRig(t)
	if _, err := r.pool.Exec(context.Background(), `INSERT INTO proof_used (digest, expires_at) VALUES (encode(sha256('ended'), 'hex'), now() - interval '1 hour'), (encode(sha256('live'), 'hex'), now() + interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Prune(r.app.Context(context.Background())); err != nil {
		t.Fatal(err)
	}
	if n := r.count(t, `SELECT count(*) FROM proof_used`); n != 1 {
		t.Errorf("%d digests after Prune, want the live one", n)
	}
}

// Law: Accounts.link_needs_both
// Law: Invite.accept_refusal_uniform. The same at the accept: a stale proof and a used one (at a sign-up or at an accept) are the
// one 401 of every refusal, and the invitation stays pending.
func TestAcceptProofWorksOnceAndWhileFresh(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, _ := linkWorld(r.tokRig)
	_, garbage := r.acceptVia(t, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", rigClientID, "")
	id, tok := r.invite(t, "a@example.com")
	if c, out := r.acceptVia(t, tok, rigClientID, d.tokenAt(idpIssuer, "s-old", "", time.Now().Add(-10*time.Minute))); c != 401 || !reflect.DeepEqual(out, garbage) {
		t.Errorf("a stale proof: %d %v, want the 401 of every refusal %v", c, out, garbage)
	}
	if st, h := r.state(t, id); st != "pending" || !h || r.userCount(t, "a@example.com") != 0 {
		t.Errorf("a stale proof wrote: %s %v", st, h)
	}
	p := d.token(idpIssuer, "s-once", "")
	if c, out := r.acceptVia(t, tok, rigClientID, p); c != 204 {
		t.Fatalf("the first use of a proof: %d %v", c, out)
	}
	id2, tok2 := r.invite(t, "b@example.com")
	if c, out := r.acceptVia(t, tok2, rigClientID, p); c != 401 || !reflect.DeepEqual(out, garbage) {
		t.Errorf("the second use of a proof at an accept: %d %v, want the 401 of every refusal %v", c, out, garbage)
	}
	if st, h := r.state(t, id2); st != "pending" || !h || r.userCount(t, "b@example.com") != 0 {
		t.Errorf("a used proof wrote: %s %v", st, h)
	}
	q := d.token(idpIssuer, "s-signup", "")
	if c, out := r.signupProof(t, "c@example.com", q, ""); c != 202 {
		t.Fatalf("a sign-up with a proof: %d %v", c, out)
	}
	r.mails.next(t)
	if c, out := r.acceptVia(t, tok2, rigClientID, q); c != 401 || !reflect.DeepEqual(out, garbage) {
		t.Errorf("a proof that a sign-up used, at an accept: %d %v, want the 401 of every refusal %v", c, out, garbage)
	}
	if c, out := r.acceptVia(t, tok2, rigClientID, d.token(idpIssuer, "s-b", "")); c != 204 {
		t.Errorf("the token after the refusals, with a proof of its own: %d %v, want 204", c, out)
	}
}

// Law: Accounts.account_through_admitted_door. A sign-up or an accept through a closed or an unknown client answers its refusal before the proof is
// verified and before the password is hashed: the verifier is not asked.
func TestClosedClientCostsNoProofCheck(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, _ := linkWorld(r.tokRig)
	addModeClient(t, r.pool, "m-closed", "closed")
	addModeClient(t, r.pool, "m-invitation", "invitation_only")
	p := d.token(idpIssuer, "s-closed", "")
	for _, client := range []string{"m-closed", "m-invitation", "no-such-client"} {
		if c, out := r.signupProof(t, "x@example.com", p, client); c != 404 {
			t.Errorf("sign-up through %s: %d %v, want 404", client, c, out)
		}
	}
	_, tok := r.invite(t, "x@example.com")
	for _, client := range []string{"m-closed", "no-such-client"} {
		if c, out := r.acceptVia(t, tok, client, p); c != 401 {
			t.Errorf("accept through %s: %d %v, want 401", client, c, out)
		}
	}
	if n := d.asked(); n != 0 {
		t.Errorf("the verifier was asked %d times for requests through a client that admits nothing", n)
	}
}

// Law: Accounts.account_through_admitted_door. The verify of a sign-up reads the client's mode again: a client closed after the sign-up admits no verify
// (the same 401 of a wrong code, the code not spent, no link), and the same code verifies once the client is open again. A sign-up with a password is the same.
func TestVerifyAsksTheClientAgain(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, lv := linkWorld(r.tokRig)
	addModeClient(t, r.pool, "m-late", "open")
	const email = "ann@example.com"
	c, out := r.signupProof(t, email, d.token(idpIssuer, "s-late", ""), "m-late")
	if c != 202 {
		t.Fatalf("the sign-up: %d %v", c, out)
	}
	code := r.mails.next(t).Code
	id := r.userID(t, email)
	if c, out := r.patchClient(t, "m-late", `{"signup_mode":"closed"}`); c != 200 {
		t.Fatalf("the patch to closed: %d %v", c, out)
	}
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 401 {
		t.Errorf("the verify after the client was closed: %d %v, want 401", c, ans)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+id+`' AND email_verified_at IS NULL`); n != 1 || r.liveLinks(t, id) != 0 {
		t.Errorf("the refused verify verified the address (%d unverified) or linked (%d)", n, r.liveLinks(t, id))
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE email = '`+email+`' AND (used_at IS NOT NULL OR attempts <> 0)`); n != 0 {
		t.Error("the refused verify spent or counted the code")
	}
	if c, out := r.patchClient(t, "m-late", `{"signup_mode":"open"}`); c != 200 {
		t.Fatalf("the patch to open: %d %v", c, out)
	}
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 200 {
		t.Fatalf("the verify once the client is open again: %d %v", c, ans)
	}
	if r.liveLinks(t, id) != 1 || !actsAs(t, lv, d.token(idpIssuer, "s-late", ""), id) {
		t.Error("the pair is not linked after the verify")
	}

	addModeClient(t, r.pool, "m-late2", "open")
	c, out = r.signupVia(t, "bob@example.com", "m-late2")
	if c != 202 {
		t.Fatalf("the sign-up with a password: %d %v", c, out)
	}
	code = r.mails.next(t).Code
	if c, out := r.patchClient(t, "m-late2", `{"signup_mode":"closed"}`); c != 200 {
		t.Fatalf("the patch to closed: %d %v", c, out)
	}
	if c, ans := r.prove(t, s(out, "challenge"), "bob@example.com", "verify", code, ""); c != 401 {
		t.Errorf("the verify of a password sign-up after the client was closed: %d %v, want 401", c, ans)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'bob@example.com' AND email_verified_at IS NULL`); n != 1 {
		t.Error("the refused verify verified the address")
	}
}

// Law: Accounts.self_has_door
// Law: Accounts.verify_admits. Each sign-up through a client, with a password and with an identity proof, writes
// that client on its user's row in its create; an account an administrator made has none, and its verify asks no client: it verifies with every
// client closed.
func TestEachSignupThroughAClientKeepsItsDoorAndAnAdminsAccountVerifies(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, _ := linkWorld(r.tokRig)
	addModeClient(t, r.pool, "m-door", "open")
	door := func(email string) string {
		t.Helper()
		var c string
		if err := r.pool.QueryRow(context.Background(), `SELECT coalesce(signup_client_id, '') FROM users WHERE email_key = $1`, email).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c, out := r.signupVia(t, "pw@example.com", "m-door"); c != 202 {
		t.Fatalf("the sign-up with a password: %d %v", c, out)
	}
	r.mails.next(t)
	if c, out := r.signupProof(t, "proof@example.com", d.token(idpIssuer, "s-door", ""), "m-door"); c != 202 {
		t.Fatalf("the sign-up with a proof: %d %v", c, out)
	}
	r.mails.next(t)
	for _, email := range []string{"pw@example.com", "proof@example.com"} {
		if got := door(email); got != "m-door" {
			t.Errorf("the user of %s keeps the door %q, want m-door", email, got)
		}
	}
	const email = "made@example.com"
	if _, err := r.m.CreateUser(r.app.Context(context.Background()), email, false); err != nil {
		t.Fatal(err)
	}
	if got := door(email); got != "" {
		t.Fatalf("an administrator's account keeps the door %q, want none", got)
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE oauth_clients SET signup_mode = 'closed'`); err != nil {
		t.Fatal(err)
	}
	c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "verify"}))
	if c != 202 {
		t.Fatalf("the code of the administrator's account: %d %v", c, out)
	}
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", r.mails.next(t).Code, ""); c != 200 {
		t.Errorf("the verify of an administrator's account, every client closed: %d %v, want 200", c, ans)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+email+`' AND email_verified_at IS NOT NULL`); n != 1 {
		t.Error("the verify did not verify the address")
	}
}

// Law: Accounts.account_through_admitted_door
// The door is on the user's row (users.signup_client_id), not on a code: the prune keeps no code for it, and a code sent again after the sign-up's own
// one expired and was pruned still asks the client's mode, so a client closed since the sign-up still refuses the verify (401).
func TestAResendAfterThePruneStillAsksTheClient(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	addModeClient(t, r.pool, "m-pruned", "open")
	const email = "carol@example.com"
	if c, out := r.signupVia(t, email, "m-pruned"); c != 202 {
		t.Fatalf("the sign-up with a password: %d %v", c, out)
	}
	r.mails.next(t)
	if c, out := r.patchClient(t, "m-pruned", `{"signup_mode":"closed"}`); c != 200 {
		t.Fatalf("the patch to closed: %d %v", c, out)
	}
	ctx := context.Background()
	if _, err := r.pool.Exec(ctx, `UPDATE otp SET created_at = created_at - interval '2 hours', expires_at = now() - interval '1 hour' WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Prune(r.app.Context(ctx)); err != nil {
		t.Fatal(err)
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE email = '`+email+`'`); n != 0 {
		t.Fatalf("%d codes of the address after the prune, want none kept", n)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+email+`' AND signup_client_id = 'm-pruned'`); n != 1 {
		t.Fatalf("the user's row does not hold the door the sign-up came through (%d)", n)
	}
	c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "verify"}))
	if c != 202 {
		t.Fatalf("the resend: %d %v", c, out)
	}
	code := r.mails.next(t).Code
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 401 {
		t.Errorf("the verify of a code sent again after the prune, the client closed: %d %v, want 401", c, ans)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+email+`' AND email_verified_at IS NULL`); n != 1 {
		t.Error("the refused verify verified the address")
	}
}

// Law: Accounts.account_through_admitted_door
// An administrator's end_sessions of an unverified user (collect deletes
// the open codes under the mark) and the person's own change of password (AllowUnverifiedLogin: deleteOpenCodes) leave no code, and the door is
// still on the user's row (users.signup_client_id): a code sent again asks the client's mode, and a client closed since the sign-up still refuses the
// verify (401).
func TestACutOrAPasswordChangeStillAsksTheClientOfTheSignup(t *testing.T) {
	t.Parallel()
	for _, cut := range []string{"end_sessions", "change_password"} {
		t.Run(cut, func(t *testing.T) {
			t.Parallel()
			r := newProviderInviteRigWith(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true })
			addModeClient(t, r.pool, "m-cut", "open")
			const email = "dora@example.com"
			c, out := r.signupVia(t, email, "m-cut")
			if c != 202 {
				t.Fatalf("the sign-up with a password: %d %v", c, out)
			}
			signupCode := r.mails.next(t).Code
			id := r.userID(t, email)
			ctx := r.app.Context(context.Background())
			switch cut {
			case "end_sessions": // the mark as the action's commit writes it (the trigger identity.mark_floor raises it above every row), then the collection
				r.sql(t, `UPDATE users SET sessions_valid_after = now() WHERE id = '`+id+`'`)
				if err := r.m.Collect(ctx, id, "end_sessions"); err != nil {
					t.Fatal(err)
				}
			default:
				c, tk, _ := r.do(t, "POST", "/auth/login", "", jsonOf(map[string]string{"email": email, "password": modePassword}))
				if c != 200 {
					t.Fatalf("the login of the unverified user: %d %v", c, tk)
				}
				if c, ans, _ := r.do(t, "POST", "/users/"+id+"/change_password", s(tk, "access_token"), `{"new":"a brand new password"}`); c != 204 {
					t.Fatalf("the change of password: %d %v", c, ans)
				}
			}
			if n := r.count(t, `SELECT count(*) FROM otp WHERE email = '`+email+`'`); n != 0 {
				t.Fatalf("%d codes of the address after the %s, want none", n, cut)
			}
			if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+id+`' AND signup_client_id = 'm-cut'`); n != 1 {
				t.Fatalf("the user's row does not hold the door after the %s (%d)", cut, n)
			}
			if c, out := r.patchClient(t, "m-cut", `{"signup_mode":"open"}`); c != 200 { // the code is gone, the client open or not
				t.Fatalf("the patch to open: %d %v", c, out)
			}
			if c, ans := r.prove(t, s(out, "challenge"), email, "verify", signupCode, ""); c != 401 {
				t.Errorf("the sign-up's own code after the %s: %d %v, want 401", cut, c, ans)
			}
			if c, out := r.patchClient(t, "m-cut", `{"signup_mode":"closed"}`); c != 200 {
				t.Fatalf("the patch to closed: %d %v", c, out)
			}
			c, out, _ = r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "verify"}))
			if c != 202 {
				t.Fatalf("the resend: %d %v", c, out)
			}
			code := ""
			for code == "" { // a change of password tells the person first
				if m := r.mails.next(t); m.Purpose == "verify" {
					code = m.Code
				}
			}
			if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 401 {
				t.Errorf("the verify of a code sent again after the %s, the client closed: %d %v, want 401", cut, c, ans)
			}
			if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+email+`' AND email_verified_at IS NULL`); n != 1 {
				t.Error("the refused verify verified the address")
			}
		})
	}
}

// Law: Accounts.door_names_new_account. A code sent again (POST /otp, purpose verify) proves the address and nothing else: it carries no pair, so the
// account it verifies is linked to nobody. A pair kept for a resend would let anyone who signed up with another person's address and his own proof
// link his sign-in to the account the owner then verifies (the pre-hijack that markVerified ends for a password).
func TestResendCarriesNoPair(t *testing.T) {
	t.Parallel()
	r, mails := newDoorRig(t)
	d, lv := linkWorld(r)
	const email = "ann@example.com"
	if c, out := r.signupProof(t, email, d.token(idpIssuer, "s-resend", ""), ""); c != 202 {
		t.Fatalf("the sign-up: %d %v", c, out)
	}
	mails.next(t)
	id := r.userID(t, email)
	c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "verify"}))
	if c != 202 {
		t.Fatalf("the resend: %d %v", c, out)
	}
	code := mails.next(t).Code
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 200 {
		t.Fatalf("the verify with the code sent again: %d %v", c, ans)
	}
	if r.liveLinks(t, id) != 0 || actsAs(t, lv, d.token(idpIssuer, "s-resend", ""), id) {
		t.Error("the code sent again linked the pair of the sign-up")
	}
}

// Law: Accounts.link_needs_both. The link a door makes needs the module's get of the user (identity-reads-users), a Need of the start (G5e): a version
// of the table of user without that row is refused at its activation (422) and the table in force stays, so the doors keep linking: a sign-up with a
// proof verifies and links, and nothing is ever half-written.
func TestATableWithoutTheUsersRowIsRefusedAndTheDoorsKeepLinking(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, lv := linkWorld(r.tokRig)
	putTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleEndsOthers), 422)
	const email = "new@example.com"
	c, out := r.signupProof(t, email, d.token(idpIssuer, "s-new", ""), "")
	if c != 202 {
		t.Fatalf("a sign-up with a proof: %d %v, want 202", c, out)
	}
	code := r.mails.next(t).Code
	id := r.userID(t, email)
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 200 {
		t.Fatalf("the verify under the table in force: %d %v, want 200", c, ans)
	}
	if r.liveLinks(t, id) != 1 || !actsAs(t, lv, d.token(idpIssuer, "s-new", ""), id) {
		t.Error("the pair is not linked after the verify")
	}
}
