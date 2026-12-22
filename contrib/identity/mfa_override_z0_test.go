// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// G3 P2e: the second factor is four overrides of the user (POST /users/{id}/enrol_authenticator, confirm_authenticator, remove_authenticator, regenerate_recovery_codes) and the
// state is on the user (recovery_codes_left, authenticator_confirm_until, authenticator_locked_until, mfa_confirmed_at). Every test here calls the new paths; none goes through
// the shim of tokRig.ownRoute.

// secretOf is the secret an enrol_authenticator answer carries.
func secretOf(t *testing.T, out map[string]any) []byte {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s(out, "secret"))
	if err != nil || len(secret) != 20 || !strings.Contains(s(out, "uri"), "secret="+s(out, "secret")) {
		t.Fatalf("an enrol answer: %v %v", out, err)
	}
	return secret
}

// recoveryCodes is the list of recovery codes an answer carries.
func recoveryCodes(out map[string]any) (codes []string) {
	list, _ := out["recovery_codes"].([]any)
	for _, c := range list {
		codes = append(codes, c.(string))
	}
	return codes
}

// factorState is the stored second factor and recovery codes, whole (a test of a refusal compares it before and after).
func (r *tokRig) factorState(t *testing.T) string {
	t.Helper()
	var st string
	if err := r.pool.QueryRow(context.Background(), `SELECT coalesce((SELECT secret || created_at::text || coalesce((SELECT u.mfa_confirmed_at::text FROM users u WHERE u.id = user_id), '') || failures::text FROM mfa), '')
		|| '|' || coalesce((SELECT string_agg(digest || coalesce(used_at::text, ''), ',' ORDER BY digest) FROM recovery), '')`).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

// The secret and the codes are a person's own login's alone: an agent's key, an agent's login, a token with a Via (a person's delegate) and a token
// issued to an application get 403 on all four actions, with no secret and no code in the answer, and nothing written (the factor and the codes are
// the same bytes). Another person's id is 404, no token 401. The person's own call, the control, works.
func TestOnlyAPersonSeesTheSecretOrTheCodes(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	bobID, _ := r.user(t, "bob@example.com")
	secret, _ := r.confirmed(t, tok)
	key := s(r.mint(t, tok, mintBodyOf("agent"), 201), "key")
	app := clientToken(t, r, id, "app", "users:enrol_authenticator", "users:confirm_authenticator", "users:remove_authenticator", "users:regenerate_recovery_codes")
	bodies := map[string]string{
		"enrol_authenticator":       `{}`,
		"confirm_authenticator":     `{"code":"123456"}`,
		"remove_authenticator":      `{"code":"` + r.code(t, secret, 0) + `"}`,
		"regenerate_recovery_codes": `{}`,
	}
	before := r.factorState(t)
	refused := func(name, token string, status int) {
		t.Helper()
		for action, body := range bodies {
			c, out, _ := r.do(t, "POST", poPath(id, action), token, body)
			if c != status || out["secret"] != nil || out["uri"] != nil || out["recovery_codes"] != nil {
				t.Errorf("%s at %s: %d %v, want %d with no secret and no code", name, action, c, out, status)
			}
		}
		if got := r.factorState(t); got != before {
			t.Errorf("%s: the factor or its codes changed", name)
		}
	}
	refused("an agent's key", key, 403)
	refused("an application's token", app, 403)
	r.kind.Store(z0.KindAgent)
	refused("an agent's login", tok, 403)
	r.kind.Store(z0.KindPerson)
	r.edit.Store(func(p z0.Principal) z0.Principal { p.Via = "an-agent"; return p })
	refused("a token with a Via", tok, 403)
	r.edit.Store(func(p z0.Principal) z0.Principal { return p })
	refused("no token", "", 401)
	for action, body := range bodies {
		if c, out, _ := r.do(t, "POST", poPath(bobID, action), tok, body); c != 404 {
			t.Errorf("%s of another person's id: %d %v, want 404", action, c, out)
		}
	}
	// the control: the person's own login is not refused, so the refusals above are about the caller
	r.sql(t, `UPDATE token SET amr = 'pwd otp mfa' WHERE kind = 'access' AND client_id IS NULL`)
	if c, out, _ := r.do(t, "POST", poPath(id, "regenerate_recovery_codes"), tok, `{}`); c != 200 || len(recoveryCodes(out)) != 10 {
		t.Fatalf("the person's own regenerate: %d %v", c, out)
	}
}

// The secret of an enrolment and the recovery codes are answered once and are in no other place: not in a later read of the user, not
// in the log (captured with slog, debug level), not in any row of any table of the app or the module (the outbox, the audit, the record's
// versions, the challenges), and the codes a person typed (a wrong code, a password) are in no answer either. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheSecretIsInNoTrace(t *testing.T) {
	r, id, tok := mfaUser(t, "ann@example.com")
	logs := &poLog{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	const wrong, wrong2, current = "Zq7wrongcode", "Zq7wrongtwo", "Zq7-unique-current-pw"
	var seen strings.Builder
	step := func(method, path, body string, want int) map[string]any {
		t.Helper()
		r.sql(t, `DELETE FROM attempt`)
		c, out, h := r.do(t, method, path, tok, body)
		if c != want {
			t.Fatalf("%s %s: %d %v, want %d", method, path, c, out, want)
		}
		if c >= 400 || method == "GET" { // an answer that is not the one that carries the secret or the codes
			fmt.Fprintf(&seen, "%v %v\n", out, h)
		}
		return out
	}
	first := secretOf(t, step("POST", poPath(id, "enrol_authenticator"), `{}`, 201))
	second := secretOf(t, step("POST", poPath(id, "enrol_authenticator"), `{}`, 201)) // draws a new one, replaces the first
	step("POST", poPath(id, "confirm_authenticator"), `{"code":"`+wrong+`"}`, 403)
	codes := recoveryCodes(step("POST", poPath(id, "confirm_authenticator"), `{"code":"`+r.code(t, second, 0)+`"}`, 200))
	step("GET", "/users/"+id, "", 200)
	step("POST", poPath(id, "remove_authenticator"), `{"current":"`+current+`","code":"`+wrong2+`"}`, 403)
	if len(codes) != 10 {
		t.Fatalf("recovery codes: %v", codes)
	}
	needles := []string{wrong, wrong2, current}
	for _, secret := range [][]byte{first, second} {
		needles = append(needles, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret))
	}
	for _, c := range codes {
		needles = append(needles, c, strings.ReplaceAll(c, "-", ""))
	}
	for _, n := range needles {
		if strings.Contains(seen.String(), n) {
			t.Errorf("%s is in an answer", n)
		}
		if strings.Contains(logs.String(), n) {
			t.Errorf("%s is in the log", n)
		}
	}
	if hits := r.holding(t, needles...); len(hits) > 0 {
		t.Errorf("a secret, a code or a typed value is stored in the clear: %v", hits)
	}
}

