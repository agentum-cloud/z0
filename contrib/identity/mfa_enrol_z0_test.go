// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"encoding/base32"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// SET2 S07: a person the rows of session refuse at the password, who has no factor and whom the rows would let in with one, gets no token but a
// challenge of kind enrol; two public routes (beside /login/mfa) enrol the factor and confirm it, and the confirm is the login.

const (
	enrolPW      = "correct horse battery"
	enrolNewPW   = "another correct horse"
	enrolsSQL    = `SELECT count(*) FROM token WHERE kind = 'enrol'`
	liveEnrolSQL = `SELECT count(*) FROM token WHERE kind = 'enrol' AND deleted_at IS NULL AND used_at IS NULL`
	issuedSQL    = `SELECT count(*) FROM token WHERE kind IN ('access', 'refresh', 'browser', 'code')`
)

// forcedRig is a rig with a mailbox, a user with a password and a login of before the rows asked for a second factor of every person, and the
// rows that do.
func forcedRig(t *testing.T) *mfaRig {
	t.Helper()
	mails := make(inbox, 20)
	r := &mfaRig{tokRig: newMailRig(t, mails.send), mails: mails, email: "ann@example.com", pw: enrolPW}
	id, tk := r.user(t, r.email)
	<-mails // the mail of the signup
	r.id, r.login = id, s(tk, "access_token")
	r.setSession(t, needsMFARow, issueRow)
	return r
}

// forced logs in with the password and checks the answer is the challenge of an enrolment and no token.
func (r *mfaRig) forced(t *testing.T, password string) string {
	t.Helper()
	before := r.count(t, issuedSQL)
	out := r.call(t, "POST", "/auth/login", "", `{"email":"`+r.email+`","password":"`+password+`"}`, 401, "mfa_enrollment_required")
	ch := s(out, "challenge")
	if !strings.HasPrefix(ch, "z0en_") || out["expires_in"] != float64(300) || out["access_token"] != nil || out["refresh_token"] != nil || r.count(t, issuedSQL) != before {
		t.Fatalf("the forced enrolment: %v (%d issued, were %d)", out, r.count(t, issuedSQL), before)
	}
	return ch
}

// secretOf asks for the secret with the challenge.
func (r *mfaRig) secretOf(t *testing.T, challenge string) []byte {
	t.Helper()
	out := r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+challenge+`"}`, 201, "")
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s(out, "secret"))
	if err != nil || !strings.HasPrefix(s(out, "uri"), "otpauth://totp/") || !strings.Contains(s(out, "uri"), "secret="+s(out, "secret")) {
		t.Fatalf("enrol: %v %v", out, err)
	}
	return secret
}

func (r *mfaRig) confirmWith(t *testing.T, challenge, code string, status int, answer string) map[string]any {
	t.Helper()
	return r.call(t, "POST", "/auth/login/mfa/enrol/confirm", "", `{"challenge":"`+challenge+`","code":"`+code+`"}`, status, answer)
}

