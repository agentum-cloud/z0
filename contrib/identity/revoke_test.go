// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// offline is the scope that makes a refresh token come with the pair.
const offlineScope = "notes:read offline_access"

// issuedTo runs the flow for the client c and the user and returns the pair the client got (access and refresh).
func issuedTo(t *testing.T, m *Module, c cfx, email string) (access, refresh string) {
	t.Helper()
	a := newAgent(t, m)
	v, chal := pkce()
	code, w := a.code(c, email, chal, "scope", offlineScope)
	if code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	ex := exchange(code, v, c)
	hdr := []string{}
	if c.secret != "" {
		ex.Del("client_id")
		hdr = basic(c.id, c.secret)
	}
	st, out, _ := a.token(ex, hdr...)
	if st != 200 || str(out, "refresh_token") == "" {
		t.Fatalf("token %d %v", st, out)
	}
	return str(out, "access_token"), str(out, "refresh_token")
}

func basic(id, secret string) []string {
	return []string{"Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(id)+":"+url.QueryEscape(secret)))}
}

// personWithdraw is the person's own ending of grants (DELETE /apps, /account/revoke): the person actor, no gate.
func personWithdraw(ctx context.Context, m *Module, actor, clientID, grantID string) (bool, error) {
	return m.withdrawIf(ctx, z0.Principal{Actor: actor, Kind: z0.KindPerson}, clientID, grantID, nil)
}

// revokeAt is POST /revoke with the form and headers; it answers the recorder.
func revokeAt(m *Module, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	return revokeFrom(m, "192.0.2.1:1234", form, hdr...)
}

// revokeFrom is revokeAt from the address remote.
func revokeFrom(m *Module, remote string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/revoke", strings.NewReader(form.Encode()))
	req.RemoteAddr = remote
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, req)
	return w
}

func live(t *testing.T, m *Module, access string) bool {
	t.Helper()
	_, err := m.Verify(context.Background(), access)
	return err == nil
}