// 18.35 L4 (M15): the security event of a confirm says "refused" only when a wrong code's count was committed. A confirm whose transaction fails
// after the code check (a trigger of mfa raises) is a 503 and writes no "refused" event; a wrong code still writes one, and the same code
// goes through once the fault is gone. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAConfirmWhoseTransactionFailsWritesNoRefusedEvent(t *testing.T) {
	pgtest.Own(t) // the test adds a function
	r, id, tok := mfaUser(t, "ann@example.com")
	logs := &poLog{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	const refused = "event=enrol outcome=refused"
	secret := secretOf(t, r.call(t, "POST", poPath(id, "enrol_authenticator"), tok, `{}`, 201, ""))
	r.call(t, "POST", poPath(id, "confirm_authenticator"), tok, `{"code":"Zq7wrongcode"}`, 403, "invalid_code")
	if n := strings.Count(logs.String(), refused); n != 1 {
		t.Fatalf("a wrong code wrote %d refused events, want 1: %s", n, logs)
	}
	r.sql(t, `CREATE FUNCTION zz_boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$;
		CREATE TRIGGER zz_mfa BEFORE UPDATE ON mfa FOR EACH ROW EXECUTE FUNCTION zz_boom()`)
	r.call(t, "POST", poPath(id, "confirm_authenticator"), tok, `{"code":"`+r.code(t, secret, 0)+`"}`, 503, "")
	if n := strings.Count(logs.String(), refused); n != 1 {
		t.Errorf("a confirm whose transaction failed wrote a refused event: %d in all\n%s", n, logs)
	}
	r.sql(t, `DROP TRIGGER zz_mfa ON mfa`)
	r.call(t, "POST", poPath(id, "confirm_authenticator"), tok, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, "")
}

