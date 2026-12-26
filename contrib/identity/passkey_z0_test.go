// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// The tests of the passkeys, the cases of Z0laws/Passkey.lean (PK-1 to PK-14), each named after what it proves. The rig's resource is
// http://localhost, so the RP ID is localhost and the one origin http://localhost (the defaults of identity.WithPasskeys).

const (
	pkOrigin = "http://localhost"
	pkRP     = "localhost"
)

// handleOf is the user handle of a user's passkeys: the 16 bytes of the id.
func handleOf(t *testing.T, id string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	if err != nil || len(b) != 16 {
		t.Fatalf("an id %q", id)
	}
	return b
}

func jsonAny(v any) string { b, _ := json.Marshal(v); return string(b) }

// beginPasskey is POST /users/{id}/begin_passkey.
func (r *tokRig) beginPasskey(t *testing.T, id, token string) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/users/"+id+"/begin_passkey", token, `{}`)
	return c, out
}

// finishPasskey is POST /users/{id}/add_passkey with a's answer to the options' challenge.
func (r *tokRig) finishPasskey(t *testing.T, id, token, challenge string, a *webauthntest.Authenticator) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(a.RegistrationJSON(challenge, pkOrigin, pkRP)))
	return c, out
}

// addPasskey registers a's credential for the user id with token: begin, then add. It returns the status and the answer of add.
func (r *tokRig) addPasskey(t *testing.T, id, token string, a *webauthntest.Authenticator) (int, map[string]any) {
	t.Helper()
	c, opts := r.beginPasskey(t, id, token)
	if c != 200 {
		t.Fatalf("begin_passkey: %d %v", c, opts)
	}
	return r.finishPasskey(t, id, token, s(opts, "challenge"), a)
}

// mustAddPasskey is addPasskey that must make a passkey; it returns its id.
func (r *tokRig) mustAddPasskey(t *testing.T, id, token string, a *webauthntest.Authenticator) string {
	t.Helper()
	c, out := r.addPasskey(t, id, token, a)
	if c != 201 || s(out, "passkey_id") == "" {
		t.Fatalf("add_passkey: %d %v", c, out)
	}
	return s(out, "passkey_id")
}

// passkeyOptions is POST /auth/login/passkey/options, for a second step when pending is not empty.
func (r *tokRig) passkeyOptions(t *testing.T, pending string) (int, map[string]any) {
	t.Helper()
	body := `{}`
	if pending != "" {
		body = jsonOf(map[string]string{"challenge": pending})
	}
	c, out, _ := r.do(t, "POST", "/auth/login/passkey/options", "", body)
	return c, out
}

// assertion is a's answer to new options (a second step of pending when not empty), ready to post.
func (r *tokRig) assertion(t *testing.T, a *webauthntest.Authenticator, pending string) map[string]any {
	t.Helper()
	c, opts := r.passkeyOptions(t, pending)
	if c != 200 {
		t.Fatalf("options: %d %v", c, opts)
	}
	body := a.AuthenticationJSON(s(opts, "challenge"), pkOrigin, pkRP)
	if pending != "" {
		body["challenge"] = pending
	}
	return body
}

// postAssertion is POST /auth/login/passkey with body; the throttle is emptied first.
func (r *tokRig) postAssertion(t *testing.T, body map[string]any) (int, map[string]any) {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	c, out, _ := r.do(t, "POST", "/auth/login/passkey", "", jsonAny(body))
	return c, out
}

// passkeyLogin signs in with a, a second step of pending when not empty.
func (r *tokRig) passkeyLogin(t *testing.T, a *webauthntest.Authenticator, pending string) (int, map[string]any) {
	t.Helper()
	return r.postAssertion(t, r.assertion(t, a, pending))
}

// deletePasskey is DELETE /passkeys/{id} with the ETag the token reads ("1" when it reads none).
func (r *tokRig) deletePasskey(t *testing.T, id, token string) (int, map[string]any) {
	t.Helper()
	_, _, h := r.do(t, "GET", "/passkeys/"+id, token, "")
	c, out, _ := r.do(t, "DELETE", "/passkeys/"+id, token, "", "If-Match", cmp.Or(h.Get("ETag"), `"1"`))
	return c, out
}

// passkeyUser is a user with a fresh login (a password, no factor) and an authenticator of theirs, its passkey registered.
func passkeyUser(t *testing.T, r *tokRig, email string) (id, token string, a *webauthntest.Authenticator, pk string) {
	t.Helper()
	id, tk := r.user(t, email)
	token = s(tk, "access_token")
	a = webauthntest.New(webauthntest.ES256, handleOf(t, id))
	return id, token, a, r.mustAddPasskey(t, id, token, a)
}

// amrOf is the methods of the login a token belongs to.
func (r *tokRig) amrOf(t *testing.T, token string) []string {
	t.Helper()
	var amr string
	if err := r.pool.QueryRow(context.Background(), `SELECT amr FROM token WHERE digest = encode(sha256(convert_to($1, 'UTF8')), 'hex')`, token).Scan(&amr); err != nil {
		t.Fatal(err)
	}
	return strings.Fields(amr)
}

// copyIsTheFold says users.mfa_confirmed_at is the fold of the user's live factors (identity.factor_copy), and returns whether a factor is on.
func (r *tokRig) copyIsTheFold(t *testing.T, id string) bool {
	t.Helper()
	var same, on bool
	if err := r.pool.QueryRow(context.Background(), `SELECT mfa_confirmed_at IS NOT DISTINCT FROM identity.factor_copy(id), identity.factor_on(id) FROM users WHERE id = $1`, id).Scan(&same, &on); err != nil {
		t.Fatal(err)
	}
	if !same {
		t.Fatal("users.mfa_confirmed_at is not the fold of the live factors")
	}
	return on
}

// PK-1: ONE function, factor_copy, is the newest confirmation of the live factors, and users.mfa_confirmed_at holds it: with a TOTP and a passkey,
// removing either leaves the factor on, the column the other's stamp; removing both leaves NULL (IdentityPredicates.factor_on_set; the control
// clear_on_remove_breaks is the old Hook, which cleared the column on remove_authenticator whatever else was on).
func TestTheFactorCopyIsTheNewestLiveFactor(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, _, a, pk := passkeyUser(t, r, "ann@example.com")
	stamp := func() (copy, totp, passkey string) {
		t.Helper()
		if err := r.pool.QueryRow(context.Background(), `SELECT coalesce(u.mfa_confirmed_at::text, ''), coalesce((SELECT confirmed_at::text FROM mfa WHERE user_id = u.id), ''),
			coalesce((SELECT max(created_at)::text FROM passkeys WHERE user_id = u.id AND deleted_at IS NULL), '') FROM users u WHERE u.id = $1`, id).Scan(&copy, &totp, &passkey); err != nil {
			t.Fatal(err)
		}
		return
	}
	if c, _, p := stamp(); c == "" || c != p || !r.copyIsTheFold(t, id) {
		t.Fatalf("a passkey alone: the copy %q, the passkey %q", c, p)
	}
	// a login of two factors (the passkey), then the TOTP: both on, the copy the newer
	_, out := r.passkeyLogin(t, a, "")
	mfa := s(out, "access_token")
	secret, _ := r.confirmed(t, mfa)
	if c, tt, p := stamp(); c == "" || c != max(tt, p) || !r.copyIsTheFold(t, id) {
		t.Fatalf("both: the copy %q, the TOTP %q, the passkey %q", c, tt, p)
	}
	r.sql(t, `UPDATE mfa SET last_step = 0`) // the confirm spent this step
	r.call(t, "DELETE", "/auth/mfa", mfa, `{"code":"`+r.code(t, secret, 0)+`"}`, 204, "")
	if c, tt, p := stamp(); tt != "" || c != p || !r.copyIsTheFold(t, id) {
		t.Fatalf("the TOTP removed: the copy %q, the passkey %q", c, p)
	}
	_, _ = r.confirmed(t, mfa)
	if c, _ := r.deletePasskey(t, pk, mfa); c != 204 {
		t.Fatalf("the passkey's delete: %d", c)
	}
	if c, tt, p := stamp(); p != "" || c != tt || c == "" || !r.copyIsTheFold(t, id) {
		t.Fatalf("the passkey removed: the copy %q, the TOTP %q", c, tt)
	}
	r.sql(t, `DELETE FROM mfa WHERE user_id = $1`, id)
	if c, _, _ := stamp(); c != "" || r.copyIsTheFold(t, id) {
		t.Fatalf("both removed: the copy %q", c)
	}
}