// canRefresh says the refresh token is not revoked and not expired (the row: asking the endpoint would spend the token).
func canRefresh(t *testing.T, m *Module, _ cfx, refresh string) bool {
	t.Helper()
	var n int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM identity.token WHERE digest = $1 AND revoked_at IS NULL AND expires_at > now()`, digestOf(refresh)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// refreshStatus asks the token endpoint for a refresh (it spends the token when it works).
func refreshStatus(t *testing.T, m *Module, c cfx, refresh string) int {
	t.Helper()
	f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	hdr := []string{}
	if c.secret != "" {
		hdr = basic(c.id, c.secret)
	} else {
		f.Set("client_id", c.id)
	}
	st, _, _ := newAgent(t, m).token(f, hdr...)
	return st
}

func twoClients(t *testing.T) (*Module, *pgxpool.Pool, cfx, cfx, cfx) {
	t.Helper()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	a := newClient(t, pool, func(o *cOpts) { o.name = "App A" })
	b := newClient(t, pool, func(o *cOpts) { o.name = "App B" })
	conf := newClient(t, pool, func(o *cOpts) {
		o.name = "Confidential"
		o.method = authBasic
		o.secret = "s3cret-of-the-confidential-client-0123456789"
	})
	return m, pool, a, b, conf
}

// RFC 7009 2.1: the server validates the client credentials and that the token was issued to the client, else the request is refused and the
// client told (400 unauthorized_client: RFC 6749 5.2) and the token stays as it is. A token that is none, or unknown, is 200 (2.2).
func TestRevokeIsOfTheClientsOwnTokensOnly_Spec_RFC7009_2_1(t *testing.T) {
	t.Parallel()
	m, _, a, b, _ := twoClients(t)
	accA, refA := issuedTo(t, m, a, "ann@example.com")
	accB, refB := issuedTo(t, m, b, "ann@example.com")
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	lp, err := m.loginPair(context.Background(), bob, "pwd") // a login's tokens: no client
	if err != nil {
		t.Fatal(err)
	}
	login := lp.access

	for name, f := range map[string]url.Values{
		"B asks for A's refresh token": {"token": {refA}, "client_id": {b.id}},
		"B asks for A's access token":  {"token": {accA}, "client_id": {b.id}},
		"nobody asks for A's refresh":  {"token": {refA}},
		"nobody asks for A's access":   {"token": {accA}},
		"A asks for a login's token":   {"token": {login}, "client_id": {a.id}},
		"A asks with a wrong hint":     {"token": {accB}, "client_id": {a.id}, "token_type_hint": {"refresh_token"}},
		"B asks with a bad hint value": {"token": {refA}, "client_id": {b.id}, "token_type_hint": {"nonsense"}},
	} {
		w := revokeAt(m, f)
		if w.Code != 400 || strings.TrimSpace(w.Body.String()) != `{"error":"unauthorized_client"}` || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q %v", name, w.Code, w.Body, w.Header())
		}
	}
	if !live(t, m, accA) || !live(t, m, accB) || !live(t, m, login) || !canRefresh(t, m, a, refA) || !canRefresh(t, m, b, refB) {
		t.Fatal("a token that was not the client's own was revoked")
	}
	// a token that is none, or unknown, is answered 200 {} (2.2): no token of that shape exists to be refused
	for name, f := range map[string]url.Values{
		"an unknown refresh token":      {"token": {"z0rt_" + strings.Repeat("A", 43)}, "client_id": {b.id}},
		"an unknown access token":       {"token": {"z0at_" + strings.Repeat("A", 43)}, "client_id": {b.id}},
		"an unknown key":                {"token": {"z0k_" + strings.Repeat("A", 43)}},
		"a garbage token of a client":   {"token": {"not a token"}, "client_id": {a.id}},
		"an empty-shaped refresh token": {"token": {"z0rt_"}, "client_id": {a.id}},
	} {
		if w := revokeAt(m, f); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "{}" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q", name, w.Code, w.Body)
		}
	}
}

// RFC 7009 2.1 (token is REQUIRED) with RFC 6749 3.2 (a parameter sent empty counts as omitted): an empty token is invalid_request, for a client and
// for the holder of a login, and nothing is revoked.
func TestRevokeWithAnEmptyTokenIsInvalid_Spec_RFC7009_2_1(t *testing.T) {
	t.Parallel()
	m, _, a, _, _ := twoClients(t)
	acc, ref := issuedTo(t, m, a, "ann@example.com")
	for name, f := range map[string]url.Values{
		"a client, token empty": {"token": {""}, "client_id": {a.id}},
		"a login, token empty":  {"token": {""}},
		"a client, no token":    {"client_id": {a.id}},
		"two tokens":            {"token": {ref, acc}, "client_id": {a.id}},
	} {
		if w := revokeAt(m, f); w.Code != 400 || strings.TrimSpace(w.Body.String()) != `{"error":"invalid_request"}` {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if !live(t, m, acc) || !canRefresh(t, m, a, ref) {
		t.Error("a request without a token revoked one")
	}
}

// RFC 7009 2.1 (a refresh token: its access tokens too) and 2: a refresh token revoked by its client ends its family, every access token made from
// it; an access token revoked by its client ends that token only (the person's grant is the person's to end); a wrong hint changes nothing.
func TestRevokeARefreshTokenEndsItsFamilyAnAccessTokenOnlyItself_Spec_RFC7009_2_1(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	acc1, ref1 := issuedTo(t, m, a, "ann@example.com")
	acc2, ref2 := issuedTo(t, m, a, "ann@example.com") // a second family under the same grant
	if n := countWhere(t, pool, "identity.token", "kind = 'access' AND client_id = $1", a.id); n != 2 {
		t.Fatalf("%d access tokens", n)
	}
	// an access token: that token only, its refresh token and its sibling live; a hint that names the other kind does not matter
	if w := revokeAt(m, url.Values{"token": {acc1}, "client_id": {a.id}, "token_type_hint": {"refresh_token"}}); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	if live(t, m, acc1) || !live(t, m, acc2) || !canRefresh(t, m, a, ref1) {
		t.Fatalf("an access token revoked: itself live %v, sibling live %v, its refresh token works %v", live(t, m, acc1), live(t, m, acc2), canRefresh(t, m, a, ref1))
	}
	// a refresh token: its family (the access tokens it made too), not the other family of the grant. The refresh above rotated ref1.
	_, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref2}, "client_id": {a.id}})
	acc3, ref3 := str(out, "access_token"), str(out, "refresh_token")
	if !live(t, m, acc2) || !live(t, m, acc3) {
		t.Fatal("a rotation left the family dead")
	}
	if w := revokeAt(m, url.Values{"token": {ref3}, "client_id": {a.id}, "token_type_hint": {"access_token"}}); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	if live(t, m, acc2) || live(t, m, acc3) || canRefresh(t, m, a, ref3) || canRefresh(t, m, a, ref2) {
		t.Error("the family of a revoked refresh token is not dead")
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL AND kind IN ('access','refresh') AND expires_at > now()", a.id); n == 0 {
		t.Error("the other family of the grant died with it: one device's logout is every device's")
	}
}

// RFC 7009 2.1, RFC 6749 2.3, ASVS V10.4.10: the client authenticates at /revoke as at /token: a confidential client without its secret, with a wrong one,
// by the wrong method or an unknown client is 401 invalid_client (a Basic challenge when it used the header) and revokes nothing.
func TestRevokeAuthenticatesTheClientAsTheTokenEndpointDoes_Spec_RFC7009_2_1_RFC6749_2_3(t *testing.T) {
	t.Parallel()
	m, _, _, _, conf := twoClients(t)
	acc, ref := issuedTo(t, m, conf, "ann@example.com")
	good := basic(conf.id, conf.secret)
	for name, c := range map[string]struct {
		form   url.Values
		hdr    []string
		status int
		realm  bool
	}{
		"no secret":              {url.Values{"token": {ref}, "client_id": {conf.id}}, nil, 401, false},
		"a wrong secret (form)":  {url.Values{"token": {ref}, "client_id": {conf.id}, "client_secret": {"nope"}}, nil, 401, false},
		"a wrong secret (Basic)": {url.Values{"token": {ref}}, basic(conf.id, "nope"), 401, true},
		"the secret in the form but Basic is the method": {url.Values{"token": {ref}, "client_id": {conf.id}, "client_secret": {conf.secret}}, nil, 401, false},
		"an unknown client (form)":                       {url.Values{"token": {ref}, "client_id": {"nobody"}}, nil, 401, false},
		"an unknown client (Basic)":                      {url.Values{"token": {ref}}, basic("nobody", "x"), 401, true},
		"the secret in two places":                       {url.Values{"token": {ref}, "client_secret": {conf.secret}}, good, 400, false},
		"a client id twice":                              {url.Values{"token": {ref}, "client_id": {conf.id, conf.id}}, nil, 400, false},
		"the token twice":                                {url.Values{"token": {ref, acc}}, good, 400, false},
		"the hint twice":                                 {url.Values{"token": {ref}, "token_type_hint": {"access_token", "refresh_token"}}, good, 400, false},
		"no token":                                       {url.Values{}, good, 400, false},
	} {
		w := revokeAt(m, c.form, c.hdr...)
		if w.Code != c.status || (c.status == 401 && !strings.Contains(w.Body.String(), "invalid_client")) || (w.Header().Get("WWW-Authenticate") != "") != c.realm {
			t.Errorf("%s: %d %s %v", name, w.Code, w.Body, w.Header())
		}
		if !live(t, m, acc) || !canRefresh(t, m, conf, ref) {
			t.Fatalf("%s revoked the token", name)
		}
	}
	// and with its secret by its method it revokes
	if w := revokeAt(m, url.Values{"token": {ref}}, good...); w.Code != 200 || canRefresh(t, m, conf, ref) || refreshStatus(t, m, conf, ref) != 400 {
		t.Errorf("the right secret: %d %s", w.Code, w.Body)
	}
	if live(t, m, acc) { // the access token of a family that was revoked through its refresh token
		t.Error("the family of the revoked refresh token lives")
	}
}

// RFC 6749 2.3.1 (brute force), RFC 7009 5: a secret cannot be guessed through /revoke either: the failures are counted as at /token (by the pair and by
// the address, never by the client alone), and the right secret is still accepted.
func TestRevokeCannotGuessASecret_Spec_RFC6749_2_3_1_RFC7009_5(t *testing.T) {
	t.Parallel()
	m, _, _, _, conf := twoClients(t)
	_, ref := issuedTo(t, m, conf, "ann@example.com")
	limit := int(m.thrSet.attempts.Get(context.Background()))
	var last *httptest.ResponseRecorder
	for i := 0; i < limit+2; i++ {
		last = revokeAt(m, url.Values{"token": {ref}}, basic(conf.id, "guess"+strings.Repeat("x", i))...)
	}
	if last.Code != 429 || last.Header().Get("Retry-After") == "" {
		t.Fatalf("after %d wrong secrets: %d %v", limit+2, last.Code, last.Header())
	}
	// the throttle of /token is the same one: a wrong secret is refused there as well
	if st, _, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref}}, basic(conf.id, "guess")...); st != 429 {
		t.Errorf("/token after the failures at /revoke: %d", st)
	}
	if w := revokeAt(m, url.Values{"token": {ref}}, basic(conf.id, conf.secret)...); w.Code != 200 {
		t.Errorf("the right secret under the throttle: %d", w.Code)
	}
	if canRefresh(t, m, conf, ref) {
		t.Error("the token is live")
	}
}

// RFC 7009 5: a client's revocations are counted by the pair (client, address), in a bucket of their own (not the one of /token), and the failures of
// client authentication by the throttle of /token. Nothing is counted by the address alone, so junk from an address never stops a person's logout
// nor the correctly authenticated revoke of a client.
func TestRevocationAttemptsAreThrottledByClientNeverByAddressAlone_Spec_RFC7009_5(t *testing.T) {
	t.Parallel()
	m, _, a, b, conf := twoClients(t)
	m.thrSet.revokeRate.Default = 3
	for i := 0; i < 3; i++ {
		if w := revokeAt(m, url.Values{"token": {"junk"}, "client_id": {a.id}}); w.Code != 200 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	w := revokeAt(m, url.Values{"token": {"junk"}, "client_id": {a.id}})
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "temporarily_unavailable") {
		t.Errorf("the fourth attempt of the pair: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if w := revokeAt(m, url.Values{"token": {"junk"}, "client_id": {b.id}}); w.Code != 200 {
		t.Errorf("another client from the same address is its own pair: %d", w.Code)
	}
	if w := revokeFrom(m, "198.51.100.7:4000", url.Values{"token": {"junk"}, "client_id": {a.id}}); w.Code != 200 {
		t.Errorf("the same client from another address is its own pair: %d", w.Code)
	}

	// what a stranger at this address does to the others: junk with no client, and failed client authentications past the throttle of /token
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	lp, err := m.loginPair(context.Background(), bob, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	_, refC := issuedTo(t, m, conf, "ann@example.com")
	for i := 0; i < 40; i++ {
		if w := revokeAt(m, url.Values{"token": {"junk"}}); w.Code != 200 {
			t.Fatalf("junk with no client, request %d: %d", i, w.Code)
		}
	}
	throttled := false
	for i := 0; i < 200 && !throttled; i++ {
		throttled = revokeAt(m, url.Values{"token": {"junk"}, "client_id": {conf.id}, "client_secret": {"wrong"}}).Code == 429
	}
	if !throttled {
		t.Fatal("the failures of client authentication are not throttled")
	}
	if w := revokeAt(m, url.Values{"token": {lp.access}}); w.Code != 200 || live(t, m, lp.access) {
		t.Errorf("a person's logout after the junk of a stranger: %d, live %v", w.Code, live(t, m, lp.access))
	}
	if w := revokeAt(m, url.Values{"token": {refC}}, basic(conf.id, conf.secret)...); w.Code != 200 || canRefresh(t, m, conf, refC) {
		t.Errorf("a correctly authenticated revoke after the junk of a stranger: %d", w.Code)
	}
}

// A public client's identifier is public, so a stranger can send junk in its name from the address of the real app: the junk is counted (it ends
// nothing) and a request that revokes something is never refused for throttling, so the real app's revoke still works past the rate.
func TestARevokeThatEndsSomethingIsNeverThrottled_Spec_RFC7009_5(t *testing.T) {
	t.Parallel()
	m, _, a, _, _ := twoClients(t)
	m.thrSet.revokeRate.Default = 3
	for i := 0; i < 10; i++ {
		revokeAt(m, url.Values{"token": {"junk"}, "client_id": {a.id}})
	}
	if w := revokeAt(m, url.Values{"token": {"junk"}, "client_id": {a.id}}); w.Code != 429 {
		t.Fatalf("the junk in the name of the client is counted: %d", w.Code)
	}
	for i := 0; i < 5; i++ { // more real revokes than the rate
		acc, _ := issuedTo(t, m, a, "ann@example.com")
		if w := revokeAt(m, url.Values{"token": {acc}, "client_id": {a.id}}); w.Code != 200 || live(t, m, acc) {
			t.Fatalf("revoke %d of a real token after the junk: %d, live %v", i, w.Code, live(t, m, acc))
		}
	}
}

// RFC 7009 2: POST only, a form, a size cap, no CORS; the query is never read (RFC 6749 2.3.1).
func TestRevokeIsAPostOfAFormAndNoOneElses_Spec_RFC7009_2(t *testing.T) {
	t.Parallel()
	m, _, a, _, _ := twoClients(t)
	acc, ref := issuedTo(t, m, a, "ann@example.com")
	do := func(method, target, ctype, body string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		m.Public().ServeHTTP(w, req)
		return w
	}
	form := "application/x-www-form-urlencoded"
	for name, w := range map[string]*httptest.ResponseRecorder{
		"GET":                     do("GET", "/revoke?token="+ref+"&client_id="+a.id, "", ""),
		"PUT":                     do("PUT", "/revoke", form, "token="+ref+"&client_id="+a.id),
		"the token in the query":  do("POST", "/revoke?token="+ref+"&client_id="+a.id, form, "client_id="+a.id),
		"JSON":                    do("POST", "/revoke", "application/json", `{"token":"`+ref+`","client_id":"`+a.id+`"}`),
		"no content type":         do("POST", "/revoke", "", "token="+ref+"&client_id="+a.id),
		"a body over the cap":     do("POST", "/revoke", form, "client_id="+a.id+"&token="+strings.Repeat("a", 20<<10)),
		"another origin's script": do("POST", "/revoke", form, "token="+ref+"&client_id="+a.id, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"),
	} {
		if name == "GET" || name == "PUT" {
			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s: %d", name, w.Code)
			}
		} else if w.Code == 200 {
			t.Errorf("%s: %d", name, w.Code)
		}
		for h := range w.Header() {
			if strings.HasPrefix(h, "Access-Control-") {
				t.Errorf("%s: %s", name, h)
			}
		}
		if !live(t, m, acc) || !canRefresh(t, m, a, ref) {
			t.Fatalf("%s revoked the token", name)
		}
	}
	// the same endpoint under the prefix is the one of the logins: a client there authenticates the same way
	w := newAgent(t, m).do("POST", "/auth/revoke", url.Values{"token": {ref}, "client_id": {a.id}})
	if w.Code != 200 || canRefresh(t, m, a, ref) {
		t.Errorf("%s: %d", "/auth/revoke", w.Code)
	}
}

// ASVS V7, RFC 6749 6, RFC 9700 4.14: a revoke racing a refresh of the same token leaves nothing of the family live, whoever commits first.
func TestARevokeByTheClientRacingARefreshLeavesNothingLive_Spec_RFC7009_2_1_RFC9700_4_14(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	for i := 0; i < 12; i++ {
		_, ref := issuedTo(t, m, a, "ann@example.com")
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref}, "client_id": {a.id}})
		}()
		go func() {
			defer wg.Done()
			revokeAt(m, url.Values{"token": {ref}, "client_id": {a.id}})
		}()
		wg.Wait()
		if n := countWhere(t, pool, "identity.token", `family = (SELECT family FROM identity.token WHERE digest = $1) AND revoked_at IS NULL`, digestOf(ref)); n != 0 {
			t.Fatalf("round %d: %d tokens of the family live after the revoke", i, n)
		}
	}
}

// A key is its holder's to revoke: a client that holds it is not the holder, and its request changes nothing.
func TestAKeyIsNotRevokedByAClient_Spec_RFC7009_2_1(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	ctx := context.Background()
	var uid, tokenID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&uid)
	lp, err := m.loginPair(ctx, uid, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	_ = pool.QueryRow(ctx, `SELECT id::text FROM identity.token WHERE digest = $1`, digestOf(lp.access)).Scan(&tokenID)
	k, ref, err := m.mintKey(ctx, tokenID, uid, mintBody{Name: "k", Scopes: []string{"notes:read"}, Audience: m.audiences()[:1], Kind: "service"})
	if err != nil || ref != nil {
		t.Fatalf("the key: %v %v", err, ref)
	}
	if w := revokeAt(m, url.Values{"token": {k.key}, "client_id": {a.id}}); w.Code != 400 || !strings.Contains(w.Body.String(), "unauthorized_client") || countWhere(t, pool, "api_keys", "id = $1 AND deleted_at IS NULL", k.id) != 1 {
		t.Fatalf("a client asks for a key: %d %s", w.Code, w.Body)
	}
	if w := revokeAt(m, url.Values{"token": {k.key}}); w.Code != 200 || countWhere(t, pool, "api_keys", "id = $1 AND deleted_at IS NULL", k.id) != 0 {
		t.Errorf("the holder asks for it: %d", w.Code)
	}
}

// A browser session that sat idle past identity.browser.idle_ttl is dead to the pages, and is not listed nor ended as if it were live.
func TestAnIdleBrowserSessionIsNotListed(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	signedIn(t, m, a, "ann@example.com")
	ctx := context.Background()
	var uid string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&uid)
	list := func() (n int) {
		_ = m.serializable(ctx, true, func(tx pgx.Tx) error {
			l, err := sessionsOf(ctx, tx, uid, "", m.prov.browserIdle.Get(ctx))
			n = len(l)
			return err
		})
		return n
	}
	if list() != 1 {
		t.Fatalf("a live browser session is listed: %d", list())
	}
	exec(t, pool, `UPDATE identity.token SET used_at = now() - interval '3 hours' WHERE kind = 'browser'`)
	if list() != 0 {
		t.Errorf("an idle browser session is listed")
	}
}

// Ending a grant is the grant of the person only: the statement itself holds the actor, whoever asks it.
func TestAGrantIsEndedByItsOwnerOnly(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	issuedTo(t, m, a, "ann@example.com")
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	var gid string
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE client_id = $1`, a.id).Scan(&gid)
	ctx := appCtx(m)
	if found, err := personWithdraw(ctx, m, bob, "", gid); found || err != nil || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NULL", gid) != 1 {
		t.Fatalf("another person ends the grant: %v %v", found, err)
	}
	if found, err := m.RevokeGrant(ctx, bob, a.id); found || err != nil {
		t.Errorf("RevokeGrant of another person: %v %v", found, err)
	}
	var ann string
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&ann)
	if found, err := m.RevokeGrant(ctx, ann, ""); found || err != nil {
		t.Errorf("RevokeGrant with no client: %v %v", found, err)
	}
	if found, err := personWithdraw(ctx, m, ann, "", gid); !found || err != nil || countWhere(t, pool, "identity.token", "grant_id = $1::uuid AND revoked_at IS NULL", gid) != 0 {
		t.Errorf("the owner: %v %v", found, err)
	}
	// RevokeGrant finds the grant by its client
	issuedTo(t, m, a, "ann@example.com")
	if found, err := m.RevokeGrant(ctx, ann, a.id); !found || err != nil || countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", a.id) != 0 {
		t.Errorf("RevokeGrant of the owner: %v %v", found, err)
	}
}

