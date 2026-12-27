// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The recovery codes of a person: one set, whatever the second factors are (z0-laws ResetFactors and Mfa).

// toldOfCodes is how many mails of recovery codes were written to the address, of a first set and of one in the place of another.
func (r *tokRig) toldOfCodes(t *testing.T, email string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM mails WHERE purpose IN ('`+identity.PurposeRecoveryCodesMade+`', '`+identity.PurposeRecoveryCodesRenewed+`') AND "to" = '`+email+`' AND code IS NULL`)
}

// kept is how many recovery codes the database holds of the user, spent ones too.
func (r *tokRig) kept(t *testing.T, id string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM recovery WHERE user_id = '`+id+`'`)
}

// byCode signs in with the password and a recovery code.
func (r *tokRig) byCode(t *testing.T, email, pw, code string) (int, map[string]any) {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	c, out := r.login(t, email, pw)
	c, out, _ = r.do(t, "POST", "/auth/login/mfa", "", jsonOf(map[string]string{"challenge": secondStepAsked(t, "the password of "+email, c, out), "recovery_code": code}))
	return c, out
}

// passkeyWithCodes registers a passkey for the user and returns its authenticator, its id and the codes of the answer.
func (r *tokRig) passkeyWithCodes(t *testing.T, id, token string) (a *webauthntest.Authenticator, pk string, codes []string) {
	t.Helper()
	a = webauthntest.New(webauthntest.ES256, handleOf(t, id))
	c, out := r.addPasskey(t, id, token, a)
	if _, there := out["recovery_codes"].([]any); c != 201 || !there {
		t.Fatalf("add_passkey: %d %v, want a list of recovery codes, an empty one too", c, out)
	}
	return a, s(out, "passkey_id"), recoveryCodes(out)
}

// byPasskeyAlone is the access token of a sign-in with a alone: a login of two factors.
func (r *tokRig) byPasskeyAlone(t *testing.T, a *webauthntest.Authenticator) string {
	t.Helper()
	c, out := r.passkeyLogin(t, a, "")
	if c != 200 {
		t.Fatalf("the passkey alone: %d %v", c, out)
	}
	return s(out, "access_token")
}