// The login of a person with no factor, refused by the rows that would allow it with one, is a challenge and no token.
func TestForcedEnrolNoToken(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.forced(t, enrolPW)
	if n := r.count(t, liveEnrolSQL); n != 1 {
		t.Errorf("%d live enrol rows", n)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'enrol' AND actor_id = '`+r.id+`' AND expires_at < now() + interval '301 seconds'`); n != 1 {
		t.Errorf("the life of the challenge is not pending_ttl: %d", n)
	}
	// a wrong password is the same 401 as ever, and makes no challenge
	r.call(t, "POST", "/auth/login", "", `{"email":"`+r.email+`","password":"wrong wrong wrong"}`, 401, "invalid_credentials")
	if n := r.count(t, enrolsSQL); n != 1 {
		t.Errorf("%d enrol rows after a wrong password", n)
	}
}

// The challenge opens the two routes of the enrolment and nothing else: not a Bearer token, not the second step; and a challenge of the
// second step (kind mfa) opens neither.
func TestEnrolChallengeOpensOnlyEnrol(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := &mfaRig{tokRig: newMailRig(t, mails.send), mails: mails, email: "ann@example.com", pw: enrolPW}
	r.user(t, r.email)
	_, bk := r.user(t, "bob@example.com")
	r.confirmed(t, s(bk, "access_token")) // bob has a factor
	r.setSession(t, needsMFARow, issueRow)
	ch := r.forced(t, enrolPW)

	for _, path := range []string{"/auth/mfa/totp", "/auth/mfa/totp/confirm", "/auth/mfa", "/auth/sessions", "/sessions", "/api_keys"} {
		if c, out, _ := r.do(t, "POST", path, ch, `{}`); c != 401 && c != 404 && c != 405 {
			t.Errorf("the challenge as a Bearer at %s: %d %v", path, c, out)
		}
	}
	if c, out, _ := r.do(t, "GET", "/notes", ch, ""); c != 401 {
		t.Errorf("the challenge as a Bearer at /notes: %d %v", c, out)
	}
	r.second(t, ch, "code", "123456", 401)
	r.second(t, ch, "recovery_code", "AAAAA-AAAAA-AAAAA-AAAAA-AAAAA", 401)
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'enrol' AND used_at IS NULL AND attempts = 0 AND deleted_at IS NULL`); n != 1 {
		t.Errorf("the second step touched the enrol row: %d untouched rows", n)
	}

	// bob's challenge of the second step opens neither enrolment route
	out := r.call(t, "POST", "/auth/login", "", `{"email":"bob@example.com","password":"`+enrolPW+`"}`, 401, "mfa_required")
	mf := s(out, "challenge")
	r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+mf+`"}`, 401, "invalid_code")
	r.call(t, "POST", "/auth/login/mfa/enrol/confirm", "", `{"challenge":"`+mf+`","code":"123456"}`, 401, "invalid_code")
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'mfa' AND used_at IS NULL AND attempts = 0`); n != 1 {
		t.Errorf("an enrolment route touched the pending second step: %d untouched rows", n)
	}
	// nor does an enrol challenge that is not shaped as one
	r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"z0en_short"}`, 401, "invalid_code")
}

// The first code of the new authenticator spends the challenge, confirms the factor and is the login: the pair, with the methods pwd otp mfa, and the
// recovery codes. The challenge is not good twice, and its code is not a second step.
func TestEnrolConfirmLogsIn(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	secret := r.secretOf(t, ch)
	code := r.code(t, secret, 0)
	out := r.confirmWith(t, ch, code, 200, "")
	acc := s(out, "access_token")
	codes, _ := out["recovery_codes"].([]any)
	if acc == "" || s(out, "refresh_token") == "" || len(codes) != 10 {
		t.Fatalf("the answer: %v", out)
	}
	if got := r.amr(t, acc); got != "pwd otp mfa" {
		t.Errorf("the amr of the login: %q", got)
	}
	r.factor(t, acc, "on", 10)
	if m := r.mails.next(t); m.Purpose != identity.PurposeFactorAdded || m.To != r.email || m.Code != "" {
		t.Errorf("the notice: %q to %q", m.Purpose, m.To)
	}
	if n := r.count(t, liveEnrolSQL); n != 0 {
		t.Errorf("%d live enrol rows after the confirm", n)
	}
	r.confirmWith(t, ch, r.code(t, secret, 1), 401, "invalid_code")
	// the code that confirmed is not accepted again as a second step; the next login asks for the second step
	r.second(t, r.password(t), "code", code, 401)
}

