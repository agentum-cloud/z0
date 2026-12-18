// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

type mfaRig struct {
	*tokRig
	mails                inbox
	id, email, pw, login string
	secret               []byte
	codes                []string
}

// enrolledUser is a user with a confirmed factor whose confirming step is forgotten, so that the current code is not spent.
func enrolledUser(t *testing.T) *mfaRig {
	t.Helper()
	return enrolledTraced(t, nil)
}

// enrolledTraced is enrolledUser on a pool whose statements tr sees (nil: none).
func enrolledTraced(t *testing.T, tr pgx.QueryTracer) *mfaRig {
	t.Helper()
	mails := make(inbox, 20)
	r := &mfaRig{tokRig: newTracedRig(t, tr, nil, mails.send, nil), mails: mails, email: "ann@example.com", pw: "correct horse battery"}
	id, tk := r.user(t, r.email)
	<-mails // the mail of the signup
	r.id, r.login = id, s(tk, "access_token")
	r.secret, r.codes = r.confirmed(t, r.login)
	if m := mails.next(t); m.Purpose != identity.PurposeFactorAdded || m.To != r.email || m.Code != "" {
		t.Fatalf("the notice of the confirm: %q to %q", m.Purpose, m.To)
	}
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	return r
}

// pairs counts the access and refresh rows: what a login adds.
func (r *mfaRig) pairs(t *testing.T) int {
	return r.count(t, `SELECT count(*) FROM token WHERE kind IN ('access', 'refresh', 'browser', 'code')`)
}

// asked checks that an answer asks for the second factor and carries no token, and returns the challenge.
func asked(t *testing.T, status int, out map[string]any) string {
	t.Helper()
	ch := s(out, "challenge")
	if status != 401 || s(out, "code") != "mfa_required" || !strings.HasPrefix(ch, "z0mf_") || out["expires_in"] != float64(300) || out["access_token"] != nil || out["refresh_token"] != nil {
		t.Fatalf("a first factor of an enrolled user: %d %v", status, out)
	}
	return ch
}

func (r *mfaRig) password(t *testing.T) string {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	c, out := r.tokRig.login(t, r.email, r.pw)
	return asked(t, c, out)
}

// byMail asks a code of a mail and proves it.
func (r *mfaRig) byMail(t *testing.T, purpose, extra string) (int, map[string]any) {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	c, out, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"`+r.email+`","purpose":"`+purpose+`"}`)
	if c != 202 {
		t.Fatal(c, out)
	}
	var code string
	for code == "" { // a notice of an earlier step has none
		code = r.mails.next(t).Code
	}
	c, out, _ = r.do(t, "POST", "/auth/otp/verify", "", `{"challenge":"`+s(out, "challenge")+`","email":"`+r.email+`","purpose":"`+purpose+`","code":"`+code+`"`+extra+`}`)
	return c, out
}

func (r *mfaRig) second(t *testing.T, challenge, member, value string, status int) map[string]any {
	t.Helper()
	code := ""
	if status == 401 {
		code = "invalid_code"
	}
	return r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+challenge+`","`+member+`":"`+value+`"}`, status, code)
}