// The first factor, a passkey or an authenticator, brings ten codes and one mail that says so, with no code in it. Another factor brings none while one is
// left, and a whole set when none is. The button makes ten others, whatever the factor is, tells of them and voids those of before, whoever drew them. A code
// of a person with passkeys alone answers the second step of their password, once, and nothing without one.
// Law: ResetFactors.first_brings
// Law: ResetFactors.others_codes_stay
// Law: Mfa.codes_of_the_set
func TestAPersonHasOneSetOfRecoveryCodes(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	const email = "bob@example.com"
	bob, tk := r.user(t, email)
	left := func(token string) int {
		t.Helper()
		_, out, _ := r.do(t, "GET", "/users/"+bob, token, "")
		n, _ := out["recovery_codes_left"].(float64)
		return int(n)
	}
	a, _, codes := r.passkeyWithCodes(t, bob, s(tk, "access_token"))
	if len(codes) != 10 || r.toldOfCodes(t, email) != 1 || left(s(tk, "access_token")) != 10 {
		t.Fatalf("the first passkey: %d codes, %d mails, %d left", len(codes), r.toldOfCodes(t, email), left(s(tk, "access_token")))
	}
	mails.notified(t, identity.PurposeFactorAdded)
	mfa := r.byPasskeyAlone(t, a)
	second, _, none := r.passkeyWithCodes(t, bob, mfa)
	secret := r.enrol(t, mfa)
	out := r.call(t, "POST", poPath(bob, "confirm_authenticator"), mfa, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, "")
	if _, there := out["recovery_codes"].([]any); len(none) != 0 || !there || len(recoveryCodes(out)) != 0 || r.toldOfCodes(t, email) != 1 || r.kept(t, bob) != 10 {
		t.Errorf("a second passkey and an authenticator draw %v and %v, %d mails, %d kept", none, out, r.toldOfCodes(t, email), r.kept(t, bob))
	}
	r.call(t, "POST", poPath(bob, "remove_authenticator"), mfa, `{"recovery_code":"`+codes[0]+`"}`, 204, "")
	if n := left(mfa); n != 9 || r.kept(t, bob) != 10 {
		t.Errorf("the authenticator removed with a code, two passkeys left: %d codes, want 9", n)
	}
	// a code is a second step and nothing else
	if c, out := r.byCode(t, email, "correct horse battery", strings.ToLower(codes[1])); c != 200 || !slices.Equal(r.amrOf(t, s(out, "access_token")), []string{"pwd", "otp", "mfa"}) {
		t.Errorf("the password and a code: %d %v", c, out)
	}
	if c, out := r.byCode(t, email, "correct horse battery", codes[1]); c != 401 || s(out, "code") != "invalid_code" {
		t.Errorf("the code once more: %d %v", c, out)
	}
	for _, body := range []string{`{"recovery_code":"` + codes[2] + `"}`, `{"challenge":"","recovery_code":"` + codes[2] + `"}`, `{"challenge":"z0mf_` + strings.Repeat("A", 43) + `","recovery_code":"` + codes[2] + `"}`} {
		if c, out, _ := r.do(t, "POST", "/auth/login/mfa", "", body); c/100 == 2 || out["access_token"] != nil {
			t.Errorf("a code alone, %s: %d %v", body, c, out)
		}
	}
	// a set that somebody else drew ends with the next one, and each is told
	other := recoveryCodes(r.call(t, "POST", poPath(bob, "regenerate_recovery_codes"), r.byPasskeyAlone(t, second), `{}`, 200, ""))
	mine := recoveryCodes(r.call(t, "POST", poPath(bob, "regenerate_recovery_codes"), mfa, `{}`, 200, ""))
	if len(other) != 10 || len(mine) != 10 || r.toldOfCodes(t, email) != 3 || r.kept(t, bob) != 10 {
		t.Fatalf("two new sets: %d and %d codes, %d mails, %d kept", len(other), len(mine), r.toldOfCodes(t, email), r.kept(t, bob))
	}
	for what, code := range map[string]string{"of the first set": codes[3], "of another login's set": other[0]} {
		if c, _ := r.byCode(t, email, "correct horse battery", code); c != 401 {
			t.Errorf("a code %s: %d", what, c)
		}
	}
	// none left: the next factor brings a set
	r.sql(t, `UPDATE recovery SET used_at = now()`)
	if _, _, codes = r.passkeyWithCodes(t, bob, mfa); len(codes) != 10 || r.toldOfCodes(t, email) != 4 || r.kept(t, bob) != 10 {
		t.Errorf("a passkey for a person whose codes are spent: %d codes, %d mails, %d kept", len(codes), r.toldOfCodes(t, email), r.kept(t, bob))
	}
	for what, where := range map[string]string{"an event": `SELECT count(*) FROM z0_outbox o WHERE to_jsonb(o)::text LIKE '%%%s%%'`, "a mail": `SELECT count(*) FROM mails m WHERE to_jsonb(m)::text LIKE '%%%s%%'`, "a row": `SELECT count(*) FROM recovery m WHERE to_jsonb(m)::text LIKE '%%%s%%'`} {
		for _, code := range []string{codes[0], strings.ReplaceAll(codes[0], "-", "")} {
			if n := r.count(t, fmt.Sprintf(where, code)); n != 0 {
				t.Errorf("%s holds a code", what)
			}
		}
	}
	// a person with no factor on has none to make
	ann, tk := r.user(t, "ann@example.com")
	r.call(t, "POST", poPath(ann, "regenerate_recovery_codes"), s(tk, "access_token"), `{}`, 409, "factor_not_enabled")
	if n := r.kept(t, ann) + r.toldOfCodes(t, "ann@example.com"); n != 0 {
		t.Errorf("a set for a person with no factor: %d rows and mails", n)
	}
}