// PK-2: every transaction that writes a factor (a TOTP confirmed or removed, a passkey registered or deleted) or a mark of the user (a factor reset,
// a credential change) writes the copy again in that transaction, from the rows: none clears it by hand. The copy is what factor_on, the second
// step of a login and the credential-write check read: a passkey alone makes a password login ask for its second step.
func TestEveryFactorWriterRecomputesTheCopy(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, _, a, _ := passkeyUser(t, r, "ann@example.com")
	if !r.copyIsTheFold(t, id) {
		t.Fatal("a registration leaves no factor on")
	}
	if c, out := r.login(t, "ann@example.com", "correct horse battery"); c != 401 || s(out, "code") != "mfa_required" {
		t.Fatalf("a password login of a user with a passkey: %d %v, want the second step", c, out)
	}
	// a credential change: cut K just above the passkey (its own stamp, never a clock: the module stamps with the request's instant)
	r.sql(t, `UPDATE users SET credentials_changed_at = (SELECT max(created_at) FROM passkeys WHERE user_id = $1) + interval '1 microsecond' WHERE id = $1`, id)
	if r.copyIsTheFold(t, id) {
		t.Fatal("a credential change leaves the cut passkey on")
	}
	if c, out := r.login(t, "ann@example.com", "correct horse battery"); c != 200 {
		t.Fatalf("a password login after the cut: %d %v", c, out)
	}
	_, tk := r.login(t, "ann@example.com", "correct horse battery")
	b := webauthntest.New(webauthntest.EdDSA, handleOf(t, id))
	r.mustAddPasskey(t, id, s(tk, "access_token"), b)
	if !r.copyIsTheFold(t, id) {
		t.Fatal("a registration after the cut leaves no factor on")
	}
	r.sql(t, `UPDATE users SET factors_reset_at = $2 WHERE id = $1`, id, time.Now()) // a factor reset's mark, raised above every row issued
	if r.copyIsTheFold(t, id) {
		t.Fatal("a factor reset leaves the passkey on")
	}
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("the passkey cut by the credential change logs in: %d", c)
	}
}

// PK-3: a challenge is one row, spent by the ceremony that presents it, bound to its purpose, its user and the session that began a registration:
// the same answer twice, two at once, another attempt's or user's challenge, the other purpose's, an expired one and a challenge begun in another
// session of the same user (fresh, with mfa) are refused (Passkey.challenge_once, challenge_bound, finish_from_other_session).
func TestAPasskeyChallengeServesOnceAndItsOwnCeremony(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	token := s(tk, "access_token")
	a := webauthntest.New(webauthntest.ES256, handleOf(t, id))
	_, opts := r.beginPasskey(t, id, token)
	reg := a.RegistrationJSON(s(opts, "challenge"), pkOrigin, pkRP)
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(reg)); c != 201 {
		t.Fatalf("the registration: %d %v", c, out)
	}
	b := webauthntest.New(webauthntest.ES256, handleOf(t, id))
	b.ID = a.ID
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(b.RegistrationJSON(s(opts, "challenge"), pkOrigin, pkRP))); c != 400 || s(out, "code") != "invalid_passkey" {
		t.Errorf("the registration's challenge again: %d %v", c, out)
	}
	// an assertion's challenge serves once, two at once included
	body := r.assertion(t, a, "")
	c, first := r.postAssertion(t, body)
	if c != 200 {
		t.Fatalf("the login: %d %v", c, first)
	}
	mfa := s(first, "access_token") // a factor is on now: a registration needs a login of two factors
	if c, _ := r.postAssertion(t, body); c != 401 {
		t.Errorf("the same assertion again: %d", c)
	}
	a.Count++
	body = r.assertion(t, a, "")
	var wg sync.WaitGroup
	codes := make([]int, 8)
	r.sql(t, `DELETE FROM attempt`)
	for i := range codes {
		wg.Go(func() { codes[i], _, _ = r.do(t, "POST", "/auth/login/passkey", "", jsonAny(body)) })
	}
	wg.Wait()
	if n := len(slices.DeleteFunc(slices.Clone(codes), func(c int) bool { return c != 200 })); n != 1 {
		t.Errorf("8 posts of one assertion at once: %v, want one 200", codes)
	}
	// the other purpose: a registration's challenge answered as a login, a login's as a registration
	_, opts = r.beginPasskey(t, id, mfa)
	a.Count++
	if c, _ := r.postAssertion(t, a.AuthenticationJSON(s(opts, "challenge"), pkOrigin, pkRP)); c != 401 {
		t.Errorf("a registration's challenge as a login's: %d", c)
	}
	_, lopts := r.passkeyOptions(t, "")
	if c, _ := r.finishPasskey(t, id, mfa, s(lopts, "challenge"), webauthntest.New(webauthntest.ES256, nil)); c != 400 {
		t.Errorf("a login's challenge as a registration's: %d", c)
	}
	// expired
	_, opts = r.beginPasskey(t, id, mfa)
	r.sql(t, `UPDATE passkey_challenge SET expires_at = now() - interval '1 second'`)
	if c, _ := r.finishPasskey(t, id, mfa, s(opts, "challenge"), webauthntest.New(webauthntest.ES256, nil)); c != 400 {
		t.Errorf("an expired challenge: %d", c)
	}
	// another user's: bob's challenge finished by ann
	bob, btk := r.user(t, "bob@example.com")
	_, bopts := r.beginPasskey(t, bob, s(btk, "access_token"))
	if c, _ := r.finishPasskey(t, id, mfa, s(bopts, "challenge"), webauthntest.New(webauthntest.ES256, nil)); c != 400 {
		t.Errorf("another user's challenge: %d", c)
	}
	// another session of the same user, fresh and of two factors (a second passkey login): refused, and it does not spend the challenge,
	// which the session that began it still finishes
	_, opts = r.beginPasskey(t, id, mfa)
	a.Count++
	_, other := r.passkeyLogin(t, a, "")
	if c, out := r.finishPasskey(t, id, s(other, "access_token"), s(opts, "challenge"), webauthntest.New(webauthntest.ES256, handleOf(t, id))); c != 400 {
		t.Errorf("a challenge begun in another session: %d %v", c, out)
	}
	if c, out := r.finishPasskey(t, id, mfa, s(opts, "challenge"), webauthntest.New(webauthntest.ES256, handleOf(t, id))); c != 201 {
		t.Errorf("the challenge from the session that began it: %d %v", c, out)
	}
	// a second step's challenge answers no login by the passkey alone, and a first factor's answers no second step
	if c, out := r.login(t, "ann@example.com", "correct horse battery"); c != 401 || s(out, "challenge") == "" {
		t.Fatalf("a password login: %d %v", c, out)
	} else {
		pending := s(out, "challenge")
		step := r.assertion(t, a, pending)
		delete(step, "challenge")
		if c, _ := r.postAssertion(t, step); c != 401 {
			t.Errorf("a second step's challenge as a login: %d", c)
		}
		first := r.assertion(t, a, "")
		first["challenge"] = pending
		if c, _ := r.postAssertion(t, first); c != 401 {
			t.Errorf("a login's challenge as a second step: %d", c)
		}
	}
}

