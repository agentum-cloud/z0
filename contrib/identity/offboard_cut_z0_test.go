// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// Review of 18.2d-3, findings H2, H3, M2 and L1: credentials of before a mark that no test presented, and the shipped row of the table of user.

// Go test 5 (Lean L-b, the codes): a reset code asked for before end_sessions, before factor_reset, and before a disable and an enable is refused after
// them, with the module's collection unable to run (freeze: the code is still in the table, only the cut stops it); a code asked for after the mark works.
// Mutation: `created_at > cutS` dropped from `judgeable` (verify.go).
func TestAnOpenResetCodeOfBeforeTheMarkIsRefused(t *testing.T) {
	t.Parallel()
	for _, actions := range [][]string{{"end_sessions"}, {"factor_reset"}, {"disable", "enable"}} {
		t.Run(strings.Join(actions, "+"), func(t *testing.T) {
			t.Parallel()
			o := newOffboard(t)
			if actions[0] == "factor_reset" {
				o.r.confirmed(t, o.annTok)
			}
			ask := func() (challenge, code string) {
				c, out, _ := o.r.do(t, "POST", "/auth/otp", "", jsonOf(map[string]string{"email": "ann@example.com", "purpose": identity.PurposeReset}))
				if c != 202 {
					t.Fatalf("otp: %d %v", c, out)
				}
				return s(out, "challenge"), o.mailed(t, identity.PurposeReset).Code
			}
			ch, code := ask()
			thaw := o.freeze(t)
			for _, a := range actions {
				if c := o.act(t, o.bobTok, o.ann, a); c != 200 {
					t.Fatalf("%s: %d", a, c)
				}
			}
			if n := o.r.count(t, `SELECT count(*) FROM identity.otp WHERE user_id = '`+o.ann+`' AND used_at IS NULL`); n == 0 {
				t.Fatal("the collection ran: the test proves only the garbage")
			}
			if c, out := o.r.prove(t, ch, "ann@example.com", identity.PurposeReset, code, enrolNewPW); c != 401 {
				t.Errorf("a reset code of before %s: %d %v, want 401", strings.Join(actions, " and "), c, out)
			}
			thaw() // a reset revokes the tokens: it cannot commit while they are frozen
			ch2, code2 := ask()
			if c, out := o.r.prove(t, ch2, "ann@example.com", identity.PurposeReset, code2, enrolNewPW); c != 200 {
				t.Errorf("a reset code of after the mark: %d %v, want 200", c, out)
			}
		})
	}
}

// Go test 5 (Lean L-b, the enrolment challenge): the challenge of a login that the rows refuse until a factor is enrolled, made before a mark, opens no
// step of the enrolment after it (the secret, the first code), whichever mark: end_sessions' and disable's, factor_reset's. The step before the mark
// is the control. Mutation: `created_at > cutS` dropped from the three reads of the enrol row (mfa_enrol.go: enrolUser, enrolSecret, confirmEnrol).
func TestAnEnrolmentChallengeOfBeforeTheMarkOpensNoStep(t *testing.T) {
	t.Parallel()
	for _, mark := range []string{"sessions_valid_after", "factors_reset_at"} {
		t.Run(mark, func(t *testing.T) {
			t.Parallel()
			r := forcedRig(t, true)
			r.midStep(t)
			ch := r.forced(t, enrolPW)
			secret := r.secretOf(t, ch)
			r.sql(t, `UPDATE users SET `+mark+` = now() WHERE id = $1`, r.id)
			issued := r.count(t, issuedSQL)
			r.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+ch+`"}`, 401, "invalid_code")
			r.confirmWith(t, ch, r.code(t, secret, 0), 401, "invalid_code")
			if n := r.count(t, `SELECT count(*) FROM identity.mfa WHERE confirmed_at IS NOT NULL`); n != 0 || r.count(t, issuedSQL) != issued {
				t.Errorf("a challenge of before the mark enrolled a factor (%d) or issued a token (%d more)", n, r.count(t, issuedSQL)-issued)
			}
		})
	}
}