// recording is a consent double that keeps what the policy would be asked about a person's own grants.
type recording struct {
	*asker
	op    atomic.Value
	grant atomic.Value
	who   atomic.Value
	say   bool
}

func (r *recording) MayManage(_ context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error) {
	r.who.Store(who)
	r.op.Store(op)
	r.grant.Store(grant)
	return r.say, nil
}

// logged is a log handler's output, safe for the goroutines of a test.
type logged struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logged) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The rows of oauth_grant judge the delete of a grant in the transaction that ends it (it was a question put to them before, on a record read
// before): a deny row refuses it, 403, nothing is ended and the refusal is logged; a person's other act, which no row refuses, goes on.
func TestADenyRowRefusesTheRevokeOfAGrantAndItIsLogged(t *testing.T) {
	m, pool, a, b, _ := twoClients(t)
	h := servedWithRows(t, m, "oauth_grant",
		`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`,
		`{"key":"no-end","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"deny"}}`) // the person's (the handler ends it for them, kind person), not the module's own (kind unknown)
	var out logged
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ag := newAgent(t, m)
	ag.through = h
	_, chal := pkce()
	for _, c := range []cfx{a, b} {
		if code, w := ag.code(c, "ann@example.com", chal); code == "" {
			t.Fatalf("no code: %d %v", w.Code, w.Header())
		}
	}
	var ga, gb string
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE client_id = $1`, a.id).Scan(&ga)
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE client_id = $1`, b.id).Scan(&gb)
	post := func(id string) *httptest.ResponseRecorder {
		ag.do("GET", "/account", nil)
		return ag.do("POST", "/account/revoke", url.Values{"id": {id}, "csrf": {ag.cookies[cookieCSRF]}})
	}
	if w := post(ga); w.Code != 403 || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NULL", ga) != 1 {
		t.Fatalf("a deny row: %d (%s)", w.Code, out.String())
	}
	if !strings.Contains(out.String(), "refused a person to end a grant") {
		t.Errorf("the refusal was not logged: %q", out.String())
	}
	if w := post(gb); w.Code != 403 || countWhere(t, pool, "oauth_grants", "revoked_at IS NULL") != 2 {
		t.Errorf("the other grant: %d", w.Code)
	}
}

