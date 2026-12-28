// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

// The count of the wrong codes of a second factor (RFC 4226 7.2) and its cap, identity.mfa.max_failures.

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
)

func (r *tokRig) failures(t *testing.T) int {
	t.Helper()
	return r.count(t, `SELECT failures FROM mfa`)
}

// setFailures puts the factor in the state n wrong codes leave: at the default cap of 10 the lock too, as the update that crossed it writes it.
func (r *tokRig) setFailures(t *testing.T, n int) {
	t.Helper()
	r.sql(t, `UPDATE mfa SET failures = $1::bigint, failed_at = now(), last_step = 0, locked_until = CASE WHEN $1::bigint >= 10 THEN now() + interval '1 hour' END`, n)
}

// locked is whether GET /users/{id} of the token's user shows the lock of the authenticator: authenticator_locked_until (kept by the trigger of mfa)
// is an instant still to come. An instant that has passed stays in the field (no clock moves a row), so a client compares it with its now.
func (r *tokRig) locked(t *testing.T, token string) bool {
	t.Helper()
	out := r.call(t, "GET", "/users/"+r.tokenUser(t, token), token, "", 200, "")
	until, err := time.Parse(time.RFC3339Nano, s(out, "authenticator_locked_until"))
	return err == nil && until.After(time.Now())
}

// A count halves each whole hour since the last wrong code (failed_at): at 16 and an hour and a minute old it is 8, below the cap of 10, and
// the next wrong code writes 9 from that, not 17.
func TestTheCountHalvesEachHour(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 16)
	r.sql(t, `UPDATE mfa SET failed_at = now() - interval '61 minutes', locked_until = now() - interval '1 minute'`) // the lock ends an hour after failed_at
	if r.locked(t, r.login) {
		t.Fatal("an hour later: locked")
	}
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
	if n := r.failures(t); n != 9 {
		t.Fatalf("a wrong code on a count of 16 an hour old: %d", n)
	}
	r.sql(t, `UPDATE mfa SET failed_at = now() - interval '121 minutes'`)
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
	if n := r.failures(t); n != 3 { // 9 >> 2 = 2, and one more
		t.Fatalf("a wrong code on a count of 9 two hours old: %d", n)
	}
}

// A right TOTP code does not clear the count: a guesser who knows the account's code of one step would otherwise start again at will.
func TestARightTOTPCodeKeepsTheCount(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 3)
	r.midStep(t)
	r.second(t, r.password(t), "code", r.code(t, r.secret, 0), 200)
	if n := r.failures(t); n != 3 {
		t.Fatalf("after a right code: %d", n)
	}
}

