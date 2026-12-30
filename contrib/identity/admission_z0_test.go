// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

func (b *tab) requestAdmission(t *testing.T, id, aud, callback, scope string) answer {
	t.Helper()
	sum := sha256.Sum256([]byte(phoneVerifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {id}, "redirect_uri": {callback},
		"resource": {aud}, "scope": {scope}, "state": {"s"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	return b.open(t, "/authorize?"+q.Encode())
}

// Change one decision at a time for the same public client, issuer and browser.
// A covered HTTPS redirect is eligible for reuse. A loopback redirect asks again.
func TestClientAdmissionAtGrantAndSession(t *testing.T) {
	t.Parallel()
	p := newPagesRig(t, rigSpec{})
	narrow(t, p.srv.URL, grantsTable)
	const mail = "ann@example.com"
	p.user(t, mail)
	const mcp = resource + "/mcp"
	const loop = "http://127.0.0.1:8765/callback"
	id, _, err := identity.AddClient(t.Context(), p.pool, identity.ClientSpec{Name: "Shared", RedirectURIs: []string{phoneCB, loop}, Scopes: []string{"notes:read", "notes:list", "offline_access"}, Ceiling: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	b := p.signedIn(t, mail)
	ask := func(aud, callback, scope string) answer {
		return b.requestAdmission(t, id, aud, callback, scope+" offline_access")
	}
	code := func(a answer) string {
		t.Helper()
		got := codeAt(a, phoneCB)
		if got == "" {
			t.Fatalf("expected code, status %d, consent %t", a.code, strings.HasPrefix(a.to, "/consent?"))
		}
		return got
	}
	exchange := func(aud, grant, value string, want int) map[string]any {
		t.Helper()
		f := url.Values{"grant_type": {grant}, "client_id": {id}, "resource": {aud}}
		if grant == "authorization_code" {
			f.Set("code", value)
			f.Set("code_verifier", phoneVerifier)
			f.Set("redirect_uri", phoneCB)
		} else {
			f.Set("refresh_token", value)
		}
		status, body, _ := p.do(t, "POST", "/token", "", f.Encode())
		if status != want || (want == 200 && s(body, "access_token") == "") || (want == 400 && s(body, "error") != "invalid_grant") {
			t.Fatalf("%s status %d error %s", grant, status, s(body, "error"))
		}
		return body
	}
	live := func(tokens map[string]any, want bool) {
		t.Helper()
		_, err := p.m.Verify(t.Context(), s(tokens, "access_token"))
		if (err == nil) != want {
			t.Fatalf("access token live, want %t: %v", want, err)
		}
	}
	const read = "notes:read"
	_, first := b.consents(t, ask(mcp, phoneCB, read))
	initial := exchange(mcp, "authorization_code", code(first), 200)
	waiting := code(ask(mcp, phoneCB, read))
	// The grant can distinguish the two audiences. Refuse only a new MCP
	// consent or extension for this client. Leave withdrawal available.
	block := `{"key":"pause-consent","when":{"all":[{"field":"$request.action","in":["create","widen"]},{"field":"client_id","eq":"` + id + `"},{"field":"audience","eq":"` + mcp + `"}]},"then":{"effect":"deny"}}`
	setTable(t, p.srv.URL, "oauth_grant", rowsTable("", block, `{"key":"signed","when":{"field":"$actor.present","eq":true},"then":{"effect":"allow"}}`, moduleEndsGrants))
	_, added := b.consents(t, ask(mcp, phoneCB, "notes:list"))
	if added.code != 403 {
		t.Fatalf("widen %d", added.code)
	}
	_, again := b.consents(t, ask(mcp, loop, read))
	if again.code != 403 || codeAt(again, loop) != "" {
		t.Fatalf("loopback reconsent %d", again.code)
	}
	_, apiConsent := b.consents(t, ask(resource, phoneCB, read))
	api := exchange(resource, "authorization_code", code(apiConsent), 200)
	live(initial, true)
	separate := exchange(mcp, "authorization_code", waiting, 200)
	current := exchange(mcp, "refresh_token", s(initial, "refresh_token"), 200)
	next := code(ask(mcp, phoneCB, read))
	// A session issuance decision sees the client ID, across both audiences.
	p.setSession(t, `{"key":"pause-issue","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"client_id","ne":null},{"field":"client_id","eq":"`+id+`"}]},"then":{"effect":"deny"}}`, issueRow)
	for _, aud := range []string{mcp, resource} {
		if a := ask(aud, phoneCB, read); !strings.Contains(a.to, "error=access_denied") {
			t.Fatalf("authorize %d for %s", a.code, aud)
		}
	}
	// A different registration with the same display name and redirect still works.
	other, _, err := identity.AddClient(t.Context(), p.pool, identity.ClientSpec{Name: "Shared", RedirectURIs: []string{phoneCB}, Scopes: []string{read}, Ceiling: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	_, otherConsent := b.consents(t, b.requestAdmission(t, other, mcp, phoneCB, read))
	code(otherConsent)
	exchange(mcp, "authorization_code", next, 400)
	live(current, true)
	exchange(mcp, "refresh_token", s(current, "refresh_token"), 400)
	live(current, false)
	live(separate, true)
	live(api, true)
	exchange(resource, "refresh_token", s(api, "refresh_token"), 400)
	live(api, false)
	p.setSession(t, issueRow)
	var grant string
	if err := p.pool.QueryRow(t.Context(), "SELECT id::text FROM oauth_grants WHERE client_id=$1 AND audience=$2 AND deleted_at IS NULL", id, mcp).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	if a := b.form(t, "/account/revoke", url.Values{"id": {grant}}); a.code != 303 {
		t.Fatal(a.code)
	}
	live(separate, false)
	_, blocked := b.consents(t, ask(mcp, phoneCB, read))
	if blocked.code != 403 {
		t.Fatalf("new grant %d", blocked.code)
	}
	code(ask(resource, phoneCB, read))
}

// Registration and consent are independent. In this fixture a separate grant
// table already admits a signed-in person for an existing dynamic client.
func TestClosingRegistrationKeepsPriorClients(t *testing.T) {
	t.Parallel()
	r, p, _, _ := newPhone(t, "", identity.ShippedWith("oauth_client", visitorRow))
	r.m.SetRegistration(true, 100, 100)
	const mail = "prior@example.com"
	r.user(t, mail)
	const request = `{"redirect_uris":["` + phoneCB + `"],"client_name":"Phone","scope":"openid"}`
	reg := r.call(t, "POST", "/register", "", request, 201, "")
	id := s(reg, "client_id")
	b := p.tab()
	_, no := b.consents(t, b.signs(t, b.asks(t, id, phoneCB, "openid"), mail))
	if no.code != 403 {
		t.Fatal("default grant decision", no.code)
	}
	narrow(t, r.srv.URL, grantsTable)
	_, yes := b.consents(t, b.asks(t, id, phoneCB, "openid"))
	access := s(p.redeems(t, id, phoneCB, codeAt(yes, phoneCB)), "access_token")
	r.m.SetRegistration(false, 100, 100)
	r.call(t, "POST", "/register", "", request, 404, "")
	if _, err := r.m.Verify(t.Context(), access); err != nil {
		t.Fatal(err)
	}
	if a := b.asks(t, id, phoneCB, "openid"); codeAt(a, phoneCB) == "" {
		t.Fatalf("prior registration %d", a.code)
	}
}

const reviewClient = `{"name":"Review","redirect_uris":["http://127.0.0.1/callback"],"signup_mode":"closed","allowed_scopes":"notes:list offline_access"}`
const reviewBack = "http://127.0.0.1:8765/callback"

// Delegate creation alone to one person in this test. This is a direct sign-in
// of a non-owner, distinct from a program acting on the person's behalf.
func TestDelegatedRegistrationAndOwnerOnlyGuide(t *testing.T) {
	t.Parallel()
	r, _ := freshApp(t, true, nil)
	id, integrator := r.user(t, "dev@example.com")
	_, member := r.user(t, "staff@example.com")
	dev, staff := s(integrator, "access_token"), s(member, "access_token")
	r.call(t, "POST", "/oauth_clients", dev, reviewClient, 403, "")
	row := `{"key":"test-integrator","when":{"all":[{"field":"$actor.id","eq":"` + id + `"},{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"kind_ceiling","eq":"agent"},{"field":"trusted","eq":false},{"field":"pkce_required","eq":true}]},"then":{"effect":"allow"}}`
	narrow(t, r.srv.URL, identity.ShippedWith("oauth_client", row))
	r.call(t, "POST", "/oauth_clients", staff, reviewClient, 403, "")
	client := r.call(t, "POST", "/oauth_clients", dev, reviewClient, 201, "")
	path := "/oauth_clients/" + s(client, "id")
	_, _, h := r.do(t, "GET", path, "owner", "")
	for _, tc := range []struct {
		token string
		want  int
	}{{dev, 403}, {"owner", 200}} {
		if status, _, _ := r.do(t, "PATCH", path, tc.token, `{"name":"Changed"}`, "If-Match", h.Get("ETag")); status != tc.want {
			t.Fatalf("edit %d want %d", status, tc.want)
		}
	}
	b := (&pagesRig{tokRig: r}).tab()
	b.signs(t, b.requestAdmission(t, s(client, "client_id"), resource+"/mcp", reviewBack, "notes:list"), "staff@example.com")
	reviewUnlisted(t, b, s(client, "client_id"))
}

func reviewUnlisted(t *testing.T, b *tab, id string) {
	t.Helper()
	if page := b.open(t, "/account"); page.code != 200 || strings.Contains(page.body, "--oauth-client-id") {
		t.Fatal("unexpected assistant guide", page.code)
	}
	page, a := b.consents(t, b.requestAdmission(t, id, resource+"/mcp", reviewBack, "notes:list"))
	if !strings.Contains(page.body, `id="api_registered"`) || strings.Contains(page.body, "registered itself") || codeAt(a, reviewBack) == "" {
		t.Fatalf("warning or decision missing: %d", a.code)
	}
}

//testhygiene:serial t.Setenv selects the owners of successive deployments.
func TestClientAdmissionAfterHandover(t *testing.T) {
	t.Setenv("Z0_OWNER", annMail) //testhygiene:ok the initial deployment reads its owner only from Z0_OWNER
	r, mails := freshApp(t, true, nil)
	ch, code := r.ask(t, mails, annMail, "reset")
	if c, _ := r.prove(t, ch, annMail, "reset", code, pw); c != 200 {
		t.Fatal(c)
	}
	token := s(r.call(t, "POST", "/auth/login", "", `{"email":"`+annMail+`","password":"`+pw+`"}`, 200, ""), "access_token")
	id := s(r.call(t, "POST", "/oauth_clients", token, reviewClient, 201, ""), "client_id")
	const mail = "staff@example.com"
	r.user(t, mail)
	p := &pagesRig{tokRig: r}
	b := p.tab()
	b.signs(t, b.requestAdmission(t, id, resource+"/mcp", reviewBack, "notes:list"), mail)
	if !strings.Contains(b.open(t, "/account").body, "--oauth-client-id") {
		t.Fatal("missing original guide")
	}
	_, a := b.consents(t, b.requestAdmission(t, id, resource+"/mcp", reviewBack, "notes:list"))
	exchange := url.Values{"grant_type": {"authorization_code"}, "code": {codeAt(a, reviewBack)}, "client_id": {id}, "redirect_uri": {reviewBack}, "code_verifier": {phoneVerifier}, "resource": {resource + "/mcp"}}
	access := s(r.call(t, "POST", "/token", "", exchange.Encode(), 200, ""), "access_token")
	t.Setenv("Z0_OWNER", bobMail) //testhygiene:ok the next deployment reads its new owner only from Z0_OWNER
	next, _ := openApp(t, r.pool, true, nil)
	if _, err := next.m.Verify(t.Context(), access); err != nil {
		t.Fatal(err)
	}
	next.call(t, "POST", "/oauth_clients", token, reviewClient, 403, "")
	other := (&pagesRig{tokRig: next}).tab()
	other.signs(t, other.requestAdmission(t, id, resource+"/mcp", reviewBack, "notes:list"), mail)
	reviewUnlisted(t, other, id)
}