// A wrong code counts a try on the challenge and spends nothing; after pending_attempts of them the challenge is dead, the right code too.
func TestEnrolWrongCodesKillTheChallenge(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	secret := r.secretOf(t, ch)
	for range 5 {
		r.confirmWith(t, ch, "000000", 401, "invalid_code")
	}
	r.confirmWith(t, ch, r.code(t, secret, 0), 401, "invalid_code")
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE identity.factor_on(user_id)`); n != 0 {
		t.Errorf("a factor was confirmed by a dead challenge")
	}
	r.forced(t, enrolPW) // a new login, a new challenge
}

// The rows may change between the challenge and the confirm: a refusal at the confirm keeps nothing (the factor stays unconfirmed, the
// challenge unspent) and issues nothing.
func TestEnrolConfirmAskedAgain(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	secret := r.secretOf(t, ch)
	r.setSession(t, denyAllRow)
	before := r.count(t, issuedSQL)
	r.confirmWith(t, ch, r.code(t, secret, 0), 403, "access_denied")
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE identity.factor_on(user_id)`); n != 0 || r.count(t, issuedSQL) != before || r.count(t, liveEnrolSQL) != 1 {
		t.Errorf("a refused confirm kept something: %d confirmed, %d issued, %d live challenges", n, r.count(t, issuedSQL)-before, r.count(t, liveEnrolSQL))
	}
}

// A first factor that is a code of a mail never enrols: 403 password_login_required and no row; the reset itself is committed.
func TestEnrolEmailPath403(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	ch, code := r.ask(t, r.mails, r.email, "reset")
	c, out := r.prove(t, ch, r.email, "reset", code, enrolNewPW)
	if c != 403 || s(out, "code") != "password_login_required" || out["access_token"] != nil || out["challenge"] != nil {
		t.Fatalf("a reset under rows that need a second factor: %d %v", c, out)
	}
	if n := r.count(t, enrolsSQL); n != 0 {
		t.Errorf("%d enrol rows made by the mail path", n)
	}
	r.forced(t, enrolNewPW) // the password was set, and the password login enrols
}

// The run of the verdict: login (challenge), reset, a confirm on the old challenge (refused, no token), the next login a new challenge.
func TestResetEndsEnrol(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	secret := r.secretOf(t, ch)
	resetCh, mailed := r.ask(t, r.mails, r.email, "reset")
	if c, out := r.prove(t, resetCh, r.email, "reset", mailed, enrolNewPW); c != 403 || s(out, "code") != "password_login_required" {
		t.Fatalf("the reset: %d %v", c, out)
	}
	if n := r.count(t, liveEnrolSQL); n != 0 {
		t.Errorf("%d live enrol rows after the reset", n)
	}
	before := r.count(t, issuedSQL)
	r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+ch+`"}`, 401, "invalid_code")
	r.confirmWith(t, ch, r.code(t, secret, 0), 401, "invalid_code")
	if r.count(t, issuedSQL) != before {
		t.Error("a token was issued on the challenge of before the reset")
	}
	if next := r.forced(t, enrolNewPW); next == ch {
		t.Error("the next login got the old challenge")
	}
}

// A password change revokes the open enrolment challenges of the user, in its transaction.
func TestPasswordChangeEndsEnrol(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	secret := r.secretOf(t, ch)
	r.call(t, "POST", "/auth/password", r.login, `{"current":"`+enrolPW+`","new":"`+enrolNewPW+`"}`, 204, "")
	if n := r.count(t, liveEnrolSQL); n != 0 {
		t.Errorf("%d live enrol rows after the password change", n)
	}
	r.confirmWith(t, ch, r.code(t, secret, 0), 401, "invalid_code")
	r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+ch+`"}`, 401, "invalid_code")
}

// A challenge confirms only the factor made for it: the code of the secret of another challenge of the user, or of one made by POST /mfa/totp, is
// a wrong code (a try on the challenge), the factor stays unconfirmed, and no token is issued.
func TestEnrolConfirmsOnlyItsOwnFactor(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	first := r.forced(t, enrolPW)
	r.secretOf(t, first)
	r.midStep(t)
	second := r.forced(t, enrolPW)
	secret2 := r.secretOf(t, second) // the factor now held is the second challenge's
	before := r.count(t, issuedSQL)
	r.confirmWith(t, first, r.code(t, secret2, 0), 401, "invalid_code")
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE identity.factor_on(user_id)`); n != 0 || r.count(t, issuedSQL) != before {
		t.Fatalf("the first challenge confirmed the second's factor: %d confirmed, %d issued", n, r.count(t, issuedSQL)-before)
	}
	// a factor made by POST /mfa/totp (no challenge) is not this challenge's either
	made := r.call(t, "POST", "/auth/mfa/totp", r.login, `{}`, 201, "")
	apiSecret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s(made, "secret"))
	if err != nil {
		t.Fatal(err)
	}
	r.confirmWith(t, second, r.code(t, apiSecret, 0), 401, "invalid_code")
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE identity.factor_on(user_id)`); n != 0 || r.count(t, issuedSQL) != before {
		t.Fatalf("a challenge confirmed the factor of POST /mfa/totp: %d confirmed, %d issued", n, r.count(t, issuedSQL)-before)
	}
	// its own factor works: a new challenge, its own secret
	r.midStep(t)
	third := r.forced(t, enrolPW)
	own := r.secretOf(t, third)
	r.confirmWith(t, third, r.code(t, own, 0), 200, "")
}

