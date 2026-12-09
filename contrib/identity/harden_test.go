// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// Requests that name no client and end nothing share one bucket per address at /token and /revoke (identity.token.address_rate); one that
// refreshes or revokes is never refused, and a client's request is not in the bucket.
func TestRequestsWithNoClientShareOneBucketPerAddress_Spec_RFC7009_5(t *testing.T) {
	t.Parallel()
	m, _, a, _, _ := twoClients(t)
	m.thrSet.addressRate.Default = 10 // the least
	signed(t, m, "bob@example.com", goodPassword, true)
	bob := login(t, m, "bob@example.com")
	junk := url.Values{"token": {"junk"}}
	refresh := func(token string) (int, string) {
		w := newAgent(t, m).do("POST", "/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}})
		return w.Code, w.Header().Get("Retry-After")
	}
	const addr = "192.0.2.1:1234" // the address of agent.do and revokeAt
	bad := prefixRefresh + strings.Repeat("A", 43)
	for i, got := range []int{revokeAt(m, junk).Code, first(refresh(bad)), first(refresh("junk"))} {
		if got != []int{200, 400, 400}[i] {
			t.Fatalf("attempt %d: %d", i, got)
		}
	}
	for i := 3; i < 10; i++ {
		if w := revokeAt(m, junk); w.Code != 200 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := revokeAt(m, junk); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("the eleventh at /revoke: %d %v", w.Code, w.Header())
	}
	if code, retry := refresh(bad); code != 429 || retry == "" {
		t.Errorf("the twelfth at /token: %d %q", code, retry)
	}
	if w := revokeFrom(m, "198.51.100.7:4000", junk); w.Code != 200 {
		t.Errorf("another address: %d", w.Code)
	}
	if w := revokeFrom(m, addr, url.Values{"token": {"junk"}, "client_id": {a.id}}); w.Code != 200 {
		t.Errorf("a client from the full address: %d", w.Code)
	}
	w := newAgent(t, m).do("POST", "/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(bob["refresh_token"])}})
	if w.Code != 200 {
		t.Fatalf("a live refresh from the full address: %d %s", w.Code, w.Body)
	}
	other := login(t, m, "bob@example.com")
	if w := revokeAt(m, url.Values{"token": {s2(other["access_token"])}}); w.Code != 200 || live(t, m, s2(other["access_token"])) {
		t.Errorf("a logout from the full address: %d", w.Code)
	}
}

func first[A, B any](a A, _ B) A { return a }

// The scheme and the host of a resource compare without case (RFC 3986 6.2.2.1); the path keeps its case.
func TestAResourceComparesSchemeAndHostWithoutCase_Spec_RFC3986_6_2_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read offline_access", "resource", "HTTPS://API.Example.COM/mcp")
	p, err := m.Verify(context.Background(), s2(out["access_token"]))
	if err != nil || !slices.Equal(p.Audience, []string{apiRes + "/mcp"}) {
		t.Fatalf("the audience of an upper-case resource: %v %v", p.Audience, err)
	}
	st, again, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}, "resource": {"https://API.EXAMPLE.com/mcp"}})
	if st != 200 {
		t.Errorf("a refresh naming it in another case: %d %v", st, again)
	}
	st, again, _ = newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(again["refresh_token"])}, "client_id": {c.id}, "resource": {apiRes + "/MCP"}})
	if st != 400 || s2(again["error"]) != "invalid_target" {
		t.Errorf("the path in another case: %d %v", st, again)
	}

	// a resource server the operator wrote in another case, by add and by set
	ctx := context.Background()
	id, _, err := AddClient(ctx, pool, ClientSpec{Name: "rs", RedirectURIs: []string{cb}, Method: authBasic, Resource: "HTTPS://RS.Example.com/Api"})
	if err != nil {
		t.Fatal(err)
	}
	stored := func() (v string) {
		if err := pool.QueryRow(ctx, `SELECT resource FROM oauth_clients WHERE client_id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := stored(); got != "https://rs.example.com/Api" {
		t.Errorf("stored at add: %s", got)
	}
	set := "https://RS2.example.com/Api"
	if err := SetClient(ctx, pool, id, ClientChange{Resource: &set}); err != nil || stored() != "https://rs2.example.com/Api" || set != "https://RS2.example.com/Api" {
		t.Errorf("stored at set: %s %v; the caller's string %s", stored(), err, set)
	}
	if ok, err := m.issuable(ctx, pool, normalResource("https://rs2.EXAMPLE.com/Api")); !ok || err != nil {
		t.Errorf("issuable: %v %v", ok, err)
	}
	for in, want := range map[string]string{"HTTPS://A.B:8443/P?Q=R": "https://a.b:8443/P?Q=R", "https://A.B": "https://a.b", "https://K.example": "https://K.example", "URN:X": "URN:X"} {
		if got := normalResource(in); got != want {
			t.Errorf("normalResource(%q) = %q, want %q", in, got, want)
		}
	}
}

// Config.Resource written with an upper-case host is the same server.
func TestTheConfiguredResourceIsNormalised(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), func(c *Config) { c.Resource = "https://API.Example.com" })
	if m.cfg.Resource != apiRes {
		t.Errorf("resource %s", m.cfg.Resource)
	}
}

// Ending another session from the account page needs a sign-in of the last 10 minutes (ASVS V7.5.2); signing out of this browser does not.
func TestEndingAnotherSessionFromThePageNeedsAFreshLogin_Spec_ASVS_7_5_2(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	m.consent = &recording{asker: m.consent.(*asker), say: true}
	ag := signedIn(t, m, a, "ann@example.com")
	browser, ann := browserFamily(t, pool)
	other, err := m.loginPair(context.Background(), ann, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	var otherFam string
	if err := pool.QueryRow(context.Background(), `SELECT family::text FROM identity.token WHERE digest = $1`, digestOf(other.access)).Scan(&otherFam); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE identity.token SET auth_time = now() - interval '11 minutes' WHERE kind = 'browser'`)
	end := func(fam string) int {
		ag.cookies[cookieCSRF] = strings.Repeat("c", bodyLen+8)
		return ag.do("POST", "/account/end", url.Values{"id": {fam}, "csrf": {ag.cookies[cookieCSRF]}}).Code
	}
	alive := func(fam string) bool {
		return countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", fam) > 0
	}
	if code := end(otherFam); code != 403 || !alive(otherFam) {
		t.Fatalf("a stale session ends another: %d, alive %v", code, alive(otherFam))
	}
	if code := end("00000000-0000-4000-8000-000000000000"); code != 403 {
		t.Errorf("a stale session and an unknown id: %d", code)
	}
	if code := end(browser); code != 200 || alive(browser) {
		t.Errorf("a stale sign-out of this browser: %d, alive %v", code, alive(browser))
	}
}