// Whatever ends the last factor ends the codes, spent ones too, in its own transaction, and a factor of later does not bring them back. What leaves a factor on
// leaves the codes.
// Law: ResetFactors.codes_need_factor
// Law: ResetFactors.off_ends_codes
func TestTheCodesEndWithTheLastFactorAndNotBefore(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 200)
	r := newMailRig(t, mails.send)
	const word = "a brand new password"
	type person struct {
		id, email, mfa, pk string
		key                *webauthntest.Authenticator
		codes              []string
	}
	made := 0
	begin := func() (p person) {
		t.Helper()
		made++
		email := fmt.Sprintf("person%d@example.com", made)
		id, tk := r.user(t, email)
		mails.notified(t, identity.PurposeVerify) // the code of the sign-up, before another of its purpose
		p = person{id: id, email: email}
		p.key, p.pk, p.codes = r.passkeyWithCodes(t, id, s(tk, "access_token"))
		p.mfa = r.byPasskeyAlone(t, p.key)
		if c, _ := r.byCode(t, email, "correct horse battery", p.codes[9]); c != 200 || r.kept(t, id) != 10 {
			t.Fatalf("a code of %s: %d", email, c)
		}
		return p
	}
	proof := func(p person, purpose, pw string, want int) {
		t.Helper()
		r.sql(t, `DELETE FROM attempt`)
		_, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": p.email, "purpose": purpose}))
		m := mails.next(t)
		for m.Purpose != purpose || m.To != p.email {
			m = mails.next(t)
		}
		if c, out := r.prove(t, s(out, "challenge"), p.email, purpose, m.Code, pw); c != want {
			t.Fatalf("the %s of %s: %d %v", purpose, p.email, c, out)
		}
	}
	for what, end := range map[string]func(p person){
		"core's delete of the passkey": func(p person) {
			if c, out := r.deletePasskey(t, p.pk, p.mfa); c != 204 {
				t.Fatalf("the delete: %d %v", c, out)
			}
		},
		"the authenticator removed after the passkey": func(p person) {
			secret := r.enrol(t, p.mfa)
			r.call(t, "POST", poPath(p.id, "confirm_authenticator"), p.mfa, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, "")
			if c, _ := r.deletePasskey(t, p.pk, p.mfa); c != 204 || r.kept(t, p.id) != 10 {
				t.Errorf("the passkey removed and the authenticator left: %d, %d codes", c, r.kept(t, p.id))
			}
			r.call(t, "POST", poPath(p.id, "remove_authenticator"), p.mfa, `{"recovery_code":"`+p.codes[0]+`"}`, 204, "")
		},
		"an administrator's reset": func(p person) {
			if had, err := r.m.ResetFactor(r.app.Context(t.Context()), p.id); err != nil || !had {
				t.Fatalf("the reset: %v %v", had, err)
			}
		},
		"the first proof of the address": func(p person) {
			r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, p.id)
			proof(p, "verify", "", 200)
		},
		"the first proof by a reset": func(p person) {
			r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, p.id)
			proof(p, "reset", word, 200)
		},
		"the delete of the user": func(p person) {
			setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers, anyAdminRow("own-delete", p.id, `"get","delete"`)))
			_, _, h := r.do(t, "GET", "/users/"+p.id, p.mfa, "")
			if c, out, _ := r.do(t, "DELETE", "/users/"+p.id, p.mfa, "", "If-Match", h.Get("ETag")); c != 204 {
				t.Fatalf("the delete of the user: %d %v", c, out)
			}
		},
	} {
		p := begin()
		end(p)
		if n := r.kept(t, p.id); n != 0 || r.count(t, `SELECT count(*) FROM users WHERE id = '`+p.id+`' AND (mfa_confirmed_at IS NOT NULL OR recovery_codes_left IS NOT NULL)`) != 0 {
			t.Errorf("%s leaves %d codes, or the user says that some are left", what, n)
		}
		r.sql(t, `INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) VALUES (gen_random_uuid(), 1, now() + interval '1 minute', now(), 'later', $1)`, p.id) // a factor of later
		if ok := r.judge(t, p.id, "", p.codes[1]); ok || r.kept(t, p.id) != 0 {
			t.Errorf("%s, and a factor of later: a code of before is accepted", what)
		}
	}
	for what, change := range map[string]func(p person){
		"one of two passkeys": func(p person) {
			_, pk, _ := r.passkeyWithCodes(t, p.id, p.mfa)
			if c, _ := r.deletePasskey(t, pk, p.mfa); c != 204 {
				t.Fatal(c)
			}
		},
		"a reset": func(p person) { proof(p, "reset", word, 401) }, // mfa_required
		"a change of the password": func(p person) {
			r.call(t, "POST", poPath(p.id, "change_password"), p.mfa, `{"new":"`+word+`"}`, 204, "")
		},
	} {
		p := begin()
		change(p)
		pw := word
		if what == "one of two passkeys" {
			pw = "correct horse battery"
		}
		if c, out := r.byCode(t, p.email, pw, p.codes[1]); r.kept(t, p.id) != 10 || c != 200 {
			t.Errorf("%s: %d codes kept, and one of them signs in: %d %v", what, r.kept(t, p.id), c, out)
		}
	}
	// whoever writes a code for a person with no factor on: it is not there at the commit
	id, _ := r.user(t, "nobody@example.com")
	r.sql(t, `INSERT INTO recovery (user_id, digest) VALUES ($1, encode(sha256('x'), 'hex'))`, id)
	if n := r.kept(t, id); n != 0 {
		t.Errorf("%d codes of a person with no factor", n)
	}
}