// PK-4: a registration is verified in add_passkey's transaction, each check of §7.1 and the credential-write check at its commit; a response failing one is
// refused and writes no credential: its type, origin, RP ID, UP, UV, BE/BS, a credential id longer than 1023 bytes, an unknown challenge, and a
// passkey that would be made at or below the user's cut K (a step-up: nothing is written).
func TestARegistrationIsVerifiedInItsTransaction(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	token := s(tk, "access_token")
	none := func(name string) {
		t.Helper()
		if n := r.count(t, `SELECT count(*) FROM passkeys`) + r.count(t, `SELECT count(*) FROM passkey_credential`); n != 0 {
			t.Fatalf("%s: %d rows written", name, n)
		}
	}
	for name, breakIt := range map[string]func(a *webauthntest.Authenticator) (origin, rp string){
		"type":        func(a *webauthntest.Authenticator) (string, string) { a.Type = "webauthn.get"; return pkOrigin, pkRP },
		"origin":      func(*webauthntest.Authenticator) (string, string) { return "http://localhost:9999", pkRP },
		"rpIdHash":    func(*webauthntest.Authenticator) (string, string) { return pkOrigin, "example.com" },
		"UP":          func(a *webauthntest.Authenticator) (string, string) { a.UP = false; return pkOrigin, pkRP },
		"UV":          func(a *webauthntest.Authenticator) (string, string) { a.UV = false; return pkOrigin, pkRP },
		"BE 0 BS 1":   func(a *webauthntest.Authenticator) (string, string) { a.BE, a.BS = false, true; return pkOrigin, pkRP },
		"id too long": func(a *webauthntest.Authenticator) (string, string) { a.ID = make([]byte, 1024); return pkOrigin, pkRP },
	} {
		a := webauthntest.New(webauthntest.ES256, handleOf(t, id))
		origin, rp := breakIt(a)
		_, opts := r.beginPasskey(t, id, token)
		c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(a.RegistrationJSON(s(opts, "challenge"), origin, rp)))
		if c != 400 || s(out, "code") != "invalid_passkey" {
			t.Errorf("%s: %d %v, want 400 invalid_passkey", name, c, out)
		}
		none(name)
	}
	if c, _ := r.finishPasskey(t, id, token, "bm90LWEtY2hhbGxlbmdl", webauthntest.New(webauthntest.ES256, nil)); c != 400 {
		t.Errorf("an unknown challenge: %d", c)
	}
	none("an unknown challenge")
	_, opts := r.beginPasskey(t, id, token)
	r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 hour' WHERE id = $1`, id) // cut K above the passkey's instant
	r.sql(t, `UPDATE token SET created_at = now() + interval '2 hours' WHERE actor_id = $1`, id)      // the login stays above its cut S
	if c, out := r.finishPasskey(t, id, token, s(opts, "challenge"), webauthntest.New(webauthntest.ES256, handleOf(t, id))); c != 401 {
		t.Errorf("a passkey at or below the cut K: %d %v, want the step-up", c, out)
	}
	none("at the cut")
}

// PK-5: a credential id is registered once, over every row, a deleted passkey's included: bob's registration of ann's credential id (any key) is
// a 409, and ann's authenticator after she deleted its passkey is a 409 too, never a 500 (Passkey.cid_unique).
func TestACredentialIdIsRegisteredOnce(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ann, annToken, a, pk := passkeyUser(t, r, "ann@example.com")
	bob, btk := r.user(t, "bob@example.com")
	thief := webauthntest.New(webauthntest.EdDSA, handleOf(t, bob))
	thief.ID = a.ID
	if c, out := r.addPasskey(t, bob, s(btk, "access_token"), thief); c != 409 || s(out, "code") != "passkey_registered" {
		t.Errorf("bob registers ann's credential id: %d %v", c, out)
	}
	_, out := r.passkeyLogin(t, a, "")
	mfa := s(out, "access_token")
	if c, _ := r.deletePasskey(t, pk, mfa); c != 204 { // ann has her password still
		t.Fatalf("the delete: %d", c)
	}
	if c, out := r.addPasskey(t, ann, mfa, a); c != 409 {
		t.Errorf("the deleted passkey's credential id again: %d %v", c, out)
	}
	_ = annToken
}

// PK-6: an assertion logs in the record's own user, and only through every check of §7.2: an attacker's passkey with the victim's userHandle, an
// assertion with no userHandle and a UP-only one (UV 0) are refused; a passkey still logs in after end_sessions (cut S), and not after a factor
// reset (cut K) (Passkey.asserts_own_user, handle_missing_refused, up_only_refused, cutS_keeps_passkey, cut_kills_passkey).
func TestAPasskeyLogsInOnlyItsOwnUser(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ann, _, a, _ := passkeyUser(t, r, "ann@example.com")
	mallory, _, m, _ := passkeyUser(t, r, "mallory@example.com")
	c, out := r.passkeyLogin(t, a, "")
	if c != 200 || r.tokenUser(t, s(out, "access_token")) != ann {
		t.Fatalf("ann's passkey: %d %v", c, out)
	}
	m.UserHandle = handleOf(t, ann)
	if c, _ := r.passkeyLogin(t, m, ""); c != 401 {
		t.Errorf("mallory's passkey with ann's handle: %d", c)
	}
	m.UserHandle = nil
	if c, _ := r.passkeyLogin(t, m, ""); c != 401 {
		t.Errorf("no userHandle: %d", c)
	}
	m.UserHandle, m.UV = handleOf(t, mallory), false
	if c, _ := r.passkeyLogin(t, m, ""); c != 401 {
		t.Errorf("a UP-only assertion: %d", c)
	}
	// the marks as the module writes them: the request's instant (the app's clock), raised by mark_floor above every row issued
	r.sql(t, `UPDATE users SET sessions_valid_after = $2 WHERE id = $1`, ann, time.Now()) // end_sessions: cut S
	if c, _ := r.passkeyLogin(t, a, ""); c != 200 {
		t.Errorf("a passkey after end_sessions: %d", c)
	}
	r.sql(t, `UPDATE users SET factors_reset_at = $2 WHERE id = $1`, ann, time.Now()) // a factor reset: cut K
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("a passkey after a factor reset: %d", c)
	}
}

// PK-7: the counter of §6.1.1, as SimpleWebAuthn applies it: 0, 0, 0 accepted; 5 then 7 accepted, then 6 and 7 refused; a stored 5 and a new 0
// refused; an accepted assertion writes its count (Passkey.sign_count_floor, clone_detected).
func TestTheSignCountMustGrow(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, _, a, _ := passkeyUser(t, r, "ann@example.com")
	for i, step := range []struct {
		count uint32
		ok    bool
	}{{0, true}, {0, true}, {5, true}, {7, true}, {6, false}, {7, false}, {0, false}, {8, true}} {
		a.Count = step.count
		if c, _ := r.passkeyLogin(t, a, ""); (c == 200) != step.ok {
			t.Errorf("step %d, count %d: %d, want accepted %v", i, step.count, c, step.ok)
		}
	}
	if n := r.count(t, `SELECT sign_count FROM passkey_credential`); n != 8 {
		t.Errorf("the stored count is %d, want 8", n)
	}
}

// PK-8: BE is written once and compared at every assertion; BS follows: an assertion with BE flipped is refused, and a BS of 1 after a
// registration of 0 is stored (Passkey.be_immutable, flags_valid).
func TestBackupEligibilityIsFixedAndTheStateFollows(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	a := webauthntest.New(webauthntest.ES256, handleOf(t, id))
	a.BS = false
	pk := r.mustAddPasskey(t, id, s(tk, "access_token"), a)
	state := func() bool {
		t.Helper()
		_, out, _ := r.do(t, "GET", "/passkeys/"+pk, s(tk, "access_token"), "")
		v, _ := out["backup_state"].(bool)
		return v
	}
	if state() {
		t.Fatal("a registration with BS 0 shows backed up")
	}
	a.BE = false
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("BE flipped: %d", c)
	}
	a.BE, a.BS = true, true
	if c, _ := r.passkeyLogin(t, a, ""); c != 200 || !state() {
		t.Errorf("BS 0 to 1: %d, backed up %v", c, state())
	}
	if n := r.count(t, `SELECT count(*) FROM passkey_credential WHERE backup_eligible`); n != 1 {
		t.Errorf("the stored BE changed: %d", n)
	}
}

// PK-9: the options of a login name no user: the same JSON before and after an account with a passkey exists, but for the challenge, and a
// body that names an address is refused like any member the route does not read.
func TestPasskeyOptionsNameNoUser(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	strip := func(m map[string]any) string {
		m = maps.Clone(m)
		delete(m, "challenge")
		return jsonAny(m)
	}
	c, before := r.passkeyOptions(t, "")
	passkeyUser(t, r, "ann@example.com")
	_, after := r.passkeyOptions(t, "")
	if c != 200 || strip(before) != strip(after) || s(before, "challenge") == s(after, "challenge") || len(s(before, "challenge")) != 43 {
		t.Errorf("the options: %v and %v", before, after)
	}
	if before["userVerification"] != "required" || before["rpId"] != pkRP || len(before["allowCredentials"].([]any)) != 0 {
		t.Errorf("the options: %v", before)
	}
	if c, _, _ := r.do(t, "POST", "/auth/login/passkey/options", "", `{"email":"ann@example.com"}`); c != 400 {
		t.Errorf("options naming an address: %d", c)
	}
}

