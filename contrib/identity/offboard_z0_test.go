// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// The four actions of an administrator on a user (z0-laws Offboard.lean, docs/identity.md "When someone leaves"): end_sessions, disable and enable,
// made by core's route POST /users/{id}/{action} as the administrator, and reset_factors, the module's override at the same path (204), judged by the
// rows of the table of user as the administrator, effective at the commit by the marks sessions_valid_after and factors_reset_at; the module's handler
// only deletes the open codes after it. The people: ann leaves, bob is the administrator the rows name.

const annPassword = "correct horse battery"

// offboardRow lets the person admin do the four actions on every user, and read one (the route reads the record for its ETag).
func offboardRow(admin string) string {
	return `{"key":"admin-offboards","when":{"all":[{"field":"$request.action","in":["end_sessions","reset_factors","disable","enable"]},` +
		`{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"` + admin + `"}]},"then":{"effect":"allow"}}`
}

// adminReads lets the user id read every user, of any kind.
func adminReads(id string) string {
	return `{"key":"admin-reads-users","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.id","eq":"` + id + `"}]},"then":{"effect":"allow"}}`
}

type offboard struct {
	*leaving
	mails inbox
}

// newOffboard is a provider's app with ann, bob (the administrator, named by a row of the table of user) and a Transport.
func newOffboard(t *testing.T, extra ...string) *offboard {
	t.Helper()
	mails := make(inbox, 32)
	l := newLeavingOwn(t, nil, mails.send, nil)
	o := &offboard{l, mails}
	o.rows(t, append([]string{offboardRow(l.bob)}, extra...)...)
	return o
}

// rows puts the table of user in force: the person's own read, the module's writes, the administrator's read and the rows given.
func (o *offboard) rows(t *testing.T, rows ...string) {
	t.Helper()
	setTable(t, o.r.srv.URL, "user", rowsTable("", append([]string{ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers, adminReads(o.bob)}, rows...)...))
}

// acted is the status of an action that was made: reset_factors, the module's override, answers 204; core's route 200.
func acted(action string) int {
	if action == "reset_factors" {
		return http.StatusNoContent
	}
	return http.StatusOK
}

// act is POST /users/{id}/{action} of core with token (the ETag read first), and answers the status.
func (o *offboard) act(t *testing.T, token, id, action string) int {
	t.Helper()
	c, _ := o.actBody(t, token, id, action, `{}`)
	return c
}

// actBody is act with a body, and answers the body too.
func (o *offboard) actBody(t *testing.T, token, id, action, body string) (int, map[string]any) {
	t.Helper()
	hdr := []string{"If-Match", "*"} // a user the caller cannot read has no ETag: the rows still judge the write
	if _, _, h := o.r.do(t, "GET", "/users/"+id, token, ""); h.Get("ETag") != "" {
		hdr = []string{"If-Match", h.Get("ETag")}
	}
	c, out, _ := o.r.do(t, "POST", "/users/"+id+"/"+action, token, body, hdr...)
	return c, out
}

// works says the bearer still opens the notes (a login, a key, a token of a grant and a token issued to a client all read them).
func (o *offboard) works(t *testing.T, token string) bool {
	t.Helper()
	c, _, _ := o.r.do(t, "GET", "/notes", token, "")
	return c == http.StatusOK
}

// freeze leaves the cut alone to end a login, until the test calls thaw: the trigger users_cut_tokens is off (no token is revoked at the commit of a
// mark) and the module's collection after the commit cannot run (see freezeCollect). It does not stop an insert or a read.
func (o *offboard) freeze(t *testing.T) (thaw func()) {
	t.Helper()
	o.r.sql(t, `ALTER TABLE users DISABLE TRIGGER users_cut_tokens`)
	thawCollect := o.freezeCollect(t)
	var once sync.Once
	thaw = func() {
		once.Do(func() {
			thawCollect()
			o.r.sql(t, `ALTER TABLE users ENABLE TRIGGER users_cut_tokens`)
		})
	}
	identity.AtEnd(t, thaw)
	return thaw
}

// freezeCollect makes the module's collection fail until the test calls thaw: a statement trigger on the delete of open codes, the first write of
// the collection, raises. The trigger users_cut_tokens stays on, so the tokens of a cut family are revoked at the commit as in production.
func (o *offboard) freezeCollect(t *testing.T) (thaw func()) {
	t.Helper()
	o.r.sql(t, `CREATE FUNCTION identity.freeze_gc() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the collection is frozen'; END $$`)
	o.r.sql(t, `CREATE TRIGGER freeze_gc BEFORE DELETE ON otp FOR EACH STATEMENT EXECUTE FUNCTION identity.freeze_gc()`)
	var once sync.Once
	thaw = func() {
		once.Do(func() {
			o.r.sql(t, `DROP TRIGGER freeze_gc ON otp`)
			o.r.sql(t, `DROP FUNCTION identity.freeze_gc()`)
		})
	}
	identity.AtEnd(t, thaw)
	return thaw
}

// eventually waits for ok, for at most half a minute.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("after half a minute: %s", what)
}

