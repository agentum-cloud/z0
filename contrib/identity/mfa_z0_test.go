// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/mail"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// mfaUser is a user with a fresh login on a rig (every app of the tests has core's key encryption key, AppKEK).
func mfaUser(t *testing.T, email string) (r *tokRig, id, token string) {
	t.Helper()
	r = newTokRig(t)
	id, tk := r.user(t, email)
	return r, id, s(tk, "access_token")
}

func (r *tokRig) sql(t *testing.T, q string, args ...any) {
	t.Helper()
	pool := r.pool
	switch {
	case strings.Contains(q, "ALTER DATABASE"), strings.Contains(q, "INSERT INTO z0_owner"), strings.Contains(q, "ALTER TABLE z0_outbox"):
		pool = platformtest.FixtureDB(t, r.pool)
	case strings.Contains(q, "CREATE "), strings.Contains(q, "ALTER "), strings.Contains(q, "DROP "):
		pool = platformtest.Migrator(t, r.pool)
	}
	if _, err := pool.Exec(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

// call asks and checks the status and, when code is not empty, the code of the problem. The throttle is emptied first.
func (r *tokRig) call(t *testing.T, method, path, token, body string, status int, code string) map[string]any {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	got, out, _ := r.do(t, method, path, token, body)
	if got != status || code != "" && s(out, "code") != code {
		t.Fatalf("%s %s %s: %d %v, want %d %s", method, path, body, got, out, status, code)
	}
	return out
}

// code is the TOTP code of the secret at the database's step plus offset.
func (r *tokRig) code(t *testing.T, secret []byte, offset int64) string {
	t.Helper()
	var step int64
	if err := r.pool.QueryRow(context.Background(), `SELECT `+identity.TOTPStepSQL).Scan(&step); err != nil {
		t.Fatal(err)
	}
	return identity.TOTPCode(secret, step+offset)
}

func (r *tokRig) enrol(t *testing.T, token string) []byte {
	t.Helper()
	out := r.call(t, "POST", "/auth/mfa/totp", token, `{}`, 201, "")
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s(out, "secret"))
	if err != nil || !strings.HasPrefix(s(out, "uri"), "otpauth://totp/") || !strings.Contains(s(out, "uri"), "secret="+s(out, "secret")) {
		t.Fatalf("enroll: %v %v", out, err)
	}
	return secret
}

// confirmed enrols and confirms, and returns the secret and the recovery codes (new ones, for a person who has some by a passkey). The login of token then stands for one made again with the
// factor (twoFactor): a credential write of a person with a factor on needs a login that used one, and these tests change credentials in it.
func (r *tokRig) confirmed(t *testing.T, token string) ([]byte, []string) {
	t.Helper()
	secret := r.enrol(t, token)
	out := r.call(t, "POST", "/auth/mfa/totp/confirm", token, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, "")
	r.twoFactor(t, token)
	codes := recoveryCodes(out)
	if len(codes) == 0 && r.count(t, `SELECT count(*) FROM passkeys WHERE deleted_at IS NULL`) > 0 {
		codes = recoveryCodes(r.call(t, "POST", "/auth/mfa/recovery", token, `{}`, 200, ""))
	}
	if len(codes) != 10 {
		t.Fatalf("recovery codes: %v", out)
	}
	return secret, codes
}

// twoFactor writes the methods of a login of two factors (pwd otp mfa) on the rows of token's login, its tokens and its session record, which
// the credential-write check reads (never the request's claims).
func (r *tokRig) twoFactor(t *testing.T, token string) {
	t.Helper()
	r.sql(t, `UPDATE token SET amr = 'pwd otp mfa' WHERE family = (SELECT family FROM token WHERE digest = $1)`, z0.DigestOf(token))
	r.sql(t, `UPDATE sessions SET amr = 'pwd otp mfa' WHERE id::text = (SELECT family FROM token WHERE digest = $1)`, z0.DigestOf(token))
}

func (r *tokRig) judge(t *testing.T, userID, code, recovery string) bool {
	t.Helper()
	ok, err := r.m.Judge(r.app.Context(context.Background()), userID, code, recovery)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// instant reads a time member of a user as the API shows it: the zero time when it is empty.
func instant(out map[string]any, field string) time.Time {
	v, _ := time.Parse(time.RFC3339Nano, s(out, field))
	return v
}

func (r *tokRig) factor(t *testing.T, token, state string, left int) {
	t.Helper()
	out := r.call(t, "GET", "/users/"+r.tokenUser(t, token), token, "", 200, "")
	got, n := "none", 0 // recovery_codes_left is empty with no code
	switch {
	case s(out, "mfa_confirmed_at") != "":
		got = "on"
	case instant(out, "authenticator_confirm_until").After(time.Now()): // a past instant is not pending: the reader compares it with now
		got = "pending"
	}
	if v, ok := out["recovery_codes_left"].(float64); ok {
		n = int(v)
	}
	if got != state || n != left {
		t.Fatalf("GET /users/{id}: %v, want %s %d", out, state, left)
	}
}

// The first code of a new authenticator is recorded, wrong then right, at confirm_authenticator as at the forced enrolment (ASVS V16.3.1),
// Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheFirstCodeOfAFactorIsLogged_Spec_ASVS_16_3_1(t *testing.T) {
	r, id, tok := mfaUser(t, "ann@example.com")
	secret := r.enrol(t, tok)
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	r.call(t, "POST", "/auth/mfa/totp/confirm", tok, `{"code":"`+r.code(t, secret, 2)+`"}`, 403, "invalid_code")
	r.call(t, "POST", "/auth/mfa/totp/confirm", tok, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, "")
	log := buf.String()
	for _, outcome := range []string{"refused", "ok"} {
		if !strings.Contains(log, "event=enrol outcome="+outcome+" address=127.0.0.1 user="+id) {
			t.Errorf("no %s record in:\n%s", outcome, log)
		}
	}
	if n := strings.Count(log, "event=enrol"); n != 2 {
		t.Errorf("%d enrol records, want 2:\n%s", n, log)
	}
}

// An unconfirmed factor accepts no second step; only a code of its own secret, within ten minutes, confirms it, and that code is spent.
func TestMFAEnrolPendingUntilProven(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	r.factor(t, tok, "none", 0)
	old := r.enrol(t, tok)
	r.factor(t, tok, "pending", 0)
	if r.judge(t, id, r.code(t, old, 0), "") {
		t.Fatal("an unconfirmed factor accepts a second step")
	}
	if c, out, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`); c != 200 || s(out, "access_token") == "" {
		t.Fatalf("an unconfirmed factor stops a login: %d %v", c, out)
	}
	secret := r.enrol(t, tok) // replaces the unconfirmed one
	confirm := func(code string, status int) {
		r.call(t, "POST", "/auth/mfa/totp/confirm", tok, `{"code":"`+code+`"}`, status, "")
	}
	confirm(r.code(t, old, 0), 403)
	confirm("000000x", 403)
	confirm(r.code(t, secret, 2), 403)
	r.factor(t, tok, "pending", 0)
	// a trigger cannot fire when time passes: the lapsed enrolment shows a PAST authenticator_confirm_until, which is not pending, and no row was rewritten for it
	r.sql(t, `UPDATE mfa SET created_at = now() - interval '11 minutes', pending_until = now() - interval '1 minute'`)
	confirm(r.code(t, secret, 0), 403)
	out := r.call(t, "GET", "/users/"+r.tokenUser(t, tok), tok, "", 200, "")
	if until := instant(out, "authenticator_confirm_until"); until.IsZero() || !until.Before(time.Now()) {
		t.Fatalf("a lapsed enrolment shows authenticator_confirm_until %q, want a past instant", s(out, "authenticator_confirm_until"))
	}
	r.factor(t, tok, "none", 0)
	r.sql(t, `UPDATE mfa SET created_at = now() - interval '9 minutes', pending_until = now() + interval '1 minute'`)
	r.factor(t, tok, "pending", 0)
	code := r.code(t, secret, 0)
	confirm(code, 200)
	r.factor(t, tok, "on", 10)
	if r.judge(t, id, code, "") {
		t.Error("the code that confirmed is accepted again")
	}
	confirm(r.code(t, secret, 1), 403)
	r.call(t, "POST", "/auth/mfa/totp", tok, `{}`, 409, "authenticator_enabled")
}

// A step is accepted once, and no step before an accepted one.
func TestMFAStepOnce(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	secret, _ := r.confirmed(t, tok)
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	before, now := r.code(t, secret, -1), r.code(t, secret, 0)
	if !r.judge(t, id, now, "") || r.judge(t, id, now, "") || r.judge(t, id, before, "") {
		t.Error("a step is not accepted exactly once")
	}
}

// The secret is 160 random bits, sealed by core for its row (Tx.Seal: the address is mfa, secret and the row's id): a row moved to another
// user verifies no code (Sealed.moved_row_refused), and the column holds no clear secret (Sealed.dump_opens_nothing).
func TestMFASecretAtRest(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	first := r.enrol(t, tok)
	secret, _ := r.confirmed(t, tok)
	if len(first) != 20 || len(secret) != 20 || bytes.Equal(first, secret) {
		t.Fatalf("secrets: %x %x", first, secret)
	}
	var sealed string
	if err := r.pool.QueryRow(context.Background(), `SELECT secret FROM mfa WHERE user_id = $1`, id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)) || strings.Contains(sealed, base64.StdEncoding.EncodeToString(secret)) ||
		strings.Contains(sealed, string(secret)) || len(sealed) < 60 {
		t.Fatalf("the row holds %q", sealed)
	}
	bob, _ := r.user(t, "bob@example.com")
	r.sql(t, `INSERT INTO mfa (user_id, secret, confirmed_at) VALUES ($1, $2, now())`, bob, sealed)
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	if r.judge(t, bob, r.code(t, secret, 0), "") {
		t.Error("a row moved to another user verifies a code")
	}
	if !r.judge(t, id, r.code(t, secret, 0), "") {
		t.Error("the right key and user refuse the code")
	}
}

// A recovery code works once, the row holds the hex of its sha256 only (no Secret: a digest of a code), and a new set voids the old one.
func TestMFARecovery(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	_, codes := r.confirmed(t, tok)
	d := z0.DigestOf(strings.ReplaceAll(codes[0], "-", ""))
	var n, wide int
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE digest = $1), count(*) FILTER (WHERE length(digest) <> 64) FROM recovery`, d).Scan(&n, &wide); err != nil || n != 1 || wide != 0 {
		t.Fatalf("stored: %d %d %v", n, wide, err)
	}
	if len(strings.ReplaceAll(codes[0], "-", "")) != 26 || codes[0] == codes[1] {
		t.Fatalf("codes: %v", codes)
	}
	if !r.judge(t, id, "", strings.ToLower(codes[0])) || r.judge(t, id, "", codes[0]) {
		t.Error("a recovery code is not accepted exactly once")
	}
	r.factor(t, tok, "on", 9)
	bob, _ := r.user(t, "bob@example.com")
	if r.judge(t, bob, "", codes[1]) {
		t.Error("a code of another user")
	}

	var won atomic.Int64
	var wg sync.WaitGroup
	for range 1000 {
		wg.Go(func() {
			if ok, _ := r.m.Judge(r.app.Context(context.Background()), id, "", codes[1]); ok { // a loser may give up on contention
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Errorf("1000 uses of one code won %d times", won.Load())
	}

	// a new set: only from a login with the second factor (the methods read from the login's row)
	r.sql(t, `UPDATE token SET amr = 'pwd'`)
	r.call(t, "POST", "/auth/mfa/recovery", tok, `{}`, 403, "mfa_login_required")
	r.sql(t, `UPDATE token SET amr = 'email otp'`)
	r.call(t, "POST", "/auth/mfa/recovery", tok, `{}`, 403, "mfa_login_required")
	r.sql(t, `UPDATE token SET amr = 'pwd otp mfa'`)
	out := r.call(t, "POST", "/auth/mfa/recovery", tok, `{}`, 200, "")
	fresh, _ := out["recovery_codes"].([]any)
	if len(fresh) != 10 || r.judge(t, id, "", codes[2]) || !r.judge(t, id, "", fresh[0].(string)) {
		t.Fatalf("the new set: %v", out)
	}
}

// DELETE removes the factor and the codes against a second factor judged as at a login.
func TestMFARemove(t *testing.T) {
	t.Parallel()
	r, _, tok := mfaUser(t, "ann@example.com")
	secret, _ := r.confirmed(t, tok)
	r.call(t, "DELETE", "/auth/mfa", tok, `{}`, 400, "invalid_record")
	r.call(t, "DELETE", "/auth/mfa", tok, `{"code":"`+r.code(t, secret, 3)+`"}`, 403, "invalid_code")
	r.factor(t, tok, "on", 10)
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	r.call(t, "DELETE", "/auth/mfa", tok, `{"code":"`+r.code(t, secret, 0)+`"}`, 204, "")
	r.factor(t, tok, "none", 0)
	_, codes := r.confirmed(t, tok)
	r.call(t, "DELETE", "/auth/mfa", tok, `{"recovery_code":"`+codes[3]+`"}`, 204, "")
	r.factor(t, tok, "none", 0)
	r.call(t, "DELETE", "/auth/mfa", tok, `{"recovery_code":"`+codes[4]+`"}`, 409, "authenticator_not_enabled")
}

// A recovery code spent, a factor removed and a factor turned on (enrolledUser checks that one) are each told to the person once, with no
// code (NIST SP 800-63B-4 4.1.2.1, 4.2), whoever judged it; a factor removed with a recovery code tells both.
func TestMFAChangesAreTold(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	told := func(want ...string) {
		t.Helper()
		var got []string
		for range want {
			m := r.mails.next(t)
			if m.To != r.email || m.Code != "" {
				t.Fatalf("a notice %q to %q with a code", m.Purpose, m.To)
			}
			got = append(got, m.Purpose)
		}
		r.mails.none(t, "one notice each")
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("notices %v, want %v", got, want)
		}
	}
	r.second(t, r.password(t), "recovery_code", r.codes[0], 200)
	told(identity.PurposeRecoveryCodeUsed)
	if !r.judge(t, r.id, "", r.codes[1]) {
		t.Fatal("a recovery code judged outside a login")
	}
	told(identity.PurposeRecoveryCodeUsed)
	r.remove(t, r.login, r.code(t, r.secret, 0), 204, "")
	told(identity.PurposeFactorRemoved)
	_, codes := r.confirmed(t, r.login)
	told(identity.PurposeFactorAdded)
	r.call(t, "DELETE", "/auth/mfa", r.login, `{"recovery_code":"`+codes[0]+`"}`, 204, "")
	told(identity.PurposeFactorRemoved, identity.PurposeRecoveryCodeUsed)
}

// A Transport that fails undoes nothing: the factor is turned on and removed all the same, and each notice is still handed to the Transport.
// A failed send is retried (the mail plugin's attempts), so a mail handed over again may come before a later notice: the test reads past repeats.
func TestMFANoticeFailureKeepsTheChange(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 10)
	r := newMailRig(t, func(ctx context.Context, m mail.Message) error {
		select { // a full inbox never holds the handler: the retries of a failed send are many
		case mails <- m:
		case <-ctx.Done():
		}
		return errors.New("down")
	})
	_, tk := r.user(t, "ann@example.com")
	tok := s(tk, "access_token")
	_, codes := r.confirmed(t, tok)
	r.factor(t, tok, "on", 10)
	r.call(t, "DELETE", "/auth/mfa", tok, `{"recovery_code":"`+codes[0]+`"}`, 204, "")
	r.factor(t, tok, "none", 0)
	sent := map[string]bool{}
	for range 40 { // the signup and the three notices, with their retries between them
		sent[mails.next(t).Purpose] = true
		if sent[identity.PurposeFactorAdded] && sent[identity.PurposeFactorRemoved] && sent[identity.PurposeRecoveryCodeUsed] {
			return
		}
	}
	t.Fatalf("sent %v", sent)
}

// The throttle counts a code before it is judged: past the limit the right code is refused too.
func TestMFACodesAreThrottled(t *testing.T) {
	t.Parallel()
	r, _, tok := mfaUser(t, "ann@example.com")
	secret := r.enrol(t, tok)
	r.sql(t, `DELETE FROM attempt`)
	for range 40 {
		if c, _, _ := r.do(t, "POST", "/auth/mfa/totp/confirm", tok, `{"code":"x"}`); c == 429 {
			if c, _, _ := r.do(t, "POST", "/auth/mfa/totp/confirm", tok, `{"code":"`+r.code(t, secret, 0)+`"}`); c != 429 {
				t.Fatalf("the right code past the limit: %d", c)
			}
			return
		}
	}
	t.Fatal("40 wrong codes and no 429")
}

// Only an access token of a person's own login touches the factor; enrolment needs a fresh login or the current password.
func TestMFAFactorByOwnLogin(t *testing.T) {
	t.Parallel()
	r, _, tok := mfaUser(t, "ann@example.com")
	_, codes := r.confirmed(t, tok)
	key := s(r.mint(t, tok, mintBodyOf("agent"), 201), "key")
	routes := []struct{ method, path, body string }{
		{"POST", "/auth/mfa/totp", `{}`},
		{"POST", "/auth/mfa/totp/confirm", `{"code":"123456"}`},
		{"POST", "/auth/mfa/recovery", `{}`},
		{"DELETE", "/auth/mfa", `{"recovery_code":"` + codes[0] + `"}`},
	}
	refused := func(name, token string, status int) {
		for _, q := range routes {
			if c, out, _ := r.do(t, q.method, q.path, token, q.body); c != status {
				t.Errorf("%s: %s %s: %d %v", name, q.method, q.path, c, out)
			}
		}
	}
	refused("an agent's key", key, 403)
	refused("no token", "", 401)
	r.kind.Store(z0.KindAgent)
	refused("an agent", tok, 403)
	r.kind.Store(z0.KindPerson)
	r.sql(t, `UPDATE token SET client_id = 'app1' WHERE kind = 'access'`)
	refused("an application's token", tok, 403)
	r.sql(t, `UPDATE token SET client_id = NULL`)
	r.factor(t, tok, "on", 10)

	// a stale login
	r.sql(t, `UPDATE token SET auth_time = now() - interval '11 minutes', amr = 'pwd otp mfa'`)
	r.call(t, "POST", "/auth/mfa/totp", tok, `{}`, 401, "insufficient_user_authentication")
	r.call(t, "POST", "/auth/mfa/recovery", tok, `{}`, 401, "insufficient_user_authentication")
	r.call(t, "DELETE", "/auth/mfa", tok, `{"recovery_code":"`+codes[0]+`"}`, 401, "insufficient_user_authentication")
	r.call(t, "POST", "/auth/mfa/totp", tok, `{"current":"not the password"}`, 403, "invalid_credentials")
	r.call(t, "DELETE", "/auth/mfa", tok, `{"current":"correct horse battery","recovery_code":"`+codes[0]+`"}`, 204, "")
	r.call(t, "POST", "/auth/mfa/totp", tok, `{"current":"correct horse battery"}`, 201, "")
}