// PK-10: a DELETE is a soft delete that nothing restores: the authenticator's assertion is refused after it, and the resource has no restore
// (Passkey.deleted_verifies_nothing).
func TestADeletedPasskeyVerifiesNothingAndStaysDeleted(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, _, a, pk := passkeyUser(t, r, "ann@example.com")
	_, out := r.passkeyLogin(t, a, "")
	mfa := s(out, "access_token")
	if c, out := r.deletePasskey(t, pk, mfa); c != 204 {
		t.Fatalf("the delete: %d %v", c, out)
	}
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("a deleted passkey logs in: %d", c)
	}
	if c, _, _ := r.do(t, "POST", "/passkeys/"+pk+"/restore", mfa, ""); c/100 == 2 {
		t.Errorf("a restore of a passkey: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("%d live passkeys", n)
	}
}

// PK-11: the public key, the counter and the credential id are kept, not sealed, and shown to nobody: a GET shows id, name, aaguid, transports,
// backup_state, created_at and last_used_at; a PATCH writes name only (Passkey.pk_gives_no_authority).
func TestAPasskeyShowsNoKeyAndRenamesOnly(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, token, a, pk := passkeyUser(t, r, "ann@example.com")
	_, out := r.passkeyLogin(t, a, "")
	c, got, h := r.do(t, "GET", "/passkeys/"+pk, token, "")
	if c != 200 {
		t.Fatalf("GET: %d %v", c, got)
	}
	for _, k := range []string{"id", "name", "aaguid", "transports", "backup_state", "created_at", "last_used_at"} {
		if _, ok := got[k]; !ok {
			t.Errorf("GET lacks %s: %v", k, got)
		}
	}
	for _, k := range []string{"public_key", "sign_count", "credential_id", "credential_digest", "alg", "backup_eligible"} {
		if _, ok := got[k]; ok {
			t.Errorf("GET shows %s", k)
		}
	}
	if raw := jsonAny(got); strings.Contains(raw, s(a.AuthenticationJSON("x", pkOrigin, pkRP), "id")) {
		t.Error("GET shows the credential id")
	}
	var key string
	if err := r.pool.QueryRow(context.Background(), `SELECT public_key FROM passkey_credential`).Scan(&key); err != nil || len(key) < 80 {
		t.Fatalf("the stored key: %q %v", key, err)
	}
	if c, out, _ := r.do(t, "PATCH", "/passkeys/"+pk, token, `{"name":"Laptop"}`, "If-Match", h.Get("ETag")); c != 200 || s(out, "name") != "Laptop" {
		t.Errorf("a rename: %d %v", c, out)
	}
	for _, body := range []string{`{"aaguid":"00000000-0000-0000-0000-000000000001"}`, `{"backup_state":false}`, `{"public_key":"x"}`} {
		_, _, h := r.do(t, "GET", "/passkeys/"+pk, token, "")
		if c, out, _ := r.do(t, "PATCH", "/passkeys/"+pk, token, body, "If-Match", h.Get("ETag")); c/100 == 2 {
			t.Errorf("PATCH %s: %d %v", body, c, out)
		}
	}
	_ = out
}

// PK-12: every ceremony requires UV: a registration and an assertion with UV 0 are refused; a passkey login holds hwk and mfa;
// a password then another user's passkey as the second step is refused, the user's own makes pwd, hwk and mfa (Passkey.mfa_needs_uv, uvi_all,
// passkey_is_mfa). The check reads amr and auth_time from the login row, never from the request.
func TestEveryPasskeyCeremonyRequiresUserVerification(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	a := webauthntest.New(webauthntest.ES256, handleOf(t, id))
	a.UV = false
	if c, _ := r.addPasskey(t, id, s(tk, "access_token"), a); c != 400 {
		t.Errorf("a registration with UV 0: %d", c)
	}
	a.UV = true
	r.mustAddPasskey(t, id, s(tk, "access_token"), a)
	if n := r.count(t, `SELECT count(*) FROM passkey_credential WHERE uv_initialized`); n != 1 {
		t.Errorf("uvInitialized: %d", n)
	}
	a.UV = false
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("an assertion with UV 0: %d", c)
	}
	a.UV = true
	c, out := r.passkeyLogin(t, a, "")
	if amr := r.amrOf(t, s(out, "access_token")); c != 200 || !slices.Contains(amr, "hwk") || !slices.Contains(amr, "mfa") {
		t.Errorf("a passkey login: %d, amr %v", c, amr)
	}
	_, _, mallory, _ := passkeyUser(t, r, "mallory@example.com")
	_, first := r.login(t, "ann@example.com", "correct horse battery")
	pending := s(first, "challenge")
	if c, _ := r.passkeyLogin(t, mallory, pending); c != 401 {
		t.Errorf("a password then another user's passkey: %d", c)
	}
	_, first = r.login(t, "ann@example.com", "correct horse battery")
	c, out = r.passkeyLogin(t, a, s(first, "challenge"))
	if amr := r.amrOf(t, s(out, "access_token")); c != 200 || !slices.Equal(amr, []string{"pwd", "hwk", "mfa"}) {
		t.Errorf("a password then the user's own passkey: %d, amr %v", c, amr)
	}
}

// PK-13: one check holds every credential write, whatever the rows say: a consented client's token passes the rows of passkey (own-passkeys) and
// is refused; a login from before a factor, fresh by its password, adds no passkey; ann deletes no passkey of bob's, and bob's still logs in;
// ann begins no passkey on bob's record; a passwordless user's only passkey is not deleted and one of two is; each accepted write is told once
// (Passkey.cred_write_check, rows_only_admits_client, fresh_only_admits_pre_mfa, cross_user_delete_refused, holds_check_vacuous).
func TestOneCheckHoldsEveryCredentialWrite(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 40)
	r := newMailRig(t, mails.send)
	ann, tk := r.user(t, "ann@example.com")
	<-mails // the sign-up's code
	token := s(tk, "access_token")
	a := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	pk := r.mustAddPasskey(t, ann, token, a)
	if m := mails.next(t); m.Purpose != identity.PurposeFactorAdded || m.To != "ann@example.com" {
		t.Errorf("the registration's notice: %+v", m)
	}
	mails.none(t, "one notice for a registration")
	// a client's token: the rows let it delete ann's passkey, the check does not; begin and add answer 403
	_, out := r.passkeyLogin(t, a, "")
	mfa := s(out, "access_token")
	r.sql(t, `UPDATE token SET client_id = 'app1' WHERE digest = encode(sha256(convert_to($1, 'UTF8')), 'hex')`, mfa)
	if c, out := r.deletePasskey(t, pk, mfa); c/100 == 2 {
		t.Errorf("a client's token deletes a passkey: %d %v", c, out)
	}
	if c, _ := r.beginPasskey(t, ann, mfa); c != 403 {
		t.Errorf("a client's token begins a passkey: %d", c)
	}
	r.sql(t, `UPDATE token SET client_id = NULL`)
	// a login of one factor while a factor is on: fresh, by the password, and refused
	c, first := r.login(t, "ann@example.com", "correct horse battery")
	if c != 401 {
		t.Fatalf("the password login: %d", c)
	}
	_ = first
	if c, out := r.beginPasskey(t, ann, token); c != 403 || s(out, "code") != "mfa_login_required" {
		t.Errorf("the login from before the factor begins a passkey: %d %v", c, out)
	}
	// bob: ann deletes none of his, and begins none on his record
	bob, btk := r.user(t, "bob@example.com")
	<-mails
	bk := webauthntest.New(webauthntest.ES256, handleOf(t, bob))
	bpk := r.mustAddPasskey(t, bob, s(btk, "access_token"), bk)
	<-mails
	if c, _ := r.deletePasskey(t, bpk, mfa); c/100 == 2 {
		t.Errorf("ann deletes bob's passkey: %d", c)
	}
	if c, _ := r.passkeyLogin(t, bk, ""); c != 200 {
		t.Errorf("bob's passkey after ann's delete: %d", c)
	}
	if c, _ := r.beginPasskey(t, bob, mfa); c != 404 {
		t.Errorf("ann begins a passkey on bob's record: %d", c)
	}
	// a passwordless user: the only passkey stays, one of two goes, and the delete is told
	r.sql(t, `DELETE FROM password WHERE user_id = $1`, ann)
	if c, out := r.deletePasskey(t, pk, mfa); c != 422 || s(out, "code") != "database_refused" {
		t.Errorf("the last way to sign in: %d %v", c, out)
	}
	second := webauthntest.New(webauthntest.EdDSA, handleOf(t, ann))
	r.mustAddPasskey(t, ann, mfa, second)
	<-mails
	if c, out := r.deletePasskey(t, pk, mfa); c != 204 {
		t.Errorf("one of two: %d %v", c, out)
	}
	if m := mails.next(t); m.Purpose != identity.PurposeFactorRemoved || m.To != "ann@example.com" {
		t.Errorf("the delete's notice: %+v", m)
	}
	mails.none(t, "one notice for a delete")
}