// collected waits until the module's collection left no live token of ann (a revoked one is garbage no more).
func (o *offboard) collected(t *testing.T) {
	t.Helper()
	eventually(t, "a live token of ann is left", func() bool {
		return o.r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+o.ann+`' AND deleted_at IS NULL AND created_at <=(SELECT greatest(sessions_valid_after, factors_reset_at) FROM users WHERE id = '`+o.ann+`')`) == 0
	})
}

// held are the credentials of ann: what a disable or a factor reset ends.
type held struct {
	refresh string
	bearers map[string]string // what authenticates: a login, a key, the access token of a consent, a token issued to a client
	gid     string
}

// hold gives ann one of each: a login and its refresh token, a key, a browser session, a half-done login, a code in flight, an open code of the
// mail, a consent with its tokens and a token issued to a client.
func (o *offboard) hold(t *testing.T) held {
	t.Helper()
	c, tk := o.r.login(t, "ann@example.com", annPassword)
	if c != 200 {
		t.Fatalf("ann's login: %d %v", c, tk)
	}
	key := s(o.r.mint(t, o.annTok, `{"name":"k","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	for _, kind := range []string{"browser", "mfa", "code"} {
		// not insertToken: its rows are made a second ahead, and a mark floors above every row, so a login right after would be under it
		o.r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
			VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), $2, gen_random_uuid()::text, $1::uuid, '', '', now(), 'pwd', now() + interval '1 day')`, o.ann, kind)
	}
	o.r.exec(t, `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, expires_at)
		VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), encode(sha256(gen_random_uuid()::text::bytea), 'hex'), '`+o.ann+`', 'ann@example.com', 'reset', now() + interval '1 hour')`)
	gid, grantAccess, _ := o.grant(t, o.ann)
	h := held{refresh: s(tk, "refresh_token"), gid: gid, bearers: map[string]string{"login": s(tk, "access_token"), "key": key, "consent": grantAccess,
		"client token": o.orphan(t, o.ann, o.client)}}
	for name, tok := range h.bearers {
		if !o.works(t, tok) {
			t.Fatalf("%s does not read the notes before: the test would prove nothing", name)
		}
	}
	return h
}

// codeVerifier is the PKCE verifier of every code openCode makes.
var codeVerifier = strings.Repeat("v", 43)

// openCode writes an open code of ann's consent (hold or grant made it), for the client, with a challenge for codeVerifier, and returns it.
func (o *offboard) openCode(t *testing.T) string {
	t.Helper()
	sum := sha256.Sum256([]byte(codeVerifier))
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	code := "z0cd_" + base64.RawURLEncoding.EncodeToString(b)
	o.r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, grant_id, redirect_uri, code_challenge)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'code', gen_random_uuid()::text, $2::uuid, 'notes:read', $3 || ' ' || $4, now(), 'pwd', now() + interval '1 hour', 'person', $5,
		(SELECT id FROM oauth_grants WHERE actor_id = $7::uuid LIMIT 1), 'http://127.0.0.1:8765/cb', $6)`, code, o.ann, resource, rsAddr, o.client, base64.RawURLEncoding.EncodeToString(sum[:]), o.ann)
	return code
}

// redeem is the client's POST /token of a code openCode made.
func (o *offboard) redeem(t *testing.T, code string) (int, map[string]any) {
	t.Helper()
	return o.form(t, "/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"http://127.0.0.1:8765/cb"}, "code_verifier": {codeVerifier}, "client_id": {o.client}}, "", "")
}

// Law OAuth.change_voids_codes: an unused code of an application, made before the person's change of password, ends at the commit of the change
// (revokeClientTokens), and /token refuses it: invalid_grant. A code made before and redeemed before the change is the control.
func TestAPasswordChangeEndsAnUnusedCodeOfAnApplication(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.grant(t, o.ann)
	control, unused := o.openCode(t), o.openCode(t)
	if c, out := o.redeem(t, control); c != 200 {
		t.Fatalf("the control code before the change: %d %v", c, out)
	}
	if c, out, _ := o.r.do(t, "POST", "/users/"+o.ann+"/change_password", o.annTok, `{"new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change of password: %d %v", c, out)
	}
	if n := o.r.count(t, `SELECT count(*) FROM token WHERE digest = encode(sha256(convert_to('`+unused+`', 'UTF8')), 'hex') AND deleted_at IS NULL`); n != 0 {
		t.Error("the unused code is live after the change")
	}
	if c, out := o.redeem(t, unused); c != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the code made before the change, redeemed after it: %d %v, want 400 invalid_grant", c, out)
	}
}

// mailed reads the Transport's messages until one has the purpose.
func (o *offboard) mailed(t *testing.T, purpose string) mail.Message {
	t.Helper()
	for range 8 {
		if m := o.mails.next(t); m.Purpose == purpose {
			return m
		}
	}
	t.Fatalf("no message of purpose %s", purpose)
	return mail.Message{}
}