// 18.4a A9 (the probe): the confirm writes the factor and asks the rows of session in the same transaction, so a row that reads the user's
// mfa_confirmed_at (count(user ...)) sees the factor the confirm has just written, and admits the login. The table is put in force between the
// secret and the confirm, as TestEnrolConfirmAskedAgain does.
func TestEnrolConfirmRowReadsFactorJustWritten(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	secret := r.secretOf(t, ch)
	input := `{"name":"factor","value":{"count":{"resource":"user","where":{"all":[{"field":"id","eq":{"ref":"$actor.id"}},{"field":"mfa_confirmed_at","ne":null}]}}}}`
	needs := `{"key":"needs-factor","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$input.factor","eq":0}]},"then":{"effect":"deny"}}`
	setTable(t, r.srv.URL, "session", rowsTable(input, moduleWritesSession, needsMFARow, needs, issueRow))
	out := r.confirmWith(t, ch, r.code(t, secret, 0), 200, "")
	if s(out, "access_token") == "" {
		t.Errorf("the confirm: %v", out)
	}
}

// 18.8-PK review M2 (the reviewer's probe): the forced enrolment is for a user with no factor of the set, read in each of its two steps. A
// challenge issued before the person registered a passkey asks no secret after it (409 mfa_enabled), and a secret asked before it confirms
// nothing (401 invalid_code): no authenticator is turned on, no recovery code is made and no login of pwd otp mfa is issued from the password
// alone while the passkey is on (IdentityPredicates.factor_on_set).
func TestAStaleEnrolChallengeServesNothingAfterAPasskey(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	r.midStep(t)
	early := r.forced(t, enrolPW)
	secret := r.secretOf(t, early) // asked while no factor was on
	r.midStep(t)
	late := r.forced(t, enrolPW)
	r.mustAddPasskey(t, r.id, r.login, webauthntest.New(webauthntest.ES256, handleOf(t, r.id)))
	if !r.copyIsTheFold(t, r.id) {
		t.Fatal("no factor on after the passkey: the test would prove nothing")
	}
	r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+late+`"}`, 409, "mfa_enabled")
	before := r.count(t, issuedSQL)
	r.confirmWith(t, early, r.code(t, secret, 0), 401, "invalid_code")
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE confirmed_at IS NOT NULL`) + r.count(t, `SELECT count(*) FROM recovery`); n != 0 || r.count(t, issuedSQL) != before {
		t.Errorf("a stale challenge enrolled: %d confirmed factors or recovery codes, %d issued", n, r.count(t, issuedSQL)-before)
	}
}

// A table that decides nothing about the login, and one that refuses it with a factor too, make no challenge: only a refusal a factor lifts does.
func TestEnrolUndeterminedNoChallenge(t *testing.T) {
	t.Parallel()
	r := forcedRig(t)
	for name, rows := range map[string][]string{"nothing decides": {onlyGetsRow}, "denied for everyone": {denyAllRow}} {
		r.setSession(t, rows...)
		out := r.call(t, "POST", "/auth/login", "", `{"email":"`+r.email+`","password":"`+enrolPW+`"}`, 403, "access_denied")
		if out["challenge"] != nil || r.count(t, enrolsSQL) != 0 {
			t.Errorf("%s: %v, %d enrol rows", name, out, r.count(t, enrolsSQL))
		}
	}
}