// A deny row that reads the record (here its client) hides the grant from the person: z0's rule that who may not read a record is not told it
// exists, so the revoke answers 404 as for an unknown id, nothing is ended and it is logged. A grant of another client is ended.
func TestADenyRowThatReadsTheGrantAnswers404AndIsLogged(t *testing.T) {
	m, pool, a, b, _ := twoClients(t)
	h := servedWithRows(t, m, "oauth_grant",
		`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`,
		`{"key":"hide-a","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"client_id","eq":"`+a.id+`"}]},"then":{"effect":"deny"}}`) // the consent of a is still allowed
	var out logged
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ag := newAgent(t, m)
	ag.through = h
	_, chal := pkce()
	for _, c := range []cfx{a, b} {
		if code, w := ag.code(c, "ann@example.com", chal); code == "" {
			t.Fatalf("no code: %d %v", w.Code, w.Header())
		}
	}
	var ga, gb string
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE client_id = $1`, a.id).Scan(&ga)
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_grants WHERE client_id = $1`, b.id).Scan(&gb)
	post := func(id string) *httptest.ResponseRecorder {
		ag.do("GET", "/account", nil)
		return ag.do("POST", "/account/revoke", url.Values{"id": {id}, "csrf": {ag.cookies[cookieCSRF]}})
	}
	if w := post(ga); w.Code != 404 || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NULL", ga) != 1 {
		t.Fatalf("a deny row that reads the grant: %d (%s)", w.Code, out.String())
	}
	if !strings.Contains(out.String(), "hide a grant of a person from them") {
		t.Errorf("the hidden grant was not logged: %q", out.String())
	}
	if w := post(gb); w.Code != http.StatusSeeOther || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NULL", gb) != 0 {
		t.Errorf("the grant the rows do not hide: %d", w.Code)
	}
}