// Go tests 5 (Lean L-a, L-d, end_sessions_ends_sessions): the action answers 200 and AT THE COMMIT every family of its cut is refused, with the
// module's collection unable to run (freeze): so only the cut stops them. Mutation: drop the cut from the verifier of a family (selAccess, selKey,
// grantStale) and its row of the table below reads live.
func TestAtTheCommitEveryFamilyOfItsCutIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		action string
		dead   []string // the bearers the action ends
	}{
		{"disable", []string{"login", "key", "consent", "client token"}},
		{"end_sessions", []string{"login", "consent", "client token"}},
		{"reset_factors", []string{"login", "key", "consent", "client token"}},
	} {
		t.Run(c.action, func(t *testing.T) {
			t.Parallel()
			o := newOffboard(t)
			h := o.hold(t)
			var secret []byte
			var codes []string
			if c.action == "reset_factors" {
				secret, codes = o.r.confirmed(t, o.annTok)
			}
			o.freeze(t)
			if code := o.act(t, o.bobTok, o.ann, c.action); code != acted(c.action) {
				t.Fatalf("%s: %d", c.action, code)
			}
			for name, tok := range h.bearers {
				if want := !slices.Contains(c.dead, name); o.works(t, tok) != want {
					t.Errorf("after %s the %s reads the notes: %v, want %v", c.action, name, !want, want)
				}
			}
			if n := o.r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+o.ann+`' AND deleted_at IS NULL AND kind = 'access'`); n == 0 {
				t.Error("the collection ran: the test proves only the garbage")
			}
			if c.action == "reset_factors" {
				if o.r.judge(t, o.ann, o.r.code(t, secret, 1), "") || o.r.judge(t, o.ann, "", codes[0]) {
					t.Error("the factor or a recovery code of before is accepted")
				}
			}
		})
	}
}