// PK-14: the proof of an address and a factor reset delete every passkey of the user, and the floor of a mark reads the passkeys: a passkey made
// with created_at ahead of a reset's now() is dead after it, and a pre-hijacker's passkey is dead after the owner's proof
// (IdentityPredicates.proof_clears_set, reset_ends_factors, cut_covers_passkey).
func TestACutDeletesEveryPasskey(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ann, _, a, _ := passkeyUser(t, r, "ann@example.com")
	r.sql(t, `UPDATE passkeys SET created_at = $2::timestamptz + interval '1 minute' WHERE user_id = $1`, ann, time.Now())
	r.sql(t, `UPDATE users SET factors_reset_at = $2 WHERE id = $1`, ann, time.Now()) // the reset's instant is below the passkey's: the floor raises it
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("a passkey ahead of the reset's now(): %d", c)
	}
	// the pre-hijack: a stranger signs up with the owner's address, logs in unverified and adds a passkey; the owner proves the address
	mails := make(inbox, 20)
	p := newCfgRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, mails.send)
	if c, out, _ := p.do(t, "POST", "/auth/signup", "", `{"email":"owner@example.com","password":"the stranger's password"}`); c != 202 {
		t.Fatal(c, out)
	}
	<-mails
	_, tk := p.login(t, "owner@example.com", "the stranger's password")
	id := p.userID(t, "owner@example.com")
	stranger := webauthntest.New(webauthntest.ES256, handleOf(t, id))
	p.mustAddPasskey(t, id, s(tk, "access_token"), stranger)
	<-mails
	ch, code := p.ask(t, mails, "owner@example.com", "verify")
	if c, out := p.prove(t, ch, "owner@example.com", "verify", code, ""); c != 200 {
		t.Fatalf("the owner's proof: %d %v", c, out)
	}
	if c, _ := p.passkeyLogin(t, stranger, ""); c != 401 {
		t.Errorf("the stranger's passkey after the owner's proof: %d", c)
	}
	if n := p.count(t, `SELECT count(*) FROM passkeys WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("%d live passkeys after the proof", n)
	}
}

// The admin's factor reset deletes the person's passkeys in its transaction, and counts a passkey as a factor the person had (so is told of).
func TestAFactorResetEndsThePasskeys(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ann, _, a, _ := passkeyUser(t, r, "ann@example.com")
	ctx := r.app.Context(context.Background())
	if had, err := r.m.ResetFactor(ctx, ann); err != nil || !had {
		t.Fatalf("the reset: had %v, %v", had, err)
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys WHERE deleted_at IS NULL`); n != 0 || r.copyIsTheFold(t, ann) {
		t.Errorf("%d live passkeys after a factor reset", n)
	}
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("a passkey after a factor reset: %d", c)
	}
}

// resetByMail resets the password of email with a code mailed now; the notices sent before the code are passed over.
func (r *tokRig) resetByMail(t *testing.T, mails inbox, email, pw string) (int, map[string]any) {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	ch, code := r.askReset(t, mails, email)
	return r.prove(t, ch, email, "reset", code, pw)
}

// askReset asks for the code of a reset and returns its challenge and the code mailed.
func (r *tokRig) askReset(t *testing.T, mails inbox, email string) (challenge, code string) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "reset"}))
	if c != 202 {
		t.Fatalf("otp: %d %v", c, out)
	}
	m := mails.next(t)
	for m.Purpose != identity.PurposeReset {
		m = mails.next(t)
	}
	return s(out, "challenge"), m.Code
}

// secondStepAsked fails unless an answer is the 401 mfa_required with no token, and returns its challenge.
func secondStepAsked(t *testing.T, what string, c int, out map[string]any) string {
	t.Helper()
	if c != 401 || s(out, "code") != "mfa_required" || s(out, "challenge") == "" || out["access_token"] != nil {
		t.Fatalf("%s: %d %v, want 401 mfa_required and no token", what, c, out)
	}
	return s(out, "challenge")
}

// afterTheCut waits until the database's clock has passed the cut of the user id: a use is an instant of that clock, the cut one of the app's.
func (r *tokRig) afterTheCut(t *testing.T, id string) {
	t.Helper()
	r.sql(t, `SELECT pg_sleep_until(identity.cut('K', $1::uuid) + interval '1 millisecond')`, id)
}

// alone signs in with a alone and fails unless it is accepted (or refused) as want says.
func (r *tokRig) alone(t *testing.T, what string, a *webauthntest.Authenticator, want int) {
	t.Helper()
	if c, out := r.passkeyLogin(t, a, ""); c != want || want == 401 && s(out, "code") != "invalid_passkey" {
		t.Errorf("%s: the passkey alone: %d %v, want %d", what, c, out, want)
	}
}

// A password reset by mail keeps a passkey as a second factor: the reset and a login with the new password answer the second step and no token, the
// passkey alone signs nobody in until it has answered one, and then it does again. The old password and the logins of before are ended.
// Law: ResetFactors.reset_answers_second_step
// Law: ResetFactors.rearm
func TestAResetKeepsThePasskeyAsASecondFactor(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 40)
	r := newMailRig(t, mails.send)
	id, token, a, pk := passkeyUser(t, r, "ann@example.com")
	_, made, _ := r.do(t, "GET", "/passkeys/"+pk, token, "")
	r.sql(t, `UPDATE passkeys SET registered_at = NULL WHERE id = $1`, pk) // as one of a release before the column: the reset fills it
	c, out := r.login(t, "ann@example.com", "correct horse battery")
	secondStepAsked(t, "the password before the reset", c, out)
	c, out = r.resetByMail(t, mails, "ann@example.com", "a brand new password")
	ch := secondStepAsked(t, "the reset", c, out)
	if !r.copyIsTheFold(t, id) {
		t.Error("no factor is on after the reset")
	}
	if r.alive(t, id, token) {
		t.Error("a login of before the reset still works")
	}
	if c, out := r.login(t, "ann@example.com", "correct horse battery"); c != 401 || s(out, "code") != "invalid_credentials" {
		t.Errorf("the old password: %d %v", c, out)
	}
	c, out = r.login(t, "ann@example.com", "a brand new password")
	secondStepAsked(t, "the new password", c, out)
	r.alone(t, "after the reset", a, 401)
	r.afterTheCut(t, id)
	c, out = r.passkeyLogin(t, a, ch)
	if amr := r.amrOf(t, s(out, "access_token")); c != 200 || !slices.Equal(amr, []string{"email", "hwk", "mfa"}) {
		t.Fatalf("the reset's second step by the passkey: %d, amr %v", c, amr)
	}
	mfa := s(out, "access_token")
	r.alone(t, "after its second step", a, 200)
	// the record says when the passkey was registered, as before the reset
	if c, got, _ := r.do(t, "GET", "/passkeys/"+pk, mfa, ""); c != 200 || s(made, "registered_at") == "" || s(got, "registered_at") != s(made, "registered_at") || s(got, "created_at") == s(made, "created_at") {
		t.Errorf("the passkey's record: %d %v, before the reset %v", c, got, made)
	}
	if c, out := r.addPasskey(t, id, mfa, webauthntest.New(webauthntest.ES256, handleOf(t, id))); c != 201 {
		t.Errorf("a second passkey after the reset: %d %v", c, out)
	}
}