// Go test 3 (M2): the shipped row of the table of user (testdata/tables.json) lets a person with a direct login of at most 300 s do the four actions on a
// user, and nobody else: the administrator's own token issued to an OAuth client, an agent key of the administrator with users:disable, and a login older
// than 300 s each get no answer but a refusal, and change nothing; the fresh direct login gets 200. Mutations: the direct row (the `not` on `$actor.via` and the
// `$request.token` atom of docs/policy.md), and `$request.auth_age`, dropped from the row.
func TestTheShippedRowOfTheUserTableNeedsAFreshDirectPerson(t *testing.T) {
	t.Parallel()
	tables, err := os.ReadFile("testdata/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	o := newOffboard(t)
	var shipped []struct {
		Name  string
		Table json.RawMessage
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(string(tables), "00000000-0000-4000-8000-0000000000ad", o.bob)), &shipped); err != nil {
		t.Fatal(err)
	}
	for _, e := range shipped {
		if e.Name == "user" {
			setTable(t, o.r.srv.URL, "user", string(e.Table))
		}
	}
	agent := s(o.r.mint(t, o.bobTok, `{"name":"k","kind":"agent","scopes":["users:read","users:disable"],"audience":["`+resource+`"]}`, 201), "key")
	_, clientTok, _ := o.grant(t, o.bob)
	o.r.exec(t, `UPDATE identity.token SET scopes = '{users:read,users:disable}' WHERE actor = $1::uuid AND client_id = $2`, o.bob, o.client)
	o.r.sql(t, `UPDATE identity.token SET auth_time = now() - interval '1 hour' WHERE actor = $1 AND kind = 'access' AND client_id IS NULL`, o.bob)
	_, _, h := o.r.do(t, "GET", "/users/"+o.ann, o.annTok, "") // the shipped row lets the administrator read nobody: ann's own read gives the ETag the write needs
	disable := func(tok string) int {
		c, _, _ := o.r.do(t, "POST", "/users/"+o.ann+"/disable", tok, `{}`, "If-Match", h.Get("ETag"))
		return c
	}
	for who, tok := range map[string]string{"the administrator's client token": clientTok, "an agent key with users:disable": agent, "a login an hour old": o.bobTok} {
		if c := disable(tok); c != 401 && c != 403 && c != 404 {
			t.Errorf("%s: %d, want a refusal", who, c)
		}
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE disabled_at IS NOT NULL`); n != 0 {
		t.Fatalf("%d users disabled by a refused call", n)
	}
	_, tk := o.r.login(t, "bob@example.com", annPassword)
	if c := disable(s(tk, "access_token")); c != 200 {
		t.Errorf("the fresh direct login: %d, want 200", c)
	}
}

// Review L1 (Risk 1 of phase 1) and the lead's ruling "an ended session's record is ended": after end_sessions no record of before has a live family
// and none looks live, with the collection unable to run (freezeCollect): the trigger users_cut_tokens ended the records in the commit of the mark.
// Mutation: the trigger dropped from the migration; `created_at > cutS` dropped from `liveToken` (sessions.go).
func TestTheListOfSessionsHasNoneOfBeforeTheMark(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.hold(t)
	if n := o.r.liveRecords(t, o.ann); n < 2 {
		t.Fatalf("%d live records before: the test would prove nothing", n)
	}
	o.freezeCollect(t)
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
		t.Fatalf("end_sessions: %d", c)
	}
	if n := o.r.liveRecords(t, o.ann); n != 0 {
		t.Errorf("%d records of an ended session look live after end_sessions", n)
	}
	c, tk := o.r.login(t, "ann@example.com", annPassword)
	if c != 200 {
		t.Fatalf("a login after end_sessions: %d %v", c, tk)
	}
	if c, _, _ := o.r.do(t, "GET", "/sessions", o.annTok, ""); c != 401 {
		t.Errorf("the login of before the mark lists sessions: %d", c)
	}
	if got := o.r.sessions(t, s(tk, "access_token")); !slicesHas(ids(got), o.r.family(t, s(tk, "access_token"))) {
		t.Errorf("the new login's record is not listed: %v", ids(got))
	}
}
