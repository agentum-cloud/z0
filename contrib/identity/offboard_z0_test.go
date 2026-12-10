// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The four actions of an administrator on a user (z0-laws Offboard.lean, docs/identity.md "When someone leaves"): end_sessions,
// factor_reset, disable and enable, made by the route POST {Prefix}/users/{id}/{action} as the module for the administrator, judged by the rows
// of the table of user. The people: ann leaves, bob is the administrator the rows name (no row tests $actor.direct: the module's Do carries no login).

const annPassword = "correct horse battery"

// offboardRow lets the person admin do the four actions on every user.
func offboardRow(admin string) string {
	return `{"key":"admin-offboards","when":{"all":[{"field":"$request.action","in":["end_sessions","factor_reset","disable","enable"]},` +
		`{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"` + admin + `"}]},"then":{"effect":"allow"}}`
}

type offboard struct {
	*leaving
	mails inbox
}

// newOffboard is a provider's app with ann, bob (the administrator, named by a row of the table of user) and a Sender.
func newOffboard(t *testing.T, extra ...z0.Option) *offboard {
	t.Helper()
	mails := make(inbox, 32)
	l := newLeavingMail(t, mails.send, append(ownSeed(noteTable, tableOf("oauth_grant", "", ownGrants, moduleEndsGrants)), extra...))
	setTable(t, l.r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, offboardRow(l.bob)))
	return &offboard{l, mails}
}

// act is POST {Prefix}/users/{id}/{action} with token.
func (o *offboard) act(t *testing.T, token, id, action string) int {
	t.Helper()
	c, _, _ := o.r.do(t, "POST", "/auth/users/"+id+"/"+action, token, "")
	return c
}