// Of two passkeys kept by a reset, the one that answers the second step signs in alone again and the other does not. So whoever had added a passkey to
// the account is out once its owner has reset the password: the login, the pending step, the old password and the passkey alone are refused, before
// and after the owner is in again. Beside the new password that passkey is a second factor like any other.
// Law: ResetFactors.thief_out
func TestAResetPutsOutWhoeverHadAddedAPasskey(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 40)
	r := newMailRig(t, mails.send)
	id, _, own, _ := passkeyUser(t, r, "ann@example.com")
	_, out := r.passkeyLogin(t, own, "")
	other := webauthntest.New(webauthntest.EdDSA, handleOf(t, id))
	r.mustAddPasskey(t, id, s(out, "access_token"), other)
	_, out = r.passkeyLogin(t, other, "")
	held := out
	c, out := r.login(t, "ann@example.com", "correct horse battery")
	begun := secondStepAsked(t, "a step begun before the reset", c, out)

	c, out = r.resetByMail(t, mails, "ann@example.com", "a brand new password")
	ch := secondStepAsked(t, "the reset", c, out)
	r.afterTheCut(t, id)
	refused := func(when string) {
		t.Helper()
		if r.alive(t, id, s(held, "access_token")) {
			t.Errorf("%s: the login of before works", when)
		}
		if c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(held, "refresh_token")); c != 400 {
			t.Errorf("%s: the refresh of before: %d %v", when, c, out)
		}
		if c, out := r.passkeyOptions(t, begun); c != 401 {
			t.Errorf("%s: the step begun before: %d %v", when, c, out)
		}
		if c, out := r.login(t, "ann@example.com", "correct horse battery"); c != 401 || s(out, "code") != "invalid_credentials" {
			t.Errorf("%s: the old password: %d %v", when, c, out)
		}
		r.alone(t, when, other, 401)
	}
	refused("after the reset")
	if c, out := r.passkeyLogin(t, own, ch); c != 200 {
		t.Fatalf("the owner's second step: %d %v", c, out)
	}
	r.alone(t, "the owner's, after its second step", own, 200)
	refused("after the owner's login")
	c, out = r.login(t, "ann@example.com", "a brand new password")
	if c, out = r.passkeyLogin(t, other, secondStepAsked(t, "the new password", c, out)); c != 200 {
		t.Errorf("the other passkey beside the new password: %d %v", c, out)
	}
}

// With an authenticator beside the passkey a reset keeps both: a recovery code answers the second step too, and that is no use of the passkey, which
// still signs nobody in alone.
func TestAResetKeepsThePasskeyBesideTheAuthenticator(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 40)
	r := newMailRig(t, mails.send)
	id, _, a, _ := passkeyUser(t, r, "ann@example.com")
	_, out := r.passkeyLogin(t, a, "")
	_, codes := r.confirmed(t, s(out, "access_token"))
	c, out := r.resetByMail(t, mails, "ann@example.com", "a brand new password")
	ch := secondStepAsked(t, "the reset", c, out)
	r.afterTheCut(t, id)
	r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","recovery_code":"`+codes[0]+`"}`, 200, "")
	r.alone(t, "after a recovery code", a, 401)
	c, out = r.login(t, "ann@example.com", "a brand new password")
	if c, out = r.passkeyLogin(t, a, secondStepAsked(t, "the new password", c, out)); c != 200 {
		t.Errorf("the passkey as the second step: %d %v", c, out)
	}
	r.alone(t, "after its second step", a, 200)
}

// The mark of a reset (and of a change, last) is above every use and every registration of a passkey before it, whatever clock wrote them: a passkey used between the ask of the
// code and the reset, one last used and one registered an hour ahead of the reset's clock sign nobody in alone after it, and each still answers the
// second step. A second reset with no use in between changes nothing of it.
// Law: ResetFactors.alone_refused_after_reset
func TestNoUseBeforeAResetCountsAsOneAfterIt(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	for email, before := range map[string]func(id string){
		"used@example.com": func(string) {},
		"usedahead@example.com": func(id string) {
			r.sql(t, `UPDATE passkeys SET last_used_at = now() + interval '1 hour' WHERE user_id = $1`, id)
		},
		"madeahead@example.com": func(id string) {
			r.sql(t, `UPDATE passkey_credential SET created_at = now() + interval '1 hour' WHERE user_id = $1`, id)
		},
		"stampahead@example.com": func(id string) {
			r.sql(t, `UPDATE passkeys SET created_at = now() + interval '1 hour' WHERE user_id = $1`, id)
		},
	} {
		id, _, a, _ := passkeyUser(t, r, email)
		ch, code := r.askReset(t, mails, email)
		r.alone(t, email+", between the ask and the reset", a, 200)
		before(id)
		c, out := r.prove(t, ch, email, "reset", code, "a brand new password")
		secondStepAsked(t, email+", the reset", c, out)
		r.alone(t, email+", after the reset", a, 401)
		c, out = r.resetByMail(t, mails, email, "another new password")
		step := secondStepAsked(t, email+", the second reset", c, out)
		r.alone(t, email+", after the second reset", a, 401)
		if c, out = r.passkeyLogin(t, a, step); c != 200 {
			t.Errorf("%s, the second step after two resets: %d %v", email, c, out)
		}
	}
	// a change of the password has the same mark
	id, _, a, _ := passkeyUser(t, r, "change@example.com")
	_, mine := r.passkeyLogin(t, a, "")
	r.sql(t, `UPDATE passkeys SET last_used_at = now() + interval '1 hour' WHERE user_id = $1`, id)
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/change_password", s(mine, "access_token"), `{"new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change: %d %v", c, out)
	}
	if !r.copyIsTheFold(t, id) {
		t.Error("no factor is on after the change")
	}
	r.alone(t, "used ahead of the change's clock", a, 401)
	c, out := r.login(t, "change@example.com", "a brand new password")
	if c, out = r.passkeyLogin(t, a, secondStepAsked(t, "the new password", c, out)); c != 200 {
		t.Errorf("the second step after the change: %d %v", c, out)
	}
}

// A sign-in by a passkey alone and a new password of its user, a reset or a change, at the same time: both have read, and wait for the passkey's row, which
// the test holds. Whichever writes it first, no login of the passkey is left after the new password: the one that was first is ended by it, the one that
// was second runs again and is refused. The session a change was made from goes on.
func TestAPasskeyAtTheMomentOfANewPasswordLeavesNoLogin(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	for _, how := range []string{"reset", "change"} {
		for _, first := range []string{"passkey", "password"} {
			what := "the " + how + ", the " + first + " first"
			email := how + "." + first + "@example.com"
			id, _, a, _ := passkeyUser(t, r, email)
			_, mine := r.passkeyLogin(t, a, "")
			ch, code := r.askReset(t, mails, email)
			body := r.assertion(t, a, "")
			r.sql(t, `DELETE FROM attempt`)
			var alone, set int
			var in, out map[string]any
			signIn := func() { alone, in, _ = r.do(t, "POST", "/auth/login/passkey", "", jsonAny(body)) }
			newPassword := func() {
				if how == "reset" {
					set, out = r.prove(t, ch, email, "reset", code, "a brand new password")
				} else {
					set, out, _ = r.do(t, "POST", "/users/"+id+"/change_password", s(mine, "access_token"), `{"new":"a brand new password"}`)
				}
			}
			order := []func(){signIn, newPassword}
			if first == "password" {
				order = []func(){newPassword, signIn}
			}
			ctx := context.Background()
			hold, err := r.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = hold.Rollback(ctx) }) // a failure leaves nobody waiting
			if _, err = hold.Exec(ctx, `SELECT FROM passkeys WHERE user_id = $1 FOR UPDATE`, id); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			for i, f := range order {
				wg.Go(f)
				identity.WaitForLocks(t, r.pool, i+1)
			}
			if err = hold.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()
			if how == "reset" {
				secondStepAsked(t, what, set, out)
			} else if set != 204 {
				t.Fatalf("%s: %d %v", what, set, out)
			}
			if want := map[string]int{"passkey": 200, "password": 401}[first]; alone != want {
				t.Errorf("%s: the passkey alone: %d %v, want %d", what, alone, in, want)
			}
			if first == "passkey" && r.alive(t, id, s(in, "access_token")) {
				t.Errorf("%s: the login of the passkey lives after it", what)
			}
			if r.alive(t, id, s(mine, "access_token")) != (how == "change") {
				t.Errorf("%s: the session it was made from, or of before the reset", what)
			}
			r.alone(t, what+", after both", a, 401)
		}
	}
}