func (r *mfaRig) amr(t *testing.T, token string) string {
	t.Helper()
	var a string
	if err := r.pool.QueryRow(context.Background(), `SELECT amr FROM token WHERE digest = $1`, z0.DigestOf(token)).Scan(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// midStep waits until the database's time step has enough left for a few requests.
func (r *mfaRig) midStep(t *testing.T) {
	t.Helper()
	var left float64
	if err := r.pool.QueryRow(context.Background(), `SELECT (30 - mod(extract(epoch FROM clock_timestamp()), 30))::float8`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left < 8 {
		time.Sleep(time.Duration((left + 0.2) * float64(time.Second)))
	}
}

// T8, T9, T10: no path of a first factor issues anything to an enrolled user; the second step issues the pair with the joined amr.
func TestMFAEveryAPILoginPathAsksTheSecondStep(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)

	before := r.pairs(t)
	ch := r.password(t)
	if n := r.pairs(t); n != before {
		t.Fatalf("password: %d token rows, were %d", n, before)
	}
	r.midStep(t)
	out := r.second(t, ch, "code", r.code(t, r.secret, 0), 200)
	if got := r.amr(t, s(out, "access_token")); got != "pwd otp mfa" {
		t.Errorf("amr %q", got)
	}
	c, ref, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(out, "refresh_token"))
	if c != 200 || r.amr(t, s(ref, "access_token")) != "pwd otp mfa" {
		t.Errorf("a refresh: %d %v", c, ref)
	}
	out = r.second(t, r.password(t), "recovery_code", r.codes[0], 200)
	if got := r.amr(t, s(out, "access_token")); got != "pwd otp mfa" {
		t.Errorf("amr by a recovery code %q", got)
	}

	// a reset revokes everything, keeps the factor and still asks it; an older challenge is dead
	older := r.password(t)
	var factor string
	row := `SELECT secret || (SELECT u.mfa_confirmed_at::text FROM users u WHERE u.id = user_id) || (SELECT count(*) FROM recovery)::text FROM mfa`
	if err := r.pool.QueryRow(context.Background(), row).Scan(&factor); err != nil {
		t.Fatal(err)
	}
	c, out = r.byMail(t, "reset", `,"password":"a brand new password"`)
	ch = asked(t, c, out)
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind IN ('access', 'refresh') AND deleted_at IS NULL`); n != 0 {
		t.Errorf("reset: %d live tokens before the second step", n)
	}
	var after string
	if err := r.pool.QueryRow(context.Background(), row).Scan(&after); err != nil || after != factor {
		t.Errorf("a reset changed the factor: %v", err)
	}
	r.pw = "a brand new password"
	r.second(t, older, "recovery_code", r.codes[2], 401)
	r.second(t, ch, "recovery_code", r.codes[2], 200)
	// the reset's login is the mail's code and a recovery code (no mfa: a mail is no authenticator), and a credential write of a person with a
	// factor on needs a login that used one (A3): the change of password below is made from a password login and its second step
	access := s(r.second(t, r.password(t), "recovery_code", r.codes[3], 200), "access_token")

	// a change of password keeps the factor
	r.pw = "yet another password"
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"new":"`+r.pw+`"}`); c != 204 && c != 200 {
		t.Fatalf("password change: %d %v", c, out)
	}
	r.password(t)

	// the code of a mail that verifies the address (last: such a verify ends every credential of before, the factor included: whoever set it may be a
	// stranger who signed up with the address first, IdentityPredicates.proof_keeps_factor): it logs the owner in with no second step
	r.sql(t, `UPDATE users SET email_verified_at = NULL`)
	c, out = r.byMail(t, "verify", "")
	if c != 200 || r.amr(t, s(out, "access_token")) != "email" {
		t.Errorf("a verify of an address with a factor of before: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE deleted_at IS NULL`) + r.count(t, `SELECT count(*) FROM recovery WHERE deleted_at IS NULL`) + r.count(t, `SELECT count(*) FROM users WHERE mfa_confirmed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d rows of the factor of before are left after the verify", n)
	}
}

// T3, T4: the database's step and the one before are accepted, once each; no other.
func TestMFASecondStepWindowAndOnce(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.midStep(t)
	ch := r.password(t)
	r.second(t, ch, "code", r.code(t, r.secret, -2), 401)
	r.second(t, ch, "code", r.code(t, r.secret, 1), 401)
	r.second(t, ch, "code", r.code(t, r.secret, -1), 200)
	now := r.code(t, r.secret, 0)
	r.second(t, r.password(t), "code", now, 200)
	r.second(t, r.password(t), "code", now, 401)
	r.second(t, r.password(t), "code", r.code(t, r.secret, -1), 401)
}