// Each enrolment draws a new secret and replaces the unconfirmed one: the first secret confirms nothing, the second confirms, and a factor that is
// on refuses a third (409, nothing drawn).
func TestTwoEnrolsDrawTwoSecrets(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	first := secretOf(t, r.call(t, "POST", poPath(id, "enrol_authenticator"), tok, `{}`, 201, ""))
	second := secretOf(t, r.call(t, "POST", poPath(id, "enrol_authenticator"), tok, `{}`, 201, ""))
	if bytes.Equal(first, second) {
		t.Fatal("two enrolments drew the same secret")
	}
	if n := r.count(t, `SELECT count(*) FROM mfa`); n != 1 {
		t.Fatalf("%d factor rows, want the one the second enrolment replaced", n)
	}
	r.call(t, "POST", poPath(id, "confirm_authenticator"), tok, `{"code":"`+r.code(t, first, 0)+`"}`, 403, "invalid_code")
	out := r.call(t, "POST", poPath(id, "confirm_authenticator"), tok, `{"code":"`+r.code(t, second, 0)+`"}`, 200, "")
	if n := len(recoveryCodes(out)); n != 10 {
		t.Fatalf("the confirm answered %d recovery codes, want 10: %v", n, out)
	}
	before := r.factorState(t)
	r.call(t, "POST", poPath(id, "enrol_authenticator"), tok, `{}`, 409, "authenticator_enabled")
	if r.factorState(t) != before {
		t.Error("an enrolment against a factor that is on changed it")
	}
}

// recovery_codes_left, authenticator_confirm_until and mfa_confirmed_at follow the factor on the user: an enrolment shows an instant within confirm_ttl and no
// count; the confirm shows ten codes and no pending instant; a use makes nine; a regenerate makes ten new ones and voids the old; a remove with a
// recovery code empties all. (That no request writes a Generated field is memberPatches of users_guard_z0_test.go.)
func TestRecoveryLeftFollowsConfirmUseRegenerateAndRemove(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	user := func() map[string]any { return r.call(t, "GET", "/users/"+id, tok, "", 200, "") }
	left := func() int { v, _ := user()["recovery_codes_left"].(float64); return int(v) }
	if out := user(); out["recovery_codes_left"] != nil || s(out, "authenticator_confirm_until") != "" || s(out, "mfa_confirmed_at") != "" {
		t.Fatalf("a user with no factor: %v", out)
	}
	secret := secretOf(t, r.call(t, "POST", poPath(id, "enrol_authenticator"), tok, `{}`, 201, ""))
	out := user()
	if until := instant(out, "authenticator_confirm_until"); !until.After(time.Now()) || until.After(time.Now().Add(11*time.Minute)) || out["recovery_codes_left"] != nil {
		t.Fatalf("a half-done enrolment: authenticator_confirm_until %q within the next 10 minutes, no codes: %v", s(out, "authenticator_confirm_until"), out)
	}
	codes := recoveryCodes(r.call(t, "POST", poPath(id, "confirm_authenticator"), tok, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, ""))
	if out := user(); len(codes) != 10 || left() != 10 || s(out, "authenticator_confirm_until") != "" || s(out, "mfa_confirmed_at") == "" {
		t.Fatalf("after the confirm: %d codes, recovery_codes_left %d: %v", len(codes), left(), out)
	}
	if !r.judge(t, id, "", codes[0]) || left() != 9 {
		t.Fatalf("after a recovery code was used: recovery_codes_left %d, want 9", left())
	}
	r.sql(t, `UPDATE token SET amr = 'pwd otp mfa'`)
	fresh := recoveryCodes(r.call(t, "POST", poPath(id, "regenerate_recovery_codes"), tok, `{}`, 200, ""))
	if len(fresh) != 10 || left() != 10 || r.judge(t, id, "", codes[1]) || !r.judge(t, id, "", fresh[0]) || left() != 9 {
		t.Fatalf("after a regenerate: %d new codes, recovery_codes_left %d (the old code worked: %v)", len(fresh), left(), codes[1])
	}
	r.call(t, "POST", poPath(id, "remove_authenticator"), tok, `{"recovery_code":"`+fresh[1]+`"}`, 204, "")
	if out := user(); left() != 0 || s(out, "mfa_confirmed_at") != "" || out["recovery_codes_left"] != nil {
		t.Fatalf("after the remove: %v", out)
	}
	if n := r.count(t, `SELECT count(*) FROM recovery`) + r.count(t, `SELECT count(*) FROM mfa`); n != 0 {
		t.Fatalf("the remove left %d rows of the factor", n)
	}
}