// Two at once, each held at the row of the person until both are there. A new set and the delete of the last passkey: never a code with no factor. Two factors of a
// person with no code: one set. One code at two second steps: one login.
// Law: ResetFactors.codes_need_factor
// Law: Mfa.same_code_one_wins
func TestTheCodesAtTheSameMoment(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 200)
	r := newMailRig(t, mails.send)
	ctx := context.Background()
	atOnce := func(id string, acts ...func() (int, map[string]any)) (codes []int, outs []map[string]any) {
		t.Helper()
		r.sql(t, `DELETE FROM attempt`)
		hold, err := r.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = hold.Rollback(ctx) }) // a failure leaves nobody waiting
		if _, err = hold.Exec(ctx, `SELECT FROM users WHERE id = $1 FOR UPDATE`, id); err != nil {
			t.Fatal(err)
		}
		codes, outs = make([]int, len(acts)), make([]map[string]any, len(acts))
		var wg sync.WaitGroup
		for i, act := range acts {
			wg.Go(func() { codes[i], outs[i] = act() })
			identity.WaitForLocks(t, r.pool, i+1)
		}
		if err = hold.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		return codes, outs
	}
	for _, first := range []string{"the new set", "the delete"} {
		email := strings.ReplaceAll(first, " ", "") + "@example.com"
		id, tk := r.user(t, email)
		a, pk, _ := r.passkeyWithCodes(t, id, s(tk, "access_token"))
		mfa := r.byPasskeyAlone(t, a)
		_, _, h := r.do(t, "GET", "/passkeys/"+pk, mfa, "")
		acts := []func() (int, map[string]any){
			func() (int, map[string]any) {
				c, out, _ := r.do(t, "POST", poPath(id, "regenerate_recovery_codes"), mfa, `{}`)
				return c, out
			},
			func() (int, map[string]any) {
				c, out, _ := r.do(t, "DELETE", "/passkeys/"+pk, mfa, "", "If-Match", h.Get("ETag"))
				return c, out
			},
		}
		if first == "the delete" {
			slices.Reverse(acts)
		}
		codes, outs := atOnce(id, acts...)
		if first == "the delete" {
			slices.Reverse(codes)
		}
		if on := r.copyIsTheFold(t, id); on || r.kept(t, id) != 0 || codes[1] != 204 || codes[0] != 200 && codes[0] != 409 {
			t.Errorf("%s first: %v %v, a factor on %v, %d codes", first, codes, outs, on, r.kept(t, id))
		}
	}

	id, tk := r.user(t, "two@example.com")
	a, _, _ := r.passkeyWithCodes(t, id, s(tk, "access_token"))
	mfa := r.byPasskeyAlone(t, a)
	r.sql(t, `UPDATE recovery SET used_at = now()`)
	register := func(token string) func() (int, map[string]any) {
		_, opts := r.beginPasskey(t, id, token)
		body := jsonAny(webauthntest.New(webauthntest.ES256, handleOf(t, id)).RegistrationJSON(s(opts, "challenge"), pkOrigin, pkRP))
		return func() (int, map[string]any) {
			c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, body)
			return c, out
		}
	}
	codes, outs := atOnce(id, register(mfa), register(mfa))
	if n := len(recoveryCodes(outs[0])) + len(recoveryCodes(outs[1])); codes[0] != 201 || codes[1] != 201 || n != 10 || r.kept(t, id) != 10 || r.toldOfCodes(t, "two@example.com") != 2 {
		t.Errorf("two passkeys at once: %v, %d codes answered, %d kept, %d mails, want 10, 10 and 2", codes, n, r.kept(t, id), r.toldOfCodes(t, "two@example.com"))
	}

	code := recoveryCodes(outs[0])
	if len(code) == 0 {
		code = recoveryCodes(outs[1])
	}
	use := func() func() (int, map[string]any) {
		r.sql(t, `DELETE FROM attempt`)
		c, out := r.login(t, "two@example.com", "correct horse battery")
		body := jsonOf(map[string]string{"challenge": secondStepAsked(t, "the password", c, out), "recovery_code": code[0]})
		return func() (int, map[string]any) {
			c, out, _ := r.do(t, "POST", "/auth/login/mfa", "", body)
			return c, out
		}
	}
	if codes, outs = atOnce(id, use(), use()); !slices.Equal(slices.Sorted(slices.Values(codes)), []int{200, 401}) {
		t.Errorf("one code at two second steps: %v %v", codes, outs)
	}
}