// T14, T15: a challenge gives one login, dies after 5 wrong codes, 5 minutes or with its user, and every refusal is one answer.
func TestMFAPendingRowAndOneRefusal(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	answer := func(ch, code string) string {
		out := r.second(t, ch, "recovery_code", code, 401)
		return s(out, "title") + "|" + s(out, "code") + "|" + s(out, "detail")
	}
	wrong := strings.Repeat("A", 26)

	used := r.password(t)
	r.second(t, used, "recovery_code", r.codes[0], 200)
	worn := r.password(t)
	first := answer(worn, wrong)
	for range 4 {
		answer(worn, wrong)
	}
	expired := r.password(t)
	r.sql(t, `UPDATE token SET expires_at = now() WHERE digest = $1`, z0.DigestOf(expired))
	for name, got := range map[string]string{
		"used":    answer(used, r.codes[1]),
		"worn":    answer(worn, r.codes[1]),
		"expired": answer(expired, r.codes[1]),
		"unknown": answer("z0mf_"+strings.Repeat("A", 43), r.codes[1]),
		"shape":   answer("nonsense", r.codes[1]),
	} {
		if got != first {
			t.Errorf("%s: %q, a wrong code: %q", name, got, first)
		}
	}
	if n := r.count(t, `SELECT max(attempts) FROM token WHERE kind = 'mfa'`); n != 5 {
		t.Errorf("attempts %d", n)
	}

	// the code of another user opens nothing
	bob, tk := r.user(t, "bob@example.com")
	<-r.mails
	_, codes := r.confirmed(t, s(tk, "access_token"))
	mine := r.password(t)
	answer(mine, codes[0])
	if n := r.count(t, `SELECT count(*) FROM recovery WHERE used_at IS NOT NULL AND user_id = '`+bob+`'`); n != 0 {
		t.Errorf("%d codes of another user spent", n)
	}
	r.sql(t, `UPDATE users SET disabled_at = now() WHERE id = $1`, r.id)
	answer(mine, r.codes[1])
	r.sql(t, `UPDATE users SET disabled_at = NULL WHERE id = $1`, r.id)
	r.second(t, mine, "recovery_code", r.codes[1], 200)

	r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+mine+`"}`, 400, "invalid_record")
	r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+mine+`","code":"1","recovery_code":"2"}`, 400, "invalid_record")
}

// T5: the throttle counts by the account, so new challenges do not reset it, also under many requests at once.
func TestMFAThrottleByAccount(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	var chs []string
	for range 20 {
		chs = append(chs, r.password(t))
	}
	r.sql(t, `DELETE FROM attempt`)
	body := func(ch, code string) string { return `{"challenge":"` + ch + `","recovery_code":"` + code + `"}` }
	var wg sync.WaitGroup
	got := make([]int, len(chs))
	for i, ch := range chs {
		wg.Go(func() { got[i], _, _ = r.do(t, "POST", "/auth/login/mfa", "", body(ch, strings.Repeat("A", 26))) })
	}
	wg.Wait()
	judged := r.count(t, `SELECT coalesce(sum(attempts), 0) FROM token WHERE kind = 'mfa'`)
	if judged > 5 || !slices.Contains(got, 429) {
		t.Fatalf("%d judged, %v", judged, got)
	}
	r.sql(t, `DELETE FROM attempt`)
	for i := range 5 {
		if c, out, _ := r.do(t, "POST", "/auth/login/mfa", "", body(chs[i], strings.Repeat("A", 26))); c != 401 {
			t.Fatal(c, out)
		}
	}
	if c, out, h := r.do(t, "POST", "/auth/login/mfa", "", body(chs[6], r.codes[0])); c != 429 || h.Get("Retry-After") == "" {
		t.Fatalf("the right code past the limit: %d %v", c, out)
	}
}