// A recovery code clears the count and its instant.
func TestARecoveryCodeClearsTheCount(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 3)
	r.second(t, r.password(t), "recovery_code", r.codes[0], 200)
	if n := r.failures(t); n != 0 {
		t.Fatalf("after a recovery code: %d", n)
	}
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE failed_at IS NULL`); n != 1 {
		t.Fatalf("failed_at kept after a recovery code")
	}
}

// A failed_at in the future (a clock stepped back) keeps the count: the cap holds and the right code is refused.
func TestAFutureFailedAtKeepsTheCount(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 10)
	r.sql(t, `UPDATE mfa SET failed_at = now() + interval '2 hours'`)
	r.remove(t, r.login, r.code(t, r.secret, 0), 403, "authenticator_locked")
	if !r.locked(t, r.login) {
		t.Fatal("a failed_at in the future: not locked")
	}
}

// remove asks POST /users/{id}/remove_authenticator (the shim of DELETE {Prefix}/mfa) with a TOTP code, past the throttle.
func (r *tokRig) remove(t *testing.T, token, code string, status int, answer string) {
	t.Helper()
	r.call(t, "POST", poPath(r.tokenUser(t, token), "remove_authenticator"), token, `{"code":"`+code+`"}`, status, answer)
}

// A lock that ended shows a PAST authenticator_locked_until (no clock moves a row, so the instant stays) and refuses nothing: the next attempt is judged, and a
// wrong code that does not reach the cap starts a new count and clears the instant; the right code then works.
func TestALockThatEndedShowsAPastInstantAndRefusesNothing(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 10)
	if !r.locked(t, r.login) {
		t.Fatal("ten wrong codes: not locked")
	}
	r.remove(t, r.login, r.code(t, r.secret, 0), 403, "authenticator_locked")
	r.sql(t, `UPDATE mfa SET failed_at = now() - interval '61 minutes', locked_until = now() - interval '1 minute'`) // the lock ends an hour after failed_at
	out := r.call(t, "GET", "/users/"+r.id, r.login, "", 200, "")
	if until := instant(out, "authenticator_locked_until"); until.IsZero() || !until.Before(time.Now()) {
		t.Fatalf("a lock that ended shows authenticator_locked_until %q, want a past instant", s(out, "authenticator_locked_until"))
	}
	if r.locked(t, r.login) {
		t.Fatal("a lock that ended reads as locked")
	}
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code") // judged, not refused as locked
	if n := r.failures(t); n != 6 {                                   // 10 halved by the hour, and one more
		t.Fatalf("a wrong code after the lock ended: %d failures, want 6", n)
	}
	if out := r.call(t, "GET", "/users/"+r.id, r.login, "", 200, ""); s(out, "authenticator_locked_until") != "" {
		t.Errorf("a new count below the cap left authenticator_locked_until %q", s(out, "authenticator_locked_until"))
	}
	r.midStep(t)
	r.remove(t, r.login, r.code(t, r.secret, 0), 204, "")
}

// Both callers of the judge count a compared and refused TOTP code, a right code of a spent step too; a recovery code starts the count
// again, a right TOTP code does not; a wrong recovery code counts nothing.
func TestMFAWrongCodesAreCounted(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.second(t, r.password(t), "code", r.code(t, r.secret, 3), 401)
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
	if n := r.failures(t); n != 2 {
		t.Fatalf("a wrong code at the second step and at the remove: %d counted", n)
	}
	r.second(t, r.password(t), "recovery_code", strings.Repeat("A", 26), 401)
	if n := r.failures(t); n != 2 {
		t.Fatalf("a wrong recovery code counted: %d", n)
	}
	r.midStep(t)
	right := r.code(t, r.secret, 0)
	r.second(t, r.password(t), "code", right, 200)
	if n := r.failures(t); n != 2 {
		t.Fatalf("a right code clears nothing: %d", n)
	}
	r.second(t, r.password(t), "code", right, 401)
	if n := r.failures(t); n != 3 {
		t.Fatalf("a right code of a spent step: %d counted", n)
	}
	r.second(t, r.password(t), "recovery_code", r.codes[0], 200)
	if n := r.failures(t); n != 0 {
		t.Fatalf("after a recovery code: %d", n)
	}
	r.stale(t, r.id)
	r.remove(t, r.login, r.code(t, r.secret, 3), 401, "insufficient_user_authentication")
	if n := r.failures(t); n != 0 {
		t.Fatalf("a stale login counted: %d", n)
	}
}

// A second factor that is judged writes one record, at the second step and at the remove. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestSecondFactorEventsAreLogged_Spec_ASVS_16_3(t *testing.T) {
	r := enrolledUser(t)
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	r.second(t, r.password(t), "code", r.code(t, r.secret, 3), 401)
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
	// a wrong code that reaches the cap logs the lock too, after its commit, at both callers
	r.setFailures(t, 9)
	r.second(t, r.password(t), "code", r.code(t, r.secret, 3), 401)
	r.setFailures(t, 9)
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
	r.second(t, r.password(t), "recovery_code", r.codes[0], 200)
	log := buf.String()
	if n := strings.Count(log, "event=second_factor outcome=refused"); n != 4 {
		t.Errorf("%d refusals in:\n%s", n, log)
	}
	if n := strings.Count(log, "event=mfa_locked"); n != 2 {
		t.Errorf("%d locks logged, want 2, in:\n%s", n, log)
	}
	if !strings.Contains(log, "event=second_factor outcome=ok") || !strings.Contains(log, "factor=recovery") || strings.Contains(log, r.codes[0]) {
		t.Errorf("%s", log)
	}
}

// At the cap no TOTP code is judged, at both callers; the update that reaches it tells the person once; a password reset does not unlock;
// a recovery code does.
func TestMFALockoutAtTheCap(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 8)
	r.second(t, r.password(t), "code", r.code(t, r.secret, 3), 401)
	r.mails.none(t, "below the cap")
	r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
	if m := r.mails.next(t); m.Purpose != identity.PurposeAuthenticatorLocked || m.To != r.email || m.Code != "" {
		t.Fatalf("the notice: %q to %q", m.Purpose, m.To)
	}

	right := r.code(t, r.secret, 0)
	r.remove(t, r.login, right, 403, "authenticator_locked")
	ch := r.password(t)
	r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","code":"`+right+`"}`, 401, "authenticator_locked")
	if n := r.count(t, `SELECT attempts FROM token WHERE kind = 'mfa' AND used_at IS NULL ORDER BY created_at DESC LIMIT 1`); n != 1 {
		t.Errorf("a locked code cost %d attempts of the challenge", n)
	}
	if !r.locked(t, r.login) {
		t.Error("the update that reached the cap left no authenticator_locked_until")
	}
	r.second(t, r.password(t), "recovery_code", strings.Repeat("A", 26), 401)
	if n := r.failures(t); n != 10 {
		t.Fatalf("%d failures, want the cap", n)
	}
	r.mails.none(t, "past the cap")

	if c, out := r.byMail(t, "reset", `,"password":"another horse battery"`); c != 401 || s(out, "code") != "mfa_required" {
		t.Fatal(c, out)
	}
	r.pw = "another horse battery"
	if n := r.failures(t); n != 10 {
		t.Fatalf("a password reset: %d failures", n)
	}
	for len(r.mails) > 0 {
		<-r.mails
	}

	out := r.second(t, r.password(t), "recovery_code", r.codes[0], 200)
	if r.locked(t, s(out, "access_token")) || r.failures(t) != 0 {
		t.Fatalf("after a recovery code: locked, or %d failures", r.failures(t))
	}
	r.midStep(t)
	r.second(t, r.password(t), "code", r.code(t, r.secret, 0), 200)
}