// A login of one factor from before the passkey draws no set, and is told of the passkey by the code it is refused with. A person with a passkey alone has no
// authenticator to remove: a code given for it is not judged, not spent and not told of.
// Law: ResetFactors.codes_by_own_factor
// Law: Mfa.remove_needs_authenticator
func TestWhatDrawsNoCodesAndSpendsNone(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	const email = "bob@example.com"
	bob, tk := r.user(t, email)
	before := s(tk, "access_token")
	a, _, codes := r.passkeyWithCodes(t, bob, before)
	mails.notified(t, identity.PurposeFactorAdded)
	state := r.factorState(t)
	r.call(t, "POST", poPath(bob, "regenerate_recovery_codes"), before, `{}`, 403, "mfa_login_required")
	r.call(t, "POST", poPath(bob, "regenerate_recovery_codes"), before, `{"current":"correct horse battery"}`, 403, "mfa_login_required")
	mfa := r.byPasskeyAlone(t, a)
	for _, body := range []string{`{"recovery_code":"` + codes[0] + `"}`, `{"recovery_code":"AAAAA-AAAAA-AAAAA-AAAAA-AAAAAA"}`, `{"code":"123456"}`} {
		r.call(t, "POST", poPath(bob, "remove_authenticator"), mfa, body, 409, "authenticator_not_enabled")
	}
	mails.none(t, "nothing was changed")
	if now := r.factorState(t); now != state || r.toldOfCodes(t, email) != 1 {
		t.Errorf("refusals wrote something:\n%s\n%s", state, now)
	}
	if c, out := r.byCode(t, email, "correct horse battery", codes[0]); c != 200 {
		t.Errorf("the code after them: %d %v", c, out)
	}
	// the wrong codes of a person with passkeys alone end the step they are given to, and lock nothing
	r.sql(t, `DELETE FROM attempt`)
	c, out := r.login(t, email, "correct horse battery")
	step := secondStepAsked(t, "the password", c, out)
	for range 5 {
		r.call(t, "POST", "/auth/login/mfa", "", jsonOf(map[string]string{"challenge": step, "recovery_code": "AAAAA-AAAAA-AAAAA-AAAAA-AAAAAA"}), 401, "invalid_code")
	}
	r.call(t, "POST", "/auth/login/mfa", "", jsonOf(map[string]string{"challenge": step, "recovery_code": codes[1]}), 401, "invalid_code")
	if c, out := r.byCode(t, email, "correct horse battery", codes[1]); c != 200 {
		t.Errorf("a code at the next step: %d %v", c, out)
	}
}

// Bob never had a password, and loses the phone with his one passkey. By a program: the reset by mail sets a password and asks the second step, which a
// code answers. That login is no ground for a new credential; the password and a second code are, and he makes a new passkey and removes the old one. No
// administrator helps, and nobody with his mailbox alone gets as far.
// Law: ResetFactors.code_after_first
// Law: ResetFactors.reset_answers_second_step
func TestALostPhoneIsReplacedWithTheCodes(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	const email, word = "bob@example.com", "bob has a password now"
	bob, tk := r.user(t, email)
	lost, pk, codes := r.passkeyWithCodes(t, bob, s(tk, "access_token"))
	r.sql(t, `DELETE FROM password WHERE user_id = $1`, bob)

	c, out := r.resetByMail(t, mails, email, word)
	step := secondStepAsked(t, "the reset", c, out)
	in := r.call(t, "POST", "/auth/login/mfa", "", jsonOf(map[string]string{"challenge": step, "recovery_code": codes[0]}), 200, "")
	byMail := s(in, "access_token")
	if amr := r.amrOf(t, byMail); !slices.Equal(amr, []string{"email", "otp"}) {
		t.Errorf("the methods of the mail and a code: %v", amr)
	}
	if c, out := r.beginPasskey(t, bob, byMail); c != 403 || s(out, "code") != "mfa_login_required" {
		t.Errorf("that login begins a passkey: %d %v", c, out)
	}
	c, in = r.byCode(t, email, word, codes[1])
	if c != 200 {
		t.Fatalf("the new password and a second code: %d %v", c, in)
	}
	mfa := s(in, "access_token")
	found, _, drawn := r.passkeyWithCodes(t, bob, mfa)
	if c, out := r.deletePasskey(t, pk, mfa); c != 204 || len(drawn) != 0 {
		t.Errorf("the old passkey removed: %d %v, and %d codes drawn", c, out, len(drawn))
	}
	r.alone(t, "the lost phone", lost, 401)
	r.alone(t, "the new one", found, 200)
	if n := r.kept(t, bob); n != 10 {
		t.Errorf("%d codes kept", n)
	}
}