// POST /account/revoke is one z0.Do as the person, as DELETE /apps/{id} is: it leaves ONE outbox row (op delete, the person) that a handler of
// oauth_grant hears, in the transaction that ends the tokens, and the row points at the stored grant at the version the delete made.
func TestAccountRevokeLeavesTheOutboxRowOfTheDeleteAndEndsTheTokensTogether(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	servedWith(m, z0.WithSeed([]byte(grantSeed)), withHandler(z0.Handler{Name: "grants", Resources: []string{"oauth_grant"},
		Func:  func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(context.Context, z0.Request) []string { return []string{"heard"} }}))
	ag := newAgent(t, m)
	v, chal := pkce()
	code, w := ag.code(a, "ann@example.com", chal, "scope", offlineScope)
	if code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	ex := exchange(code, v, a)
	if st, out, _ := ag.token(ex); st != 200 || str(out, "refresh_token") == "" {
		t.Fatalf("token %d %v", st, out)
	}
	var gid, ann string
	_ = pool.QueryRow(context.Background(), `SELECT id::text, actor::text FROM oauth_grants WHERE client_id = $1`, a.id).Scan(&gid, &ann)
	if n := countWhere(t, pool, "identity.token", "grant_id = $1::uuid AND revoked_at IS NULL", gid); n == 0 {
		t.Fatal("the grant has no live token to end")
	}
	ag.do("GET", "/account", nil)
	if w := ag.do("POST", "/account/revoke", url.Values{"id": {gid}, "csrf": {ag.cookies[cookieCSRF]}}); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /account/revoke: %d", w.Code)
	}
	if n := countWhere(t, pool, "z0_outbox", "resource = 'oauth_grant' AND op = 'delete' AND record_id::text = $1 AND actor::text = $2 AND handler = 'grants' AND tags = ARRAY['heard']", gid, ann); n != 1 {
		t.Errorf("%d outbox rows of the delete (op delete, the person), want 1", n)
	}
	if n := countWhere(t, pool, "z0_outbox", "resource = 'oauth_grant' AND op = 'delete'"); n != 1 {
		t.Errorf("%d outbox rows of a delete of oauth_grant, want only the one", n)
	}
	if n := countWhere(t, pool, "z0_outbox", "resource = 'oauth_grant' AND op = 'create' AND record_id::text = $1 AND actor::text = $2", gid, ann); n != 1 { // the consent that made the grant
		t.Errorf("%d outbox rows of the consent, want 1", n)
	}
	if n := countWhere(t, pool, "identity.token", "grant_id = $1::uuid AND revoked_at IS NULL", gid); n != 0 {
		t.Errorf("%d tokens of the ended grant live", n)
	}
	if n := countWhere(t, pool, "z0_outbox o JOIN oauth_grants g ON g.id = o.record_id", "o.op = 'delete' AND o.version = g.version AND g.revoked_at IS NOT NULL AND g.deleted_at IS NOT NULL"); n != 1 {
		t.Errorf("%d outbox rows at the stored version of an ended grant, want 1", n)
	}
}

