// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// The Go-musts of z0-laws IdentityPredicates (story 18.8 P2) that need an app: a stored setting, the provider's pages, the invitation.

// Go-must 3 (review L7): the idle limit of a browser session is the setting identity.browser.idle_ttl as each check reads it, changed by an
// administrator at run time: lowered below a session's idle time, the pages refuse the session and the account page lists it no more, with no write of
// the session in between; raised again, both take it back.
// Law: IdentityPredicates.idle_witness
// Law: IdentityPredicates.idle_raise_revives
func TestTheIdleSettingDecidesEveryCheck(t *testing.T) {
	t.Parallel()
	r := newStoredRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, newKEK())
	uid, _ := r.user(t, "ann@example.com")
	ctx := r.app.Context(context.Background())
	viewer, _, err := r.m.BrowserFor(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	idle, fam, err := r.m.BrowserFor(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	page := func(cookie string) (int, string) {
		c, out, _ := r.do(t, "GET", "/account", "", "", "Cookie", "__Host-z0_session="+cookie)
		return c, s(out, "_raw")
	}
	probe := func() (taken, listed bool) { // the idle session last used an hour ago: listed on the viewer's page, then taken by a page of its own
		r.sql(t, `UPDATE identity.token SET used_at = now() - interval '1 hour' WHERE family = $1`, fam)
		c, body := page(viewer)
		if c != 200 {
			t.Fatalf("the viewer's account page: %d %s", c, body)
		}
		listed = strings.Contains(body, `value="`+fam+`"`)
		c, _ = page(idle)
		return c == 200, listed
	}
	if taken, listed := probe(); !taken || !listed {
		t.Fatalf("a session used an hour ago under the default limit of 2 hours: taken %v, listed %v", taken, listed)
	}
	r.set(t, "identity.browser.idle_ttl", "1800000") // 30 minutes
	until(t, "the lowered limit refuses the session and drops it from the page", func() bool { taken, listed := probe(); return !taken && !listed })
	r.set(t, "identity.browser.idle_ttl", "7200000")
	until(t, "the raised limit takes the session back", func() bool { taken, listed := probe(); return taken && listed })
}

// Notes (b) of the review: a second factor is enrolled only on a verified address. A person whose address is not verified (logged in by
// AllowUnverifiedLogin) is refused enrol_factor with 403 verified_email_required and nothing is written; once verified, the same call enrols.
func TestEnrolFactorNeedsAVerifiedAddress(t *testing.T) {
	t.Parallel()
	r, id, tok := mfaUser(t, "ann@example.com")
	r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, id)
	before := r.factorState(t)
	if out := r.call(t, "POST", poPath(id, "enrol_factor"), tok, `{}`, 403, "verified_email_required"); out["secret"] != nil || out["uri"] != nil || r.factorState(t) != before {
		t.Errorf("an unverified address enrolled: %v", out)
	}
	r.sql(t, `UPDATE users SET email_verified_at = now() WHERE id = $1`, id)
	secretOf(t, r.call(t, "POST", poPath(id, "enrol_factor"), tok, `{}`, 201, ""))
}

// Notes (b): the login of a person whose address is not verified, whom the rows of session let in only with a second factor, is 403
// verified_email_required and writes no enrolment challenge; once the address is verified, the same login is the forced enrolment.
func TestAForcedEnrolmentOfAnUnverifiedAddressIsRefused(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := &mfaRig{tokRig: newCfgRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, mails.send, newKEK()), mails: mails, email: "ann@example.com", pw: enrolPW}
	id, _ := r.user(t, r.email)
	<-mails // the mail of the signup
	r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, id)
	r.setSession(t, needsMFARow, issueRow)
	r.call(t, "POST", "/auth/login", "", `{"email":"`+r.email+`","password":"`+enrolPW+`"}`, 403, "verified_email_required")
	if n := r.count(t, enrolsSQL); n != 0 {
		t.Errorf("%d enrolment challenges for an unverified address", n)
	}
	r.sql(t, `UPDATE users SET email_verified_at = now() WHERE id = $1`, id)
	r.forced(t, enrolPW)
}

// Notes (c) of the review: an invitation accepted for an address a user already has is a proof of it. It ends the factor and the recovery codes of a
// user whose address was not verified (whoever set them never proved it), and keeps those of a verified user.
// Law: IdentityPredicates.proofNew_clears_holds
func TestAnInvitationKeepsOnlyAVerifiedUsersFactor(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	verified, _ := r.user(t, "ver@example.com")
	if c, _, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"unv@example.com","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c)
	}
	var unverified string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email_key = 'unv@example.com'`).Scan(&unverified); err != nil {
		t.Fatal(err)
	}
	factor := func(uid string) int { // whether the factor is on, its row and its unused codes
		return r.count(t, `SELECT count(*) FROM users WHERE id = '`+uid+`' AND identity.factor_on(id) AND mfa_confirmed_at IS NOT NULL`) +
			r.count(t, `SELECT count(*) FROM identity.mfa WHERE user_id = '`+uid+`'`) + r.count(t, `SELECT count(*) FROM identity.recovery WHERE user_id = '`+uid+`' AND used_at IS NULL`)
	}
	for _, uid := range []string{verified, unverified} {
		r.sql(t, `INSERT INTO identity.mfa (user_id, sealed) VALUES ($1, 'sealed')`, uid)
		r.sql(t, `UPDATE users SET mfa_confirmed_at = now() WHERE id = $1`, uid)
		r.sql(t, `INSERT INTO identity.recovery (user_id, digest) VALUES ($1, sha256('a code'::bytea))`, uid)
		if n := factor(uid); n != 3 {
			t.Fatalf("the factor of %s before the accept: %d", uid, n)
		}
	}
	for _, e := range []string{"ver@example.com", "unv@example.com"} {
		_, tok := r.invite(t, e)
		if c, out, _ := r.accept(tok); c != 204 {
			t.Fatalf("accept %s: %d %v", e, c, out)
		}
	}
	if n := factor(verified); n != 3 {
		t.Errorf("a verified user's factor after an accepted invitation: %d of 3 left", n)
	}
	if n := factor(unverified); n != 0 {
		t.Errorf("an unverified user's factor after an accepted invitation: %d of 3 left", n)
	}
}