// The same by the pages, with one code: the reset there signs nobody in. The first passkey ends in the page of its codes, which no cache keeps; the form sent
// again shows none and says where new ones are made. The account of a person with passkeys alone says how many are left and makes new ones.
func TestThePagesGiveTheCodesOfAPasskey(t *testing.T) {
	t.Parallel()
	p, r := newFormsRig(t)
	const email, word = "bob@example.com", "bob has a password now"
	bob, _ := r.user(t, email)
	shown := func(a answer) (codes []string) {
		for _, m := range shownCode.FindAllStringSubmatch(a.body, -1) {
			codes = append(codes, m[1])
		}
		return codes
	}
	b := p.signedIn(t, email)
	if a := b.open(t, newPasskey); !strings.Contains(a.body, "You get recovery codes with it") {
		t.Errorf("the page of the first passkey: %s", a.body)
	}
	lost := webauthntest.New(webauthntest.ES256, handleOf(t, bob))
	_, challenge := b.options(t)
	form := lost.RegistrationJSON(challenge, pkOrigin, pkRP)
	a := b.made(t, "Phone", form)
	codes := shown(a)
	if a.code != 200 || len(codes) != 10 || !strings.Contains(a.body, "Your second factor is on.") || !strings.Contains(a.body, `id="copy_codes"`) || strings.Contains(a.body, "authenticator") ||
		a.h.Get("Cache-Control") != "no-store" || a.h.Get("Referrer-Policy") != "no-referrer" || one(t, hiddenRequest, a.body) != "/account?notice=passkey" {
		t.Fatalf("the first passkey: %d %v %s", a.code, a.h, a.body)
	}
	if a = b.made(t, "Phone", form); a.code != 409 || len(shown(a)) != 0 || !strings.Contains(a.body, "Make new recovery codes") || !strings.Contains(a.body, `id="account_link" href="/account"`) {
		t.Errorf("the form once more: %d %s", a.code, a.body)
	}
	if ids, _ := r.passkeys(t, bob); len(ids) != 1 || r.kept(t, bob) != 10 {
		t.Errorf("the form once more made %d passkeys, %d codes", len(ids), r.kept(t, bob))
	}
	if a = b.open(t, "/consent?request="+url.QueryEscape("/account?notice=passkey")); a.code != 303 || a.to != "/account?notice=passkey" {
		t.Errorf("the way on: %d %q", a.code, a.to)
	}
	a = b.open(t, "/account?notice=passkey")
	for _, want := range []string{"Your passkey is ready.", "10 left.", `id="codes_link" href="/account/codes"`, "you need your password and a recovery code"} {
		if !strings.Contains(a.body, want) || len(shown(a)) != 0 {
			t.Errorf("the account lacks %q: %s", want, a.body)
		}
	}

	// the phone is gone
	r.sql(t, `DELETE FROM password WHERE user_id = $1`, bob)
	c, out := r.resetByMail(t, r.mails, email, word) // (as the page does, which gives no login: TestAForgottenPassword)
	secondStepAsked(t, "the reset", c, out)
	b = p.tab()
	b.open(t, "/login?return=%2Faccount%2Fpasskey")
	r.sql(t, `DELETE FROM attempt`)
	a = b.form(t, "/login", url.Values{"request": {newPasskey}, "username": {email}, "password": {word}})
	a = b.form(t, "/mfa", url.Values{"request": {newPasskey}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {codes[0]}})
	if a.code != 303 || a.to != newPasskey {
		t.Fatalf("the new password and a code: %d %q %s", a.code, a.to, a.body)
	}
	b.makes(t, "New phone", webauthntest.New(webauthntest.EdDSA, handleOf(t, bob)))
	if a = b.open(t, "/account"); !strings.Contains(a.body, "9 left.") {
		t.Errorf("the account after it: %s", a.body)
	}
	a = b.form(t, newCodes, url.Values{})
	if fresh := shown(a); a.code != 200 || len(fresh) != 10 || !strings.Contains(a.body, "the ones you had before do not work any more") || slices.Contains(fresh, codes[1]) || r.toldOfCodes(t, email) != 2 {
		t.Errorf("new codes: %d %s, %d mails", a.code, a.body, r.toldOfCodes(t, email))
	}
	ids, _ := r.passkeys(t, bob)
	for i, id := range ids {
		a = b.open(t, removeIt+"?id="+id)
		if last := i == len(ids)-1; strings.Contains(a.body, "Your recovery codes end with it.") != last {
			t.Errorf("the question before passkey %d of %d is removed: %s", i+1, len(ids), a.body)
		}
		if a = b.form(t, removeIt, url.Values{"id": {id}}); a.code != 303 {
			t.Fatalf("the removal: %d %s", a.code, a.body)
		}
	}
	if a = b.open(t, "/account"); r.kept(t, bob) != 0 || strings.Contains(a.body, "codes_link") {
		t.Errorf("with no factor on: %d codes, %s", r.kept(t, bob), a.body)
	}
}