// A grant ended while its code is in flight: the redemption reads the grant in its own transaction and issues nothing (OAuth 2.1 4.3.1).
func TestAGrantEndedWhileACodeIsInFlightIssuesNothing_Spec_v21_4_3_1(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	ag := newAgent(t, m)
	v, chal := pkce()
	code, w := ag.code(a, "ann@example.com", chal, "scope", offlineScope)
	if code == "" {
		t.Fatalf("no code: %d", w.Code)
	}
	var gid, ann string
	_ = pool.QueryRow(context.Background(), `SELECT id::text, actor FROM oauth_grants WHERE client_id = $1`, a.id).Scan(&gid, &ann)
	if found, err := personWithdraw(appCtx(m), m, ann, "", gid); !found || err != nil {
		t.Fatalf("withdraw: %v %v", found, err)
	}
	if st, out, _ := ag.token(exchange(code, v, a)); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the redemption: %d %v", st, out)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL AND kind IN ('access', 'refresh')", a.id); n != 0 {
		t.Errorf("%d tokens live after the grant ended", n)
	}
}

// withdraw names its key: with neither a client nor a grant it would match every grant of the person, so it ends nothing (RevokeGrant and the routes
// check their own input, and this is the one place every caller passes).
func TestWithdrawWithNoKeyEndsNothing(t *testing.T) {
	t.Parallel()
	m, pool, a, b, _ := twoClients(t)
	accA, _ := issuedTo(t, m, a, "ann@example.com")
	accB, _ := issuedTo(t, m, b, "ann@example.com")
	var ann string
	_ = pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&ann)
	if found, err := personWithdraw(appCtx(m), m, ann, "", ""); found || err != nil {
		t.Errorf("no key: %v %v", found, err)
	}
	if n := countWhere(t, pool, "oauth_grants", "actor::text = $1 AND revoked_at IS NULL", ann); n != 2 || !live(t, m, accA) || !live(t, m, accB) {
		t.Errorf("a withdraw with no key ended something: %d grants live", n)
	}
}