// A change of the password by the signed-in person keeps the passkeys as second factors, as a reset does: the new password alone answers the second step,
// no passkey signs in alone until it has answered one, and nobody is told that a factor was removed. Every other login and every step begun with the old
// password end; the session of the change goes on, and a passkey it registers signs in alone at once.
// Law: ResetFactors.facs_change
// Law: ResetFactors.off_needs_factor
func TestAPasswordChangeKeepsThePasskeysAsSecondFactors(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 60)
	r := newMailRig(t, mails.send)
	id, _, own, _ := passkeyUser(t, r, "ann@example.com")
	_, mine := r.passkeyLogin(t, own, "")
	other := webauthntest.New(webauthntest.EdDSA, handleOf(t, id))
	r.mustAddPasskey(t, id, s(mine, "access_token"), other)
	_, held := r.passkeyLogin(t, other, "")
	c, out := r.login(t, "ann@example.com", "correct horse battery")
	begun := secondStepAsked(t, "a step begun before the change", c, out)
	answer := r.assertion(t, other, begun) // ready to post: only the end of the step stops it
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/change_password", s(mine, "access_token"), `{"new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change: %d %v", c, out)
	}
	if !r.copyIsTheFold(t, id) {
		t.Error("no factor is on after the change")
	}
	c, out = r.login(t, "ann@example.com", "a brand new password")
	step := secondStepAsked(t, "the new password", c, out)
	r.alone(t, "after the change", own, 401)
	r.alone(t, "after the change, the other", other, 401)
	if r.alive(t, id, s(held, "access_token")) {
		t.Error("another login of before the change lives")
	}
	if c, out := r.postAssertion(t, answer); c != 401 || s(out, "code") == "mfa_required" {
		t.Errorf("the step begun with the old password, finished with a passkey that was kept: %d %v", c, out)
	}
	if c, _ := r.passkeyOptions(t, begun); c != 401 {
		t.Errorf("the step begun with the old password: %d", c)
	}
	if !r.alive(t, id, s(mine, "access_token")) {
		t.Error("the session of the change is ended")
	}
	r.afterTheCut(t, id)
	third := webauthntest.New(webauthntest.ES256, handleOf(t, id))
	r.mustAddPasskey(t, id, s(mine, "access_token"), third)
	r.alone(t, "registered after the change", third, 200)
	if c, out := r.passkeyLogin(t, own, step); c != 200 {
		t.Fatalf("the second step: %d %v", c, out)
	}
	r.alone(t, "after its second step", own, 200)
	r.alone(t, "the other, after it", other, 401)
	for m := mails.next(t); m.Purpose != identity.PurposePasswordChanged; { // (several mails go out at once, in no order)
		m = mails.next(t)
	}
	if n := r.count(t, `SELECT count(*) FROM mails WHERE purpose = '`+identity.PurposeFactorRemoved+`'`); n != 0 {
		t.Error("the person is told that a factor was removed")
	}
}

// A reset brings back no passkey that a cut had ended: the user has no second factor, and the reset answers the login as for anybody without one.
// Law: ResetFactors.facs_reset
func TestAResetRevivesNoPasskeyACutHadEnded(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	id, _, a, _ := passkeyUser(t, r, "ann@example.com")
	r.sql(t, `UPDATE users SET credentials_changed_at = (SELECT max(created_at) FROM passkeys WHERE user_id = $1) + interval '1 microsecond' WHERE id = $1`, id)
	if c, out := r.resetByMail(t, mails, "ann@example.com", "a brand new password"); c != 200 || s(out, "access_token") == "" {
		t.Errorf("the reset: %d %v, want the login", c, out)
	}
	if r.copyIsTheFold(t, id) {
		t.Error("a factor is on after the reset")
	}
	r.alone(t, "after the reset", a, 401)
}

// The cuts that end the passkeys end them as before: the first proof of an address, by a verify, a reset or an invitation, whoever registered them;
// and an administrator's factor reset, after a reset by mail too. end_sessions ends none, and does not let a passkey that a reset kept sign in alone.
func TestTheOtherCutsOfThePasskeys(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	gone := func(what, id string, a *webauthntest.Authenticator) {
		t.Helper()
		var n int
		if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM passkeys WHERE user_id = $1 AND deleted_at IS NULL`, id).Scan(&n); err != nil || n != 0 || r.copyIsTheFold(t, id) {
			t.Errorf("%s: %d live passkeys, %v", what, n, err)
		}
		r.alone(t, what, a, 401)
	}
	for how, prove := range map[string]func(email string) (int, map[string]any){
		"verify": func(email string) (int, map[string]any) {
			c, out, _ := r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": email, "purpose": "verify"}))
			if c != 202 {
				t.Fatal(c, out)
			}
			return r.prove(t, s(out, "challenge"), email, "verify", r.mails.next(t).Code, "")
		},
		"reset": func(email string) (int, map[string]any) {
			return r.resetByMail(t, r.mails, email, "the owner's password")
		},
		"invitation": func(email string) (int, map[string]any) {
			_, token := r.invite(t, email)
			c, out, _ := r.accept(token)
			return c, out
		},
	} {
		email := how + "@example.com"
		id, _, a, _ := passkeyUser(t, r.tokRig, email)
		for m := r.mails.next(t); m.Purpose != identity.PurposeFactorAdded; { // the sign-up's code before it
			m = r.mails.next(t)
		}
		r.sql(t, `DELETE FROM attempt`)
		r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, id) // nobody has proved the address yet
		if c, out := prove(email); c/100 != 2 {
			t.Fatalf("the first proof by %s: %d %v", how, c, out)
		}
		gone("the first proof by "+how, id, a)
	}

	id, _, a, _ := passkeyUser(t, r.tokRig, "bob@example.com")
	c, out := r.resetByMail(t, r.mails, "bob@example.com", "a brand new password")
	secondStepAsked(t, "the reset", c, out)
	r.sql(t, `UPDATE users SET sessions_valid_after = $2 WHERE id = $1`, id, time.Now()) // end_sessions
	r.alone(t, "a reset, then end_sessions", a, 401)
	if !r.copyIsTheFold(t, id) {
		t.Error("end_sessions ended the passkey")
	}
	if had, err := r.m.ResetFactor(r.app.Context(context.Background()), id); err != nil || !had {
		t.Fatalf("the factor reset: had %v, %v", had, err)
	}
	gone("a factor reset after a reset by mail", id, a)
	if c, out := r.login(t, "bob@example.com", "a brand new password"); c != 200 {
		t.Errorf("the new password after the factor reset: %d %v", c, out)
	}
}

// Interop: the options are the JSON SimpleWebAuthn's browser calls (13.3) read, and its answers (RegistrationResponseJSON with
// transports, publicKeyAlgorithm, publicKey and authenticatorData; AuthenticationResponseJSON with clientExtensionResults and
// authenticatorAttachment) are taken unchanged; a member a newer browser adds is ignored.
func TestSimpleWebAuthnsJSONIsTakenUnchanged(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	token := s(tk, "access_token")
	c, opts := r.beginPasskey(t, id, token)
	user, _ := opts["user"].(map[string]any)
	sel, _ := opts["authenticatorSelection"].(map[string]any)
	params, _ := opts["pubKeyCredParams"].([]any)
	if c != 200 || len(s(opts, "challenge")) != 43 || s(user, "id") == "" || s(user, "name") != "ann@example.com" || len(params) != 3 ||
		s(sel, "userVerification") != "required" || s(sel, "residentKey") != "required" || s(opts, "attestation") != "none" {
		t.Fatalf("PublicKeyCredentialCreationOptionsJSON: %d %v", c, opts)
	}
	if rp, _ := opts["rp"].(map[string]any); s(rp, "id") != pkRP {
		t.Errorf("rp: %v", opts["rp"])
	}
	// the options of the fixture SimpleWebAuthn's own browser calls ran on (internal/webauthn/testdata/simplewebauthn.json, whose answers the
	// verifier takes: TestSimpleWebAuthnsAnswersVerify) are the ones the module answers, member for member
	raw, err := os.ReadFile("internal/webauthn/testdata/simplewebauthn.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Creation, Request map[string]any }
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	_, lopts := r.passkeyOptions(t, "")
	keys := func(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }
	if !slices.Equal(keys(fixture.Creation), keys(opts)) || !slices.Equal(keys(fixture.Request), keys(lopts)) ||
		!slices.Equal(keys(fixture.Creation["authenticatorSelection"].(map[string]any)), keys(sel)) {
		t.Errorf("the options differ from the ones SimpleWebAuthn ran on:\n%v\n%v\n%v\n%v", keys(fixture.Creation), keys(opts), keys(fixture.Request), keys(lopts))
	}
	a := webauthntest.New(webauthntest.RS256, handleOf(t, id))
	if s(user, "id") != base64.RawURLEncoding.EncodeToString(handleOf(t, id)) {
		t.Errorf("user.id is not the handle the assertion carries: %s", s(user, "id"))
	}
	reg := a.RegistrationJSON(s(opts, "challenge"), pkOrigin, pkRP)
	reg["response"].(map[string]any)["publicKey"] = "AAAA" // SimpleWebAuthn sends getPublicKey()'s SPKI: not read
	reg["newerMember"] = map[string]any{"x": 1}
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(reg)); c != 201 {
		t.Fatalf("a RegistrationResponseJSON: %d %v", c, out)
	}
	if c, out := r.passkeyLogin(t, a, ""); c != 200 || s(out, "access_token") == "" {
		t.Errorf("an AuthenticationResponseJSON: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys WHERE transports = 'internal hybrid'`); n != 1 {
		t.Errorf("the transports of the answer: %d", n)
	}
	var aaguid string
	if err := r.pool.QueryRow(context.Background(), `SELECT aaguid FROM passkeys`).Scan(&aaguid); err != nil || aaguid != uuidOf(a.AAGUID) {
		t.Errorf("the AAGUID: %q %v, want %q", aaguid, err, uuidOf(a.AAGUID))
	}
}