// before080 are the two functions of v0.8.0 that identity.sql has changed since, as they were: the codes belonged to the authenticator, and each route that ended
// it deleted them.
const before080 = `
CREATE OR REPLACE FUNCTION identity.end_credentials(uid uuid, proof boolean) RETURNS void LANGUAGE sql AS $$
  UPDATE public.token SET deleted_at = now(), deleted_by = NULLIF(current_setting('z0.actor', true), '') WHERE actor_id = uid AND deleted_at IS NULL;
  DELETE FROM public.otp WHERE user_id = uid AND used_at IS NULL;
  DELETE FROM public.password WHERE user_id = uid AND proof;
  DELETE FROM public.recovery WHERE user_id = uid AND proof;
  DELETE FROM public.mfa WHERE user_id = uid AND proof;
$$;
CREATE OR REPLACE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET mfa_confirmed_at = v.mfa_confirmed_at, recovery_codes_left = v.recovery_codes_left, authenticator_confirm_until = v.authenticator_confirm_until,
      authenticator_locked_until = v.authenticator_locked_until
  FROM (
    SELECT
      identity.factor_copy(uid) AS mfa_confirmed_at,
      CASE WHEN identity.totp_on(uid) THEN nullif((SELECT count(*) FROM public.recovery r WHERE r.user_id = uid AND r.used_at IS NULL AND r.deleted_at IS NULL), 0) END AS recovery_codes_left,
      CASE WHEN NOT identity.totp_on(uid) AND f.created_at > identity.cut('F', uid) THEN f.pending_until END AS authenticator_confirm_until,
      CASE WHEN identity.totp_on(uid) THEN f.locked_until END AS authenticator_locked_until
    FROM public.users x LEFT JOIN public.mfa f ON f.user_id = x.id AND f.deleted_at IS NULL
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.mfa_confirmed_at, u.recovery_codes_left, u.authenticator_confirm_until, u.authenticator_locked_until)
    IS DISTINCT FROM (v.mfa_confirmed_at, v.recovery_codes_left, v.authenticator_confirm_until, v.authenticator_locked_until)
$$;`