// Several grants deleted in one Do end the tokens of every one of them, never of the first only (the trigger runs for each row).
func TestEndGrantsEndsTheTokensOfEveryGrantItMatches(t *testing.T) {
	t.Parallel()
	m, pool, a, b, _ := twoClients(t)
	accA, refA := issuedTo(t, m, a, "ann@example.com")
	accB, refB := issuedTo(t, m, b, "ann@example.com")
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	accBob, _ := issuedTo(t, m, a, "bob@example.com")
	var ann string
	ctx := appCtx(m)
	_ = pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&ann)
	var n int
	if err := z0.Do(ctx, z0.As(z0.Principal{Actor: ann, Kind: z0.KindPerson}), func(tx z0.Tx) error {
		ids, e := liveGrants(ctx, tx.SQL(), ann, "", "")
		for _, id := range ids {
			if _, e = tx.Delete("oauth_grant", id); e != nil {
				break
			}
		}
		n = len(ids)
		return e
	}); err != nil || n != 2 {
		t.Fatalf("the delete of the grants: %d %v", n, err)
	}
	if live(t, m, accA) || live(t, m, accB) || canRefresh(t, m, a, refA) || canRefresh(t, m, b, refB) || countWhere(t, pool, "oauth_grants", "actor::text = $1 AND revoked_at IS NULL", ann) != 0 {
		t.Error("a grant or a token of the two was left live")
	}
	if !live(t, m, accBob) || countWhere(t, pool, "oauth_grants", "actor::text = $1 AND revoked_at IS NULL", bob) != 1 {
		t.Error("another person's grant was ended")
	}
}