// A new password has at least 8 characters (not bytes, ASVS V6.2.1) and is none of the 3000 most common ones (V6.2.4); a stored one is not
// judged again at login.
func TestANewPasswordIsCountedInCharactersAndIsNotACommonOne_Spec_ASVS_6_2(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, func(c *Config) { c.SignupOpen = true })
	for _, p := range []string{"éééé", "ééééééé", "password1", "PassWord1", "123456789", strings.Repeat("x", maxPassword+1)} {
		if code, body, _ := post(m, "/auth/signup", "192.0.2.9:1", cr("new@example.com", p)); code != 400 {
			t.Errorf("signup with %.20q: %d %s", p, code, body)
		}
		if _, err := AddUser(context.Background(), pool, "add@example.com", p); !errors.Is(err, ErrInvalidPassword) {
			t.Errorf("user add with %.20q: %v", p, err)
		}
		reset := map[string]any{"purpose": PurposeReset, "challenge": strings.Repeat("a", 43), "code": "00000000", "email": "new@example.com", "password": p}
		if code, body, _ := post(m, "/auth/otp/verify", "192.0.2.10:1", reset); code != 400 || !strings.Contains(body, "invalid_record") {
			t.Errorf("reset with %.20q: %d %s", p, code, body)
		}
	}
	if _, err := AddUser(context.Background(), pool, "add@example.com", "éééééééé"); err != nil {
		t.Errorf("8 characters: %v", err)
	}
	// a password stored before the rules still signs in
	id := signed(t, m, "old@example.com", goodPassword, true)
	old, err := m.hash.make(context.Background(), "password1")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE identity.password SET hash = $1 WHERE user_id = $2::uuid`, old, id)
	if code, body, _ := post(m, "/auth/login", "192.0.2.11:1", cr("old@example.com", "password1")); code != 200 {
		t.Errorf("login with a stored common password: %d %s", code, body)
	}
}

// No more than 100 consecutive failures can be allowed (NIST SP 800-63B 5.2.2).
func TestTheLockoutCapCannotPass100_Spec_NIST_800_63B_5_2_2(t *testing.T) {
	t.Parallel()
	if got := newThrottleSettings().maxFailures.Max; got != 100 {
		t.Errorf("identity.mfa.max_failures accepts up to %d", got)
	}
}

func TestTheCommonPasswordList(t *testing.T) {
	t.Parallel()
	list := strings.Split(strings.TrimSuffix(commonPasswords, "\n"), "\n")
	if len(list) != 3000 {
		t.Fatalf("%d entries", len(list))
	}
	for _, p := range list {
		if utf8.RuneCountInString(p) < minPassword || p != strings.ToLower(p) || passwordOK(p) {
			t.Fatalf("entry %q", p)
		}
	}
}

// An operator ends every session of one person: logins and the browser, nobody else's, and no API key.
func TestEndSessionsEndsEverySessionOfOnePerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, pool, a, _, _ := twoClients(t)
	signedIn(t, m, a, "ann@example.com")
	bob, err := AddUser(ctx, pool, "bob@example.com", "hunter2hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.loginPair(ctx, bob.ID, "pwd"); err != nil {
		t.Fatal(err)
	}
	var ann string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&ann); err != nil {
		t.Fatal(err)
	}
	login, err := m.loginPair(ctx, ann, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	live := func(who string) int {
		return countWhere(t, pool, "identity.token", "actor = (SELECT id FROM users WHERE email = $1) AND revoked_at IS NULL", who)
	}
	bobs := live("bob@example.com")
	if live("ann@example.com") < 3 || bobs == 0 {
		t.Fatalf("no sessions to end: %d %d", live("ann@example.com"), bobs)
	}
	if _, err := EndSessions(ctx, pool, "nobody@example.com"); !errors.Is(err, ErrNoUser) {
		t.Errorf("an unknown address: %v", err)
	}
	id, err := EndSessions(ctx, pool, "Ann@example.com")
	if err != nil || id != ann {
		t.Fatalf("%q %v", id, err)
	}
	if n := live("ann@example.com"); n != 0 || live("bob@example.com") != bobs {
		t.Errorf("live after: ann %d, bob %d of %d", n, live("bob@example.com"), bobs)
	}
	if _, err := m.Verify(ctx, login.access); err == nil {
		t.Error("an ended access token still verifies")
	}
	if _, err := EndSessions(ctx, pool, "ann@example.com"); err != nil {
		t.Errorf("nothing left to end: %v", err)
	}
}