// The people of an application of v0.8.0, with an authenticator, a passkey, both or neither, after the migration, which is the SQL file alone: each signs in as
// before, the codes of an authenticator are the person's now, all of them, and whoever has a passkey alone gets none by it, and no mail, until they ask or add a factor.
func TestThePeopleOfV080SignInAsBefore(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	r.sql(t, before080)
	const pw = "correct horse battery"
	type person struct {
		id, email string
		key       *webauthntest.Authenticator
		secret    []byte
		codes     []string
	}
	people := map[string]*person{}
	for _, name := range []string{"authenticator", "passkey", "both", "neither"} {
		p := &person{email: name + "@example.com"}
		id, tk := r.user(t, p.email)
		p.id = id
		token := s(tk, "access_token")
		if name == "authenticator" || name == "both" {
			p.secret, p.codes = r.confirmed(t, token)
			r.sql(t, `UPDATE mfa SET last_step = 0`)
		}
		if name == "passkey" || name == "both" {
			p.key = webauthntest.New(webauthntest.ES256, handleOf(t, id))
			r.mustAddPasskey(t, id, token, p.key)
		}
		if name == "passkey" { // v0.8.0 drew none for it
			r.sql(t, `DELETE FROM recovery WHERE user_id = $1`, id)
		}
		people[name] = p
	}
	r.sql(t, `DELETE FROM mails`)
	state := func() string {
		t.Helper()
		var out string
		if err := r.pool.QueryRow(t.Context(), `SELECT string_agg(concat_ws(' ', email, mfa_confirmed_at, recovery_codes_left, (SELECT string_agg(digest, ',' ORDER BY digest) FROM recovery WHERE user_id = u.id)), E'\n' ORDER BY email) FROM users u`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := state()
	today, err := identity.SQL(r.m.Resources())
	if err != nil {
		t.Fatal(err)
	}
	r.sql(t, today)
	if now := state(); now != before {
		t.Errorf("the migration changed the people:\n%s\n%s", before, now)
	}
	if c, out := r.login(t, people["neither"].email, pw); c != 200 {
		t.Errorf("neither: %d %v", c, out)
	}
	for _, name := range []string{"authenticator", "both"} {
		p := people[name]
		r.sql(t, `DELETE FROM attempt`)
		c, out := r.login(t, p.email, pw)
		r.call(t, "POST", "/auth/login/mfa", "", jsonOf(map[string]string{"challenge": secondStepAsked(t, name, c, out), "code": r.code(t, p.secret, 0)}), 200, "")
		if c, out := r.byCode(t, p.email, pw, p.codes[0]); c != 200 {
			t.Errorf("%s, a code of before: %d %v", name, c, out)
		}
	}
	for _, name := range []string{"passkey", "both"} {
		p := people[name]
		r.alone(t, name, p.key, 200)
		c, out := r.login(t, p.email, pw)
		if c, out = r.passkeyLogin(t, p.key, secondStepAsked(t, name, c, out)); c != 200 {
			t.Errorf("%s, as the second step: %d %v", name, c, out)
		}
	}
	bob := people["passkey"]
	if n := r.kept(t, bob.id); n != 0 || r.toldOfCodes(t, bob.email) != 0 {
		t.Fatalf("a person with a passkey alone has %d codes that nobody asked for", n)
	}
	if n := len(recoveryCodes(r.call(t, "POST", poPath(bob.id, "regenerate_recovery_codes"), r.byPasskeyAlone(t, bob.key), `{}`, 200, ""))); n != 10 || r.toldOfCodes(t, bob.email) != 1 {
		t.Errorf("the codes the person asked for: %d, %d mails", n, r.toldOfCodes(t, bob.email))
	}
	both := people["both"] // the codes of before outlive the authenticator beside a passkey, and no longer the last factor
	mfa := r.byPasskeyAlone(t, both.key)
	r.call(t, "POST", poPath(both.id, "remove_authenticator"), mfa, `{"recovery_code":"`+both.codes[1]+`"}`, 204, "")
	if c, _ := r.byCode(t, both.email, pw, both.codes[2]); c != 200 {
		t.Errorf("a code of before beside the passkey: %d", c)
	}
}

// An application that writes its own mails does not know the purpose of the codes. Its Transport refuses the message: that is after the commit, so a factor and its
// codes are made as always, and the row of the mail waits for its next try. Its table of mail lists the purposes of before: the factor is added with its codes all
// the same, the person is told of the factor, and the log has the refusal; new codes that nobody can be told of are not made.
func TestAnApplicationWithNoWordsForTheCodes(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, func(ctx context.Context, m mail.Message) error {
		if m.Purpose == identity.PurposeRecoveryCodesMade {
			return fmt.Errorf("no text for %s: %w", m.Purpose, mail.ErrPermanent)
		}
		return mails.send(ctx, m)
	})
	bob, tk := r.user(t, "bob@example.com")
	if _, _, codes := r.passkeyWithCodes(t, bob, s(tk, "access_token")); len(codes) != 10 {
		t.Fatalf("a passkey: %d codes", len(codes))
	}
	mails.notified(t, identity.PurposeFactorAdded)
	eventually(t, "the mail with no text is not ended", func() bool {
		return r.count(t, `SELECT count(*) FROM mails WHERE purpose = '`+identity.PurposeRecoveryCodesMade+`' AND status = 'failed'`) == 1
	})

	setTable(t, r.srv.URL, "mail", rowsTable("", `{"key":"the-mails-we-know","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"},
		{"field":"purpose","in":["verify","reset","factor_added","factor_removed","recovery_code_used"]}]},"then":{"effect":"allow"}}`, mailEnds))
	ann, tk := r.user(t, "ann@example.com")
	a, _, codes := r.passkeyWithCodes(t, ann, s(tk, "access_token"))
	mails.notified(t, identity.PurposeFactorAdded)
	if len(codes) != 10 || r.kept(t, ann) != 10 || r.toldOfCodes(t, "ann@example.com") != 0 {
		t.Errorf("a passkey under a table that lists the purposes: %d codes, %d kept, %d mails", len(codes), r.kept(t, ann), r.toldOfCodes(t, "ann@example.com"))
	}
	cat, tk := r.user(t, "cat@example.com")
	if _, codes := r.confirmed(t, s(tk, "access_token")); len(codes) != 10 || r.kept(t, cat) != 10 {
		t.Errorf("an authenticator under it: %d codes", len(codes))
	}
	state := r.factorState(t)
	r.call(t, "POST", poPath(ann, "regenerate_recovery_codes"), r.byPasskeyAlone(t, a), `{}`, 403, "forbidden")
	if now := r.factorState(t); now != state {
		t.Errorf("new codes nobody is told of were made:\n%s\n%s", state, now)
	}
}