// The check of the caller's own token is made in the transaction that ends the grant: a logout that commits after the check, with a write
// that makes the transaction conflict, is seen by the run that follows, and nothing is ended (a check in a transaction of its own would not see it).
func TestAWithdrawRunsItsGateInTheTransactionThatEndsTheGrant(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	issuedTo(t, m, a, "ann@example.com")
	ctx := appCtx(m)
	var ann, gid, tokenID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&ann)
	_ = pool.QueryRow(ctx, `SELECT id::text FROM oauth_grants WHERE client_id = $1`, a.id).Scan(&gid)
	lp, err := m.loginPair(ctx, ann, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	_ = pool.QueryRow(ctx, `SELECT id::text FROM identity.token WHERE digest = $1`, digestOf(lp.access)).Scan(&tokenID)
	calls := 0
	gate := func(ctx context.Context, tx pgx.Tx) (bool, error) {
		_, _, alive, e := callerToken(ctx, tx, tokenID, ann)
		if calls++; calls == 1 && e == nil && alive {
			if _, e = m.revokeToken(ctx, lp.access, ""); e == nil { // the logout
				_, e = pool.Exec(ctx, `UPDATE oauth_grants SET updated_at = now() WHERE id = $1::uuid`, gid) // the write the transaction conflicts with
			}
		}
		return alive, e
	}
	found, err := m.withdrawIf(ctx, z0.Principal{Actor: ann, Kind: z0.KindPerson}, "", gid, gate)
	if !errors.Is(err, errTokenGone) || found || calls != 2 || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NULL", gid) != 1 {
		t.Errorf("found %v, err %v, gate run %d times, grant live %d", found, err, calls, countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NULL", gid))
	}
}

// browserFamily returns the family and the user of the only browser session.
func browserFamily(t *testing.T, pool *pgxpool.Pool) (family, user string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT family::text, actor::text FROM identity.token WHERE kind = 'browser'`).Scan(&family, &user); err != nil {
		t.Fatal(err)
	}
	return family, user
}

// Who has an account page is the rows of the policy, not the code: the kind of the browser session is what the rows are asked with, and an agent
// whose rows allow it lists and ends what is theirs.
func TestTheKindOfABrowserSessionIsLeftToThePolicy(t *testing.T) {
	t.Parallel()
	m, pool, a, _, _ := twoClients(t)
	rec := &recording{asker: m.consent.(*asker), say: true}
	m.consent = rec
	ag := signedIn(t, m, a, "ann@example.com")
	exec(t, pool, `UPDATE identity.token SET principal_kind = 'agent' WHERE kind = 'browser'`)
	if w := ag.do("GET", "/account", nil); w.Code != 200 {
		t.Fatalf("an agent whose rows say yes: %d", w.Code)
	}
	if who, _ := rec.who.Load().(z0.Principal); who.Kind != z0.KindAgent {
		t.Errorf("the policy was asked for %v", who)
	}
	fam, _ := browserFamily(t, pool)
	if w := ag.do("POST", "/account/end", url.Values{"id": {fam}, "csrf": {ag.cookies[cookieCSRF]}}); w.Code != 200 {
		t.Errorf("an agent ends its session: %d", w.Code)
	}
}