// works says the bearer still opens the notes (a login, a key, a token of a grant and a token issued to a client all read them).
func (o *offboard) works(t *testing.T, token string) bool {
	t.Helper()
	c, _, _ := o.r.do(t, "GET", "/notes", token, "")
	return c == http.StatusOK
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
	key := s(o.r.mint(t, o.annTok, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")
	for _, kind := range []string{"browser", "mfa", "code"} {
		o.r.insertToken(t, o.ann, kind, "", "pwd")
	}
	o.r.exec(t, `INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, expires_at)
		VALUES (sha256(gen_random_uuid()::text::bytea), sha256(gen_random_uuid()::text::bytea), '`+o.ann+`', 'ann@example.com', 'reset', now() + interval '1 hour')`)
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

// ended checks that nothing of h authenticates or is left to use: every bearer 401, the refresh token refused, the password login of a disabled
// user refused when login says so, no live token, open code or consent of ann.
func (o *offboard) ended(t *testing.T, h held, login bool) {
	t.Helper()
	for name, tok := range h.bearers {
		if o.works(t, tok) {
			t.Errorf("%s still reads the notes", name)
		}
	}
	if c, _ := o.r.refresh(t, h.refresh); c == 200 {
		t.Error("the refresh token still refreshes")
	}
	if login {
		if c, _ := o.r.login(t, "ann@example.com", annPassword); c == 200 {
			t.Error("ann logs in")
		}
	}
	for what, q := range map[string]string{
		"live tokens (a login, a browser session, a half-done login, a code, a consent's, a client's)": `SELECT count(*) FROM identity.token WHERE actor = '` + o.ann + `' AND revoked_at IS NULL`,
		"open codes":    `SELECT count(*) FROM identity.otp WHERE user_id = '` + o.ann + `' AND used_at IS NULL`,
		"live consents": `SELECT count(*) FROM oauth_grants WHERE actor = '` + o.ann + `' AND revoked_at IS NULL AND deleted_at IS NULL`,
		"live keys":     `SELECT count(*) FROM api_keys WHERE actor = '` + o.ann + `' AND deleted_at IS NULL`,
	} {
		if n := o.r.count(t, q); n != 0 {
			t.Errorf("%d %s left", n, what)
		}
	}
}

// mailed reads the Sender's messages until one has the purpose.
func (o *offboard) mailed(t *testing.T, purpose string) identity.Message {
	t.Helper()
	for range 8 {
		if m := o.mails.next(t); m.Purpose == purpose {
			return m
		}
	}
	t.Fatalf("no message of purpose %s", purpose)
	return identity.Message{}
}

// L-a: after a disable commits, no token, browser session, pending step, code, key or consent of the user authenticates; the rows are revoked, deleted or
// stamped, and the password and the factors stay.
func TestDisableEndsEveryCredential(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 204 {
		t.Fatalf("disable: %d", c)
	}
	o.ended(t, h, true)
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND disabled_at IS NOT NULL AND credentials_changed_at IS NOT NULL`); n != 1 {
		t.Errorf("the user is not disabled and stamped: %d", n)
	}
	if n := o.r.count(t, `SELECT count(*) FROM identity.password WHERE user_id = '`+o.ann+`'`); n != 1 {
		t.Errorf("the password did not stay: %d", n)
	}
}

// L-b: an enable makes live no row that existed before the disable. The rows refuse the module's deletes after the commit (a deny on ann's keys and
// consents), so only the stamp stops the old key and consent; the old refresh token stays revoked; the password logs in.
func TestEnableRevivesNothing(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	deny := func(id string) string {
		return `{"key":"no-module","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"actor","eq":"` + id + `"}]},"then":{"effect":"deny"}}`
	}
	setTable(t, o.r.srv.URL, "api_key", rowsTable("", deny(o.ann), ownKeyReads, moduleEndsKeys))
	setTable(t, o.r.srv.URL, "oauth_grant", rowsTable("", deny(o.ann), ownGrants, moduleEndsGrants))
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 204 {
		t.Fatalf("disable: %d", c)
	}
	if c := o.act(t, o.bobTok, o.ann, "enable"); c != 204 {
		t.Fatalf("enable: %d", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM api_keys WHERE actor = '`+o.ann+`' AND deleted_at IS NULL`); n != 1 {
		t.Fatalf("the key was deleted although the rows refuse it: %d, so the test does not prove the stamp", n)
	}
	for name, tok := range h.bearers {
		if o.works(t, tok) {
			t.Errorf("%s reads the notes after the enable", name)
		}
	}
	if c, _ := o.r.refresh(t, h.refresh); c == 200 {
		t.Error("the old refresh token refreshes after the enable")
	}
	if c, _ := o.r.login(t, "ann@example.com", annPassword); c != 200 {
		t.Errorf("the password does not log in after the enable: %d", c)
	}
}

// L-d: a factor reset is a credential change: the factor and the recovery codes are gone, nothing of before authenticates, the person is told. The
// control is DELETE /mfa, the person's own removal, which keeps the keys (the precedent of a password change).
func TestFactorResetIsACredentialChange(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t) // before the factor: a login of a person with one needs the second step
	if _, codes := o.r.confirmed(t, o.annTok); len(codes) != 10 {
		t.Fatal("no recovery codes")
	}
	if c := o.act(t, o.bobTok, o.ann, "factor_reset"); c != 204 {
		t.Fatalf("factor_reset: %d", c)
	}
	o.ended(t, h, false)
	if m := o.mailed(t, identity.PurposeFactorReset); m.To != "ann@example.com" {
		t.Errorf("the notice went to %q", m.To)
	}
	for _, q := range []string{`SELECT count(*) FROM identity.mfa WHERE user_id = '` + o.ann + `'`, `SELECT count(*) FROM identity.recovery WHERE user_id = '` + o.ann + `'`,
		`SELECT count(*) FROM users WHERE id = '` + o.ann + `' AND mfa_confirmed_at IS NOT NULL`} {
		if n := o.r.count(t, q); n != 0 {
			t.Errorf("%d rows of the factor left: %s", n, q)
		}
	}
	// the control: bob removes his own factor with a recovery code, and his key stays
	_, bobCodes := o.r.confirmed(t, o.bobTok)
	bobKey := s(o.r.mint(t, o.bobTok, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")
	o.r.call(t, "DELETE", "/auth/mfa", o.bobTok, `{"recovery_code":"`+bobCodes[0]+`"}`, 204, "")
	if !o.works(t, bobKey) {
		t.Error("the person's own removal of the factor ended their key")
	}
}

// end_sessions ends every token of the person (the logins, and the tokens of the consents), and nothing else: the keys and the consents stay.
func TestEndSessionsKeepsKeysAndGrants(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 204 {
		t.Fatalf("end_sessions: %d", c)
	}
	for _, name := range []string{"login", "consent", "client token"} {
		if o.works(t, h.bearers[name]) {
			t.Errorf("the %s still reads the notes", name)
		}
	}
	if !o.works(t, h.bearers["key"]) {
		t.Error("the key was ended")
	}
	if n := o.r.count(t, `SELECT count(*) FROM oauth_grants WHERE actor = '`+o.ann+`' AND revoked_at IS NULL AND deleted_at IS NULL`); n != 1 {
		t.Errorf("%d consents live, want 1", n)
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE id = '`+o.ann+`' AND (disabled_at IS NOT NULL OR credentials_changed_at IS NOT NULL)`); n != 0 {
		t.Error("end_sessions disabled or stamped the user")
	}
}

// The rows judge: a person they do not name, an agent's key and the closed default (no row at all) get 403 for every action and change nothing.
func TestAUserActionIsJudgedByRows(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	h := o.hold(t)
	key := h.bearers["key"]
	for _, action := range []string{"end_sessions", "factor_reset", "disable", "enable"} {
		for who, tok := range map[string]string{"a person the rows do not name": o.annTok, "a key": key} {
			if c := o.act(t, tok, o.bob, action); c != 403 && c != 404 { // the engine hides a record its rows do not let the caller read
				t.Errorf("%s makes %s: %d, want 403 or 404", who, action, c)
			}
		}
	}
	if c := o.act(t, "", o.bob, "disable"); c != 401 {
		t.Errorf("no token: %d, want 401", c)
	}
	setTable(t, o.r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser)) // the rows take the administrator away: the closed default
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 403 && c != 404 {
		t.Errorf("an app with no row for the four actions: %d, want 403 or 404", c)
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE disabled_at IS NOT NULL OR credentials_changed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users changed by refused actions", n)
	}
	if !o.works(t, h.bearers["login"]) {
		t.Error("a refused action ended ann's login")
	}
}

// An administrator's unknown id is a 404, a malformed one too; the generic route of core is closed to the four actions whatever the rows say.
func TestOnlyTheRouteDoesTheActions(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	if c := o.act(t, o.bobTok, "00000000-0000-4000-8000-0000000000ff", "disable"); c != 404 {
		t.Errorf("an unknown user: %d, want 404", c)
	}
	if c := o.act(t, o.bobTok, "not-an-id", "disable"); c != 404 {
		t.Errorf("a malformed id: %d, want 404", c)
	}
	setTable(t, o.r.srv.URL, "user", rowsTable("", allowAllRow))
	for _, action := range []string{"disable", "enable", "end_sessions", "factor_reset"} {
		_, _, h := o.r.do(t, "GET", "/users/"+o.ann, o.bobTok, "")
		if c, out, _ := o.r.do(t, "POST", "/users/"+o.ann+"/"+action, o.bobTok, `{}`, "If-Match", h.Get("ETag")); c != 403 {
			t.Errorf("POST /users/{id}/%s of core under rows that allow everything: %d %v, want 403", action, c, out)
		}
	}
	if n := o.r.count(t, `SELECT count(*) FROM users WHERE disabled_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users disabled through core", n)
	}
}