// Go test 6 (L-b): a disable then an enable, both 200, before the collection: the key and the consent (refused while disabled) work again; the
// logins, the consent's and the client's tokens, the refresh token of before do not, and the password logs in. Mutation: the cut dropped from selAccess.
func TestEnableRevivesNothingThatEnded(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	thaw := o.freezeCollect(t) // the trigger users_cut_tokens stays on: it, not the collection, revokes the tokens at the commit of a mark
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	for name, tok := range h.bearers {
		if o.works(t, tok) {
			t.Errorf("the %s reads the notes while ann is disabled", name)
		}
	}
	if c := o.act(t, o.bobTok, o.ann, "enable"); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	check := func(when string) {
		t.Helper()
		for name, tok := range h.bearers {
			if want := name == "key"; o.works(t, tok) != want {
				t.Errorf("%s: the %s reads the notes: %v, want %v", when, name, !want, want)
			}
		}
		if c, _ := o.r.refresh(t, h.refresh); c == 200 {
			t.Errorf("%s: the old refresh token refreshes", when)
		}
	}
	check("enable before the collection")
	thaw()
	o.collected(t)
	check("after the collection")
	if c, _ := o.r.login(t, "ann@example.com", annPassword); c != 200 {
		t.Errorf("the password does not log in after the enable: %d", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor_id = '`+o.ann+`' AND revoked_at IS NULL AND deleted_at IS NULL`); n != 1 {
		t.Errorf("%d consents live after the enable, want 1", n)
	}
}

// Go test 6: the factor, its recovery codes and the password survive a disable and an enable; only reset_factors removes a factor.
func TestTheFactorAndThePasswordSurviveDisableAndEnable(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	secret, _ := o.r.confirmed(t, o.annTok)
	for _, action := range []string{"disable", "enable"} {
		if c := o.act(t, o.bobTok, o.ann, action); c != 200 {
			t.Fatalf("%s: %d", action, c)
		}
	}
	o.collected(t)
	for _, q := range []string{`SELECT count(*) FROM mfa WHERE user_id = '` + o.ann + `' AND identity.factor_on(user_id)`, `SELECT count(*) FROM password WHERE user_id = '` + o.ann + `'`,
		`SELECT count(*) FROM users WHERE id = '` + o.ann + `' AND mfa_confirmed_at IS NOT NULL AND disabled_at IS NULL`} {
		if n := o.r.count(t, q); n != 1 {
			t.Errorf("%d rows, want 1: %s", n, q)
		}
	}
	if n := o.r.count(t, `SELECT count(*) FROM recovery WHERE user_id = '`+o.ann+`'`); n != 10 {
		t.Errorf("%d recovery codes, want 10", n)
	}
	o.r.sql(t, `UPDATE mfa SET last_step = 0`)
	if !o.r.judge(t, o.ann, o.r.code(t, secret, 0), "") {
		t.Error("the factor does not verify after the enable")
	}
}

// Lean L-d: a factor reset is a credential change: under the shipped rows of the module (the oauth_grant row module-ends-cut-grants: the
// administrator is no owner of the grant) its one transaction deletes the factor, the recovery codes, the keys and the grants, so at its 204 none is
// left, with the module's collection unable to run (freezeCollect); nothing of before authenticates, the person is told. The control is DELETE /mfa,
// the person's own removal, which keeps the keys. Mutation: cutRows dropped from resetFactor.
func TestFactorResetIsACredentialChange(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t) // before the factor: a login of a person with one needs the second step
	if _, codes := o.r.confirmed(t, o.annTok); len(codes) != 10 {
		t.Fatal("no recovery codes")
	}
	thaw := o.freezeCollect(t)
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	for _, q := range []string{`SELECT count(*) FROM mfa WHERE user_id = '` + o.ann + `'`, `SELECT count(*) FROM recovery WHERE user_id = '` + o.ann + `'`,
		`SELECT count(*) FROM users WHERE id = '` + o.ann + `' AND mfa_confirmed_at IS NOT NULL`, `SELECT count(*) FROM api_keys WHERE actor_id = '` + o.ann + `' AND deleted_at IS NULL`,
		`SELECT count(*) FROM oauth_grants WHERE actor_id = '` + o.ann + `' AND deleted_at IS NULL`} {
		if n := o.r.count(t, q); n != 0 {
			t.Errorf("%d rows at the 204 of the reset, want none: %s", n, q)
		}
	}
	thaw()
	for name, tok := range h.bearers {
		if o.works(t, tok) {
			t.Errorf("%s still reads the notes", name)
		}
	}
	if m := o.mailed(t, identity.PurposeFactorReset); m.To != "ann@example.com" {
		t.Errorf("the notice went to %q", m.To)
	}
	// the control: bob removes his own factor with a recovery code, and his key stays
	_, bobCodes := o.r.confirmed(t, o.bobTok)
	bobKey := s(o.r.mint(t, o.bobTok, `{"name":"k","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	o.r.call(t, "DELETE", "/auth/mfa", o.bobTok, `{"recovery_code":"`+bobCodes[0]+`"}`, 204, "")
	if !o.works(t, bobKey) {
		t.Error("the person's own removal of the factor ended their key")
	}
}

// Go test 8 (Lean factor_after_reset_lives): a reset, then an enrolment and its confirm before the collection: the new factor and its codes verify,
// the old codes and the old secret do not, and the collection keeps it (a dead row replaced, mfa_confirmed_at of the newer factor stays).
func TestAFactorAfterTheResetWorksAndTheCollectionKeepsIt(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	secret, codes := o.r.confirmed(t, o.annTok)
	thaw := o.freeze(t)
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	c, tk := o.r.login(t, "ann@example.com", annPassword) // the factor reads as none: the login is by the password alone
	if c != 200 {
		t.Fatalf("a login after the reset: %d %v", c, tk)
	}
	secret2, codes2 := o.r.confirmed(t, s(tk, "access_token"))
	if o.r.judge(t, o.ann, o.r.code(t, secret, 1), "") || o.r.judge(t, o.ann, "", codes[0]) {
		t.Error("the old secret or an old recovery code is accepted")
	}
	if !o.r.judge(t, o.ann, "", codes2[0]) {
		t.Error("a new recovery code is refused")
	}
	thaw()
	for range 2 { // the delivery, and again
		if err := o.r.m.Collect(o.r.app.Context(context.Background()), o.ann, "reset_factors"); err != nil {
			t.Fatal(err)
		}
	}
	o.r.sql(t, `UPDATE mfa SET last_step = 0`)
	if !o.r.judge(t, o.ann, o.r.code(t, secret2, 0), "") {
		t.Error("the collection removed the factor made after the reset")
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND mfa_confirmed_at IS NOT NULL`); n != 1 {
		t.Errorf("mfa_confirmed_at of the newer factor was cleared: %d", n)
	}
	if n := o.r.count(t, `SELECT count(*) FROM recovery WHERE user_id = '`+o.ann+`' AND used_at IS NULL`); n != 9 {
		t.Errorf("%d recovery codes left, want the 9 unspent of the new ones", n)
	}
}

// Go tests 5 and 12: end_sessions ends every token of the person (the logins, and the tokens of the consents), and nothing else: the keys and the
// consents stay, before and after the collection; the user is neither disabled nor stamped.
func TestEndSessionsKeepsKeysAndGrants(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
		t.Fatalf("end_sessions: %d", c)
	}
	o.collected(t)
	for _, name := range []string{"login", "consent", "client token"} {
		if o.works(t, h.bearers[name]) {
			t.Errorf("the %s still reads the notes", name)
		}
	}
	if !o.works(t, h.bearers["key"]) {
		t.Error("the key was ended")
	}
	if n := o.r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor_id = '`+o.ann+`' AND revoked_at IS NULL AND deleted_at IS NULL`); n != 1 {
		t.Errorf("%d consents live, want 1", n)
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND (disabled_at IS NOT NULL OR credentials_changed_at IS NOT NULL OR factors_reset_at IS NOT NULL)`); n != 0 {
		t.Error("end_sessions disabled or stamped the user")
	}
}

// Go test 7: the module's collection is idempotent and reads the marks now: run again, or an old event delivered after a new login, it writes nothing
// and the new session lives.
func TestTheCollectionIsIdempotentAndKeepsALaterLogin(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.hold(t)
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
		t.Fatalf("end_sessions: %d", c)
	}
	o.collected(t)
	c, tk := o.r.login(t, "ann@example.com", annPassword)
	if c != 200 {
		t.Fatalf("a login after end_sessions: %d %v", c, tk)
	}
	fresh := s(tk, "access_token")
	rows := func() int { return o.r.count(t, `SELECT count(*) FROM token WHERE deleted_at IS NULL`) }
	before := rows()
	for range 2 {
		if err := o.r.m.Collect(o.r.app.Context(context.Background()), o.ann, "end_sessions"); err != nil {
			t.Fatal(err)
		}
	}
	if !o.works(t, fresh) {
		t.Error("an old event ended the new session: it does not read the notes")
	}
	if o.r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+o.ann+`' AND deleted_at IS NULL`) == 0 {
		t.Error("an old event revoked the new session's rows")
	}
	if after := rows(); after != before {
		t.Errorf("a second collection changed the tokens: %d rows, was %d", after, before)
	}
}

// Go tests 1 and 2: the rows judge the login's age and its methods. Under auth_age lte 300 a disable with an hour-old login is 403 and with a
// fresh one 200; a row asking amr otp refuses reset_factors to a password-only login.
func TestAUserActionIsJudgedByTheAgeAndTheMethodsOfTheLogin(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.rows(t, `{"key":"admin-offboards","when":{"all":[{"field":"$request.action","in":["end_sessions","disable","enable"]},{"field":"$request.kind","eq":"person"},`+
		`{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"field":"$request.auth_age","lte":300},{"field":"$actor.id","eq":"`+o.bob+`"}]},"then":{"effect":"allow"}}`,
		`{"key":"admin-resets-factors","when":{"all":[{"field":"$request.action","eq":"reset_factors"},{"field":"$request.amr","has":"otp"},{"field":"$actor.id","eq":"`+o.bob+`"}]},"then":{"effect":"allow"}}`)
	o.r.sql(t, `UPDATE token SET auth_time = now() - interval '1 hour' WHERE actor_id = $1 AND kind = 'access'`, o.bob)
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 401 && c != 403 { // 401 is the step-up challenge of RFC 9470
		t.Errorf("disable with a login an hour old: %d, want 401 or 403", c)
	}
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 401 && c != 403 {
		t.Errorf("reset_factors with a password-only login: %d, want 401 or 403", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE disabled_at IS NOT NULL OR factors_reset_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users marked by a refused action", n)
	}
	_, tk := o.r.login(t, "bob@example.com", annPassword)
	if c := o.act(t, s(tk, "access_token"), o.ann, "disable"); c != 200 {
		t.Errorf("disable with a fresh login: %d, want 200", c)
	}
}

// Go tests 3 and 4: an agent's key with users:disable and a row on kind agent does the action; without the row 403; a key without the scope
// is 403 insufficient_scope; the person the rows do not name, and the closed default (no row at all), get 403 or 404 and change nothing.
func TestAnAgentDoesTheActionByAKeyAndARowAndAScope(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	mint := func(scopes string) string {
		return s(o.r.mint(t, o.bobTok, `{"name":"k","kind":"agent","scopes":[`+scopes+`],"audience":["`+resource+`"]}`, 201), "key")
	}
	agent, readOnly := mint(`"users:read","users:disable"`), mint(`"users:read"`)
	if c := o.act(t, agent, o.ann, "disable"); c != 403 && c != 404 {
		t.Errorf("an agent with the scope and no row on its kind: %d, want 403", c)
	}
	o.rows(t, `{"key":"agent-disables","when":{"all":[{"field":"$request.action","eq":"disable"},{"field":"$request.kind","eq":"agent"},{"field":"$actor.id","eq":"`+o.bob+`"}]},"then":{"effect":"allow"}}`)
	if c, out := o.actBody(t, readOnly, o.ann, "disable", `{}`); c != 403 || out["code"] != "insufficient_scope" {
		t.Errorf("a key without users:disable: %d %v, want 403 insufficient_scope", c, out)
	}
	if c := o.act(t, agent, o.ann, "disable"); c != 200 {
		t.Errorf("an agent with the scope and a row on its kind: %d, want 200", c)
	}
	o.rows(t) // the rows take the administrator away: the closed default
	for _, action := range []string{"end_sessions", "reset_factors", "disable", "enable"} {
		for who, tok := range map[string]string{"an agent the rows no longer name": agent, "bob under the closed default": o.bobTok} {
			if c := o.act(t, tok, o.bob, action); c != 403 && c != 404 { // the engine hides a record its rows do not let the caller read
				t.Errorf("%s makes %s: %d, want 403 or 404", who, action, c)
			}
		}
	}
	if c := o.act(t, "", o.bob, "disable"); c != 401 {
		t.Errorf("no token: %d, want 401", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.bob+`' AND (disabled_at IS NOT NULL OR sessions_valid_after IS NOT NULL OR factors_reset_at IS NOT NULL)`); n != 0 {
		t.Error("a refused action marked bob")
	}
}

// Go test 10: a mark is the instant of the commit and no body names one (past, null, future: 400, nothing done), the action takes none to say when, a
// mark ahead of the instant is not lowered, and a PATCH of a mark is 400.
func TestTheMarksAreTheCommitsAndOnlyRise(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	since := func(col string) float64 { // seconds from the mark to now(): a mark of this request is a few seconds old
		var d float64
		if err := o.r.pool.QueryRow(context.Background(), `SELECT extract(epoch FROM now() - `+col+`) FROM users WHERE id = $1`, o.ann).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, body := range []string{`{"sessions_valid_after":"2000-01-01T00:00:00Z","disabled_at":"2000-01-01T00:00:00Z"}`, `{"sessions_valid_after":null,"disabled_at":null}`,
		`{"sessions_valid_after":"2100-01-01T00:00:00Z","disabled_at":"2100-01-01T00:00:00Z"}`} { // a mark in the future would end every login until then
		if c, out := o.actBody(t, o.bobTok, o.ann, "disable", body); c != 400 {
			t.Fatalf("disable %s: %d %v, want 400", body, c, out)
		}
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE disabled_at IS NOT NULL OR sessions_valid_after IS NOT NULL`); n != 0 {
		t.Fatalf("a refused action marked %d users", n)
	}
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	for _, col := range []string{"sessions_valid_after", "disabled_at"} {
		if d := since(col); d < -60 || d > 60 { // the database's clock may differ from the app's by a few milliseconds
			t.Errorf("%s is %v s old, want the instant of the request", col, d)
		}
	}
	if c := o.act(t, o.bobTok, o.ann, "enable"); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	o.r.sql(t, `UPDATE users SET sessions_valid_after = now() + interval '1 hour' WHERE id = $1`, o.ann)
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
		t.Fatalf("end_sessions: %d", c)
	}
	if d := since("sessions_valid_after"); d > -3500 {
		t.Errorf("an older instant lowered the mark: %v s", d)
	}
	o.rows(t, allowAllRow)
	_, _, h := o.r.do(t, "GET", "/users/"+o.ann, o.bobTok, "")
	if c, out, _ := o.r.do(t, "PATCH", "/users/"+o.ann, o.bobTok, `{"factors_reset_at":"2000-01-01T00:00:00Z"}`, "If-Match", h.Get("ETag")); c != 400 {
		t.Errorf("a PATCH of a mark: %d %v, want 400", c, out)
	}
}

// Go test 11 (one clock): a login right after end_sessions works, every time. The marks and the rows of a login are on the instant of the request
// (z0.At): with one on the database's now() and the other on the app's, a clock apart by a few milliseconds puts the new login under the mark.
func TestALoginRightAfterEndSessionsWorks(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	for i := range 10 {
		if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
			t.Fatalf("end_sessions %d: %d", i, c)
		}
		c, tk := o.r.login(t, "ann@example.com", annPassword)
		if c != 200 {
			t.Fatalf("the login right after end_sessions %d: %d %v", i, c, tk)
		}
		if !o.works(t, s(tk, "access_token")) { // the token is born above the mark, not under it
			t.Fatalf("the token of the login right after end_sessions %d is dead", i)
		}
	}
}

// Go test 12: the event of the action carries the administrator, and the write that clears mfa_confirmed_at is the action's own (the administrator's).
func TestTheEventsCarryTheAdministrator(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.r.confirmed(t, o.annTok)
	o.freeze(t)
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'user' AND record_id = '`+o.ann+`' AND action = 'reset_factors' AND actor = '`+o.bob+`'`); n == 0 {
		t.Error("the event of reset_factors does not carry the administrator")
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND mfa_confirmed_at IS NULL AND updated_by = '`+o.bob+`'`); n != 1 {
		t.Error("the write that clears mfa_confirmed_at is not the administrator's")
	}
}

// Go test 1b (Lean L2, red-first): an enrolment begun before a factor reset and confirmed after it is no factor: the row of before is under factors_reset_at,
// whatever the code. The reset deletes the row in its own transaction, so the mark is raised here alone (by SQL, floored by the trigger users_marks above
// the row) and the row stays: the cut alone refuses it. Mutation: `created_at > cutF` dropped from the confirm (mfa.go).
func TestAnEnrolmentBegunBeforeTheResetIsNotAFactor(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.freeze(t)
	secret := o.r.enrol(t, o.annTok)
	o.r.sql(t, `UPDATE users SET factors_reset_at = now() WHERE id = $1`, o.ann)
	if n := o.r.count(t, `SELECT count(*) FROM mfa WHERE user_id = '`+o.ann+`'`); n != 1 {
		t.Fatalf("%d enrolments after the mark, want the one of before: the test would prove nothing", n)
	}
	c, tk := o.r.login(t, "ann@example.com", annPassword)
	if c != 200 {
		t.Fatalf("a login after the reset: %d %v", c, tk)
	}
	if c, out, _ := o.r.do(t, "POST", "/auth/mfa/totp/confirm", s(tk, "access_token"), `{"code":"`+o.r.code(t, secret, 0)+`"}`); c == 200 || out["recovery_codes"] != nil {
		t.Errorf("the enrolment of before the reset was confirmed: %d %v", c, out)
	}
	if o.r.judge(t, o.ann, o.r.code(t, secret, 1), "") {
		t.Error("the code of an enrolment begun before the reset verifies")
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND mfa_confirmed_at IS NOT NULL`); n != 0 {
		t.Error("mfa_confirmed_at is set by an enrolment of before the reset")
	}
}

// Go test 2 (Lean dead_presented_issues_nothing): what a mark cut presents issues nothing: a refresh token of before, a key minted from an access
// token of before, a code redeemed after (the control code, redeemed before, works) and the second step of a login begun before. The collection cannot
// run (freeze). Mutations: cutS dropped from rotateSQL, from selAccess, from redeemSQL, and from the read of the pending row (mfa_login.go).
func TestWhatTheMarkCutPresentsIssuesNothing(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	code := func() string { return o.openCode(t) }
	redeem := func(code string) (int, map[string]any) { return o.redeem(t, code) }
	before, after := code(), code()
	if c, out := redeem(before); c != 200 {
		t.Fatalf("the control code before the mark: %d %v", c, out)
	}
	secret, _ := o.r.confirmed(t, o.annTok)
	begin := func() string { // the first step of a login of a user with a factor: a pending row and its challenge
		status, out, _ := o.r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"`+annPassword+`"}`)
		if status != 401 || s(out, "challenge") == "" {
			t.Fatalf("the login of a user with a factor: %d %v", status, out)
		}
		return s(out, "challenge")
	}
	second := func(challenge string) (int, map[string]any) {
		o.r.sql(t, `DELETE FROM attempt`)
		o.r.sql(t, `UPDATE mfa SET last_step = 0`) // a code is used once: the same step serves the control and the test
		c, out, _ := o.r.do(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+challenge+`","code":"`+o.r.code(t, secret, 0)+`"}`)
		return c, out
	}
	if c, out := second(begin()); c != 200 || s(out, "access_token") == "" {
		t.Fatalf("the control second step before the mark: %d %v", c, out)
	}
	challenge := begin()
	keys := o.r.count(t, `SELECT count(*) FROM api_keys WHERE actor_id = '`+o.ann+`'`)
	o.freeze(t)
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
		t.Fatalf("end_sessions: %d", c)
	}
	if c, out := o.r.refresh(t, h.refresh); c == 200 || out["access_token"] != nil {
		t.Errorf("a refresh token of before the mark refreshes: %d %v", c, out)
	}
	if c, out, _ := o.r.do(t, "POST", "/api_keys", h.bearers["login"], `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`); c == 201 || c == 200 {
		t.Errorf("an access token of before the mark mints a key: %d %v", c, out)
	}
	if n := o.r.count(t, `SELECT count(*) FROM api_keys WHERE actor_id = '`+o.ann+`'`); n != keys {
		t.Errorf("%d keys of ann, was %d: a key was written", n, keys)
	}
	if c, out := redeem(after); c == 200 || out["access_token"] != nil {
		t.Errorf("a code of before the mark is redeemed: %d %v", c, out)
	}
	if c, out := second(challenge); c == 200 || out["access_token"] != nil {
		t.Errorf("the second step of a login begun before the mark issues: %d %v", c, out)
	}
}

// reset_factors clears mfa_confirmed_at in its own write, so no reader of the field (a row of session, the owner check) sees a factor the
// reset ended between the commit and the collection; the collection cannot run here (freeze). Mutation: the clear dropped from the Hook of User.
func TestAFactorResetClearsTheFactorMarkAtTheCommit(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.r.confirmed(t, o.annTok)
	o.freeze(t)
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND mfa_confirmed_at IS NOT NULL`); n != 1 {
		t.Fatal("the factor mark is not set before: the test would prove nothing")
	}
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND mfa_confirmed_at IS NULL AND factors_reset_at IS NOT NULL`); n != 1 {
		t.Error("at the commit of reset_factors mfa_confirmed_at is still set")
	}
}

// unreset says nothing of ann's factor reset was written: no mark, the factor and its ten codes, and her key and grant (when she holds them) live.
func (o *offboard) unreset(t *testing.T, keys, grants int) {
	t.Helper()
	for q, want := range map[string]int{
		`SELECT count(*) FROM users WHERE id = '` + o.ann + `' AND factors_reset_at IS NULL AND mfa_confirmed_at IS NOT NULL`: 1,
		`SELECT count(*) FROM recovery WHERE user_id = '` + o.ann + `'`:                                                       10,
		`SELECT count(*) FROM api_keys WHERE actor_id = '` + o.ann + `' AND deleted_at IS NULL`:                               keys,
		`SELECT count(*) FROM oauth_grants WHERE actor_id = '` + o.ann + `' AND deleted_at IS NULL`:                           grants,
	} {
		if n := o.r.count(t, q); n != want {
			t.Errorf("%d rows after a refused factor reset, want %d: %s", n, want, q)
		}
	}
}

// The override judges the administrator by the rows of the action, asked with z0.Allowed in the module's own Do (ModuleWrite.only_owner_asks):
// a login older than the row allows (auth_age lte 300) answers the 401 step-up of RFC 9470 that asks for a fresh login (max_age 0, the re-ask of the
// judge), as core's route did, and writes nothing; a fresh login resets (204). Mutation: the step-up dropped from the refusal of z0.Allowed (a 403).
func TestAStaleAdministratorsFactorResetIsAStepUp(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.rows(t, `{"key":"admin-resets","when":{"all":[{"field":"$request.action","eq":"reset_factors"},{"field":"$request.kind","eq":"person"},{"field":"$request.auth_age","lte":300},{"field":"$actor.id","eq":"`+o.bob+`"}]},"then":{"effect":"allow"}}`)
	o.r.confirmed(t, o.annTok)
	o.r.sql(t, `UPDATE token SET auth_time = now() - interval '1 hour' WHERE actor_id = $1 AND kind = 'access'`, o.bob)
	c, out, h := o.r.do(t, "POST", "/users/"+o.ann+"/reset_factors", o.bobTok, `{}`)
	if c != 401 || out["max_age"] != float64(0) || !strings.Contains(h.Get("WWW-Authenticate"), `max_age="0"`) {
		t.Errorf("a stale administrator's factor reset: %d %v %q, want the 401 step-up with max_age 0", c, out, h.Get("WWW-Authenticate"))
	}
	o.unreset(t, 0, 0)
	_, tk := o.r.login(t, "bob@example.com", annPassword)
	if c := o.act(t, s(tk, "access_token"), o.ann, "reset_factors"); c != 204 {
		t.Errorf("a fresh administrator's factor reset: %d, want 204", c)
	}
}

// G19 (ModuleWrite.only_owner_asks): the override's question judges the administrator's login as the request's verifier gave it. A row of the
// action that needs mfa refuses bob's password login (403, or the 401 of a step-up) and writes nothing; the same token, once its login carries
// mfa, resets (204).
// Law: ModuleWrite.only_owner_asks
func TestAnAdminRowThatNeedsMFAJudgesTheAdministratorsLogin(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.rows(t, `{"key":"admin-resets-mfa","when":{"all":[{"field":"$request.action","eq":"reset_factors"},{"field":"$request.amr","has":"mfa"},{"field":"$actor.id","eq":"`+o.bob+`"}]},"then":{"effect":"allow"}}`)
	o.r.confirmed(t, o.annTok)
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 401 && c != 403 {
		t.Errorf("an administrator whose login has no mfa: %d, want 401 or 403", c)
	}
	o.unreset(t, 0, 0)
	o.r.sql(t, `UPDATE token SET amr = 'pwd otp mfa' WHERE actor_id = $1 AND kind = 'access'`, o.bob)
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Errorf("an administrator whose login has mfa: %d, want 204", c)
	}
}

// The hole of shipping the handler's row alone: identity-resets-factors admits the module's write of reset_factors for whoever it acts for,
// so the override first asks the rows of the action as the caller. An agent key of bob that holds users:read and users:reset_factors (core's override
// lets it through to the handler), with no row naming an agent, is refused and writes nothing. Mutation: the Allowed of the action dropped from factorReset.
func TestAScopeHolderWithoutTheAdminRowCannotResetAFactor(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.r.confirmed(t, o.annTok)
	key := s(o.r.mint(t, o.bobTok, `{"name":"k","kind":"agent","scopes":["users:read","users:reset_factors"],"audience":["`+resource+`"]}`, 201), "key")
	if c, out := o.actBody(t, key, o.ann, "reset_factors", `{}`); c != 403 {
		t.Errorf("an agent with the scope and no row: %d %v, want 403", c, out)
	}
	o.unreset(t, 0, 0)
}

// Offboard.cut_all_or_nothing for the factor reset: a row of the app that refuses the module's delete of ann's grant fails the reset WHOLE: 403, no
// mark, the factor, its codes, the key and the grant as before, the key still authenticates, and the refusal is logged at error level (a setup fault).
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARefusedDeleteFailsTheWholeFactorReset(t *testing.T) {
	out := logInto(t)
	o := newOffboard(t)
	h := o.hold(t)
	o.r.confirmed(t, o.annTok)
	deny := `{"key":"no-module","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"actor_id","eq":"` + o.ann + `"}]},"then":{"effect":"deny"}}`
	setTable(t, o.r.srv.URL, "oauth_grant", rowsTable(grantInputs, deny, ownGrants, moduleEndsGrants, moduleEndsCutGrants))
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 403 {
		t.Errorf("a factor reset whose grant delete is refused: %d, want 403\n%s", c, out.String())
	}
	o.unreset(t, 1, 1)
	if !o.works(t, h.bearers["key"]) {
		t.Error("the key does not authenticate after a refused factor reset")
	}
	if got := out.String(); !strings.Contains(got, "oauth_grant") || !strings.Contains(got, "level=ERROR") {
		t.Errorf("the refused delete is not logged at error level with the resource:\n%s", got)
	}
}