// The person's own delete of their account deletes their passkeys, the only way in of a passwordless one included: the cascade's
// delete of a passkey whose user is gone asks nothing of the deleter (the session record the check would read is ended by the same cascade), and
// the passkey verifies nothing after it. The administrator's delete is TestAUsersDeleteEndsWhatIsTheirs.
func TestAPersonsOwnDeleteEndsTheirPasskeys(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ann, _, a, _ := passkeyUser(t, r, "ann@example.com")
	r.sql(t, `DELETE FROM password WHERE user_id = $1`, ann) // the passkey is her one way in
	_, out := r.passkeyLogin(t, a, "")
	mfa := s(out, "access_token")
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers, anyAdminRow("own-delete", ann, `"get","delete"`)))
	_, _, h := r.do(t, "GET", "/users/"+ann, mfa, "")
	if c, out, _ := r.do(t, "DELETE", "/users/"+ann, mfa, "", "If-Match", h.Get("ETag")); c != http.StatusNoContent {
		t.Fatalf("ann's delete of her own account with a passkey: %d %v, want 204", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("%d live passkeys after the user's delete", n)
	}
	if c, _ := r.passkeyLogin(t, a, ""); c != 401 {
		t.Errorf("a passkey of a deleted user: %d", c)
	}
}

// The options of a sign-in are anonymous and each writes a challenge, so an address gets at most the address limit of the
// password routes (ten times identity.throttle.attempts, 50) within the window; the next is 429 too_many_attempts and writes nothing.
func TestPasskeyOptionsAreCountedPerAddress(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	r.sql(t, `DELETE FROM attempt`)
	for i := range 50 {
		if c, out := r.passkeyOptions(t, ""); c != 200 {
			t.Fatalf("the options %d: %d %v", i+1, c, out)
		}
	}
	if c, out := r.passkeyOptions(t, ""); c != 429 || s(out, "code") != "too_many_attempts" {
		t.Errorf("the 51st options of one address: %d %v, want 429", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM passkey_challenge`); n != 50 {
		t.Errorf("%d challenges written, want 50", n)
	}
}

// The route-level refusals of the credential-write check. While a factor is on, a login of one factor (the password login
// from before the passkey, fresh) deletes no passkey and changes no credential: change_password, remove_authenticator and enrol_authenticator answer 403
// mfa_login_required, the passkey's DELETE (core's route, refused by the Hook) 422 hook_refused; a login of two factors older than reauthWindow
// deletes no passkey (the 401 step-up, read from the session record). The passkey stays.
func TestTheCredentialCheckRefusesAtTheRoutes(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, onePwd, a, pk := passkeyUser(t, r, "ann@example.com")
	for name, body := range map[string]string{"change_password": `{"new":"another correct horse"}`, "remove_authenticator": `{"code":"123456"}`, "enrol_authenticator": `{}`} {
		if c, out, _ := r.do(t, "POST", "/users/"+id+"/"+name, onePwd, body); c != 403 || !strings.Contains(jsonAny(out), "mfa_login_required") {
			t.Errorf("%s from a login of one factor: %d %v, want 403 mfa_login_required", name, c, out)
		}
	}
	if c, out := r.deletePasskey(t, pk, onePwd); c != 422 || s(out, "code") != "hook_refused" || !strings.Contains(s(out, "detail"), "must have used one") {
		t.Errorf("a passkey's delete from a login of one factor: %d %v, want the Hook's 422", c, out)
	}
	_, out := r.passkeyLogin(t, a, "")
	mfa := s(out, "access_token")
	r.stale(t, id)
	r.sql(t, `UPDATE sessions SET auth_time = now() - interval '1 hour' WHERE user_id = $1`, id)
	if c, out := r.deletePasskey(t, pk, mfa); c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("a passkey's delete from a login of an hour ago: %d %v, want the 401 step-up", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys WHERE deleted_at IS NULL`); n != 1 {
		t.Errorf("%d live passkeys after the refused deletes, want 1", n)
	}
}

// A passkey's name counts characters (code points) in the handler and in the schema alike: 100 characters of two bytes each are
// taken, 101 are the route's 400 and nothing is written.
func TestAPasskeysNameCountsCharacters(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	token := s(tk, "access_token")
	for _, n := range []int{101, 100} {
		a := webauthntest.New(webauthntest.ES256, handleOf(t, id))
		_, opts := r.beginPasskey(t, id, token)
		reg := a.RegistrationJSON(s(opts, "challenge"), pkOrigin, pkRP)
		reg["name"] = strings.Repeat("é", n)
		c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(reg))
		if want := map[int]int{101: 400, 100: 201}[n]; c != want {
			t.Errorf("a name of %d characters: %d %v, want %d", n, c, out, want)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM passkeys WHERE name = '`+strings.Repeat("é", 100)+`'`); n != 1 {
		t.Errorf("%d passkeys of the 100-character name, want 1", n)
	}
}

// uuidOf writes 16 bytes as a UUID.
func uuidOf(b []byte) string {
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// A provider serves the Passkey Endpoints document (enroll and manage: its account page); a challenge nobody answered goes at the prune, a live
// one stays; a ceremony's answer that is not JSON is a 415.
func TestPasskeyEndpointsAndTheEndOfAChallenge(t *testing.T) {
	t.Parallel()
	r := buildRig(t, rigSpec{edit: func(c *identity.Config) { c.Issuer = "http://localhost" }})
	c, out, h := r.do(t, "GET", "/.well-known/passkey-endpoints", "", "")
	if c != 200 || s(out, "enroll") != "http://localhost/account" || s(out, "manage") != "http://localhost/account" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Errorf("passkey-endpoints: %d %v %v", c, out, h)
	}
	r.passkeyOptions(t, "")
	r.passkeyOptions(t, "")
	r.sql(t, `UPDATE passkey_challenge SET expires_at = now() - interval '1 second' WHERE id = (SELECT id FROM passkey_challenge LIMIT 1)`)
	if _, err := r.m.Prune(r.app.Context(context.Background())); err != nil {
		t.Fatal(err)
	}
	if n := r.count(t, `SELECT count(*) FROM passkey_challenge`); n != 1 {
		t.Errorf("%d challenges after the prune, want the live one", n)
	}
	res, err := http.Post(r.srv.URL+"/auth/login/passkey", "text/plain", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 415 {
		t.Errorf("a ceremony's answer as text: %d", res.StatusCode)
	}
}