// A seal that does not open is a fault of the deployment, not a guess: nothing is counted. Neither is a code against an unconfirmed factor.
func TestMFAUncountedRefusals(t *testing.T) {
	t.Parallel()
	r, _, tok := mfaUser(t, "ann@example.com")
	r.enrol(t, tok)
	r.remove(t, tok, "000000", 409, "authenticator_not_enabled")
	if n := r.failures(t); n != 0 {
		t.Fatalf("an unconfirmed factor: %d counted", n)
	}
	r.confirmed(t, tok)
	r.sql(t, `UPDATE mfa SET secret = $1`, base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 59)...))) // the form of a seal, of no key
	r.remove(t, tok, "000000", 403, "invalid_code")
	if n := r.failures(t); n != 0 {
		t.Fatalf("a factor that does not open: %d counted", n)
	}
}

// Wrong codes sent at once are counted once each up to the cap, and one of them tells the person.
func TestMFAConcurrentWrongCodes(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.setFailures(t, 7)
	wrong := `{"code":"` + r.code(t, r.secret, 3) + `"}`
	r.sql(t, `DELETE FROM attempt`)
	got := make([]string, 5)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			c, out, _ := r.do(t, "DELETE", "/auth/mfa", r.login, wrong)
			got[i] = strconv.Itoa(c) + " " + s(out, "code")
		})
	}
	wg.Wait()
	n := map[string]int{}
	for _, g := range got {
		n[g]++
	}
	if n["403 invalid_code"] != 3 || n["403 authenticator_locked"] != 2 || r.failures(t) != 10 {
		t.Fatalf("%v, %d failures", n, r.failures(t))
	}
	if m := r.mails.next(t); m.Purpose != identity.PurposeAuthenticatorLocked {
		t.Fatal(m.Purpose)
	}
	r.mails.none(t, "a second notice")
}

// The cap is a live setting: a stored value changed while the module runs locks and unlocks.
func TestMFAMaxFailuresIsALiveSetting(t *testing.T) {
	t.Parallel()
	r := buildRig(t, rigSpec{stored: map[string]string{}})
	_, tk := r.user(t, "ann@example.com")
	tok := s(tk, "access_token")
	secret, _ := r.confirmed(t, tok)
	r.setFailures(t, 2)
	if r.locked(t, tok) {
		t.Fatal("two wrong codes under the default cap of 10: locked")
	}
	r.sql(t, `INSERT INTO setting_rows VALUES (gen_random_uuid(), 1, now(), now(), NULL, NULL, NULL, NULL, NULL, NULL, 'identity.mfa.max_failures', '2', 'active')`)
	settle()
	r.remove(t, tok, r.code(t, secret, 0), 403, "authenticator_locked") // the lowered cap holds the two failures the row has: no code is judged, the right one too
	r.sql(t, `UPDATE setting_rows SET value = '3'`)
	settle()
	r.remove(t, tok, r.code(t, secret, 3), 403, "invalid_code") // two failures are under the raised cap: the wrong code is judged, and its count reaches it
	if !r.locked(t, tok) {
		t.Fatal("the wrong code that reached the cap of 3 left no authenticator_locked_until")
	}
	r.remove(t, tok, r.code(t, secret, 0), 403, "authenticator_locked")
}
