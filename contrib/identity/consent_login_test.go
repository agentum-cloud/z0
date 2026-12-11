// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// Calvin 2026-12-10 (18.4a F2b): the write of a consent never carries the claims of the browser session, so the consent keeps what a row may need of
// the login in two fields only the handler writes, consent_amr (the methods of the session, sorted, separated by spaces) and consent_auth_time. A
// row reads them as $new.consent_amr and $new.consent_auth_time.

// A deny row on consent_amr: a session of the password alone is refused its consent, and one that took the second step is admitted, its record
// holding the methods it signed in with.
func TestARowReadsTheMethodsTheConsentWasGivenWith(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	secret := factorOf(t, m, pool, bob, true)
	c := newClient(t, pool, nil)
	a := grantBrowser(t, m, personWritesGrant, `{"key":"consent-needs-a-second-factor","when":{"all":[{"field":"$request.action","in":["create","widen"]},{"field":"$new.consent_amr","eq":"pwd"}]},"then":{"effect":"deny"}}`)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code != "" || w.Code != http.StatusForbidden {
		t.Errorf("the consent of a password session: a code %q, %d, want none and 403", code, w.Code)
	}
	if n := countWhere(t, pool, "oauth_grants", "actor = $1", ann); n != 0 {
		t.Errorf("a refused consent wrote %d grants", n)
	}
	b := newAgent(t, m)
	b.through = a.through
	id := reqID(b.do("GET", authz(c, chal), nil))
	if code := b.stepped(t, pool, b.login(id, "bob@example.com", goodPassword), secret); code == "" {
		t.Fatal("the consent of a session with the second step was refused")
	}
	if n := countWhere(t, pool, "oauth_grants", "actor = $1 AND consent_amr = 'mfa otp pwd' AND consent_auth_time IS NOT NULL", bob); n != 1 {
		t.Errorf("%d grants of the second-step session hold its methods", n)
	}
}

// A deny row on consent_auth_time: a login older than the row allows is refused its consent, a fresh one is admitted; a widen records the login of
// the widening, not of the create.
func TestARowReadsTheLoginTimeTheConsentWasGivenAt(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := grantBrowser(t, m, personWritesGrant, `{"key":"consent-needs-a-recent-login","when":{"all":[{"field":"$request.action","in":["create","widen"]},{"field":"$new.consent_auth_time","lt":{"now":"-10m"}}]},"then":{"effect":"deny"}}`)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	if p := a.do("GET", w.Header().Get("Location"), nil); p.Code != http.StatusOK {
		t.Fatalf("no consent page: %d %v", p.Code, p.Header())
	}
	exec(t, pool, `UPDATE identity.token SET auth_time = now() - interval '20 minutes' WHERE kind = 'browser' AND actor = $1::uuid`, ann) // the person sat on the page
	if w = a.do("POST", "/consent", a.consentForm(id, "approve")); w.Code != http.StatusForbidden || countWhere(t, pool, "oauth_grants", "actor = $1", ann) != 0 {
		t.Errorf("the consent of a login 20 minutes old: %d, want 403 and no grant", w.Code)
	}
	b := newAgent(t, m)
	b.through = a.through
	if code, w := b.code(c, "bob@example.com", chal); code == "" {
		t.Fatalf("the consent of a fresh login was refused: %d %s", w.Code, w.Body)
	}
	var first time.Time
	if err := pool.QueryRow(context.Background(), `SELECT consent_auth_time FROM oauth_grants WHERE actor = $1`, bob).Scan(&first); err != nil || time.Since(first) > time.Minute {
		t.Fatalf("the login time of the create: %v %v", first, err)
	}
	exec(t, pool, `UPDATE identity.token SET auth_time = now() - interval '5 minutes' WHERE kind = 'browser' AND actor = $1::uuid`, bob)
	if code, w := b.code(c, "bob@example.com", chal, "scope", "notes:read notes:write"); code == "" {
		t.Fatalf("the widen was refused: %d %s", w.Code, w.Body)
	}
	if n := countWhere(t, pool, "oauth_grants", "actor = $1 AND scopes = 'notes:read notes:write' AND consent_auth_time < $2", bob, first.Add(-4*time.Minute)); n != 1 {
		t.Errorf("%d widened grants record the login of the widen", n)
	}
}

// Under the shipped rows (testdata/tables.json) a person ends their own consent in the browser: POST /account/revoke is the handler's delete for the
// person, with no the direct row, admitted by own-grants-end-by-identity. The API's DELETE /oauth_grants and /apps are in TestShippedRowsGateTheGrantDelete.
func TestTheShippedRowsLetAPersonEndTheirConsentInTheirBrowser(t *testing.T) {
	t.Parallel()
	tables, err := os.ReadFile("testdata/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	m, pool, _ := pm(t)
	m.consent = allowedConsent{}
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	servedWith(m, z0.WithDecisionTables(nil, "notes:read", "notes:write", "identity:keys"), z0.WithSeed(tables)) // the app of the agent, the first over this database
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("no consent under the shipped rows: %d %s", w.Code, w.Body)
	}
	var gid string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE actor = $1`, ann).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	a.do("GET", "/account", nil)
	if w := a.do("POST", "/account/revoke", url.Values{"id": {gid}, "csrf": {a.cookies[cookieCSRF]}}); w.Code != http.StatusSeeOther || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NOT NULL", gid) != 1 {
		t.Errorf("POST /account/revoke under the shipped rows: %d, the grant is not ended", w.Code)
	}
}
