// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// docRig is a provider with Client ID Metadata Documents on and a TLS server that serves one document at /client.json (what a test sets) and a
// valid document at every other path. The fetcher reaches the server as meta.example.com:<port> with the address rules lifted (the server is
// on the loopback); the rules themselves are tested in cimdfetch_test.go.
type docRig struct {
	m      *Module
	pool   *pgxpool.Pool
	id     string
	hits   atomic.Int32
	mu     sync.Mutex
	body   string
	status int
	cc     string
}

func metaDoc(id string, edit map[string]any) string {
	d := map[string]any{"client_id": id, "client_name": "Notes", "redirect_uris": []string{cb}, "token_endpoint_auth_methods_supported": []string{"none"}}
	for k, v := range edit {
		if v == nil {
			delete(d, k)
		} else {
			d[k] = v
		}
	}
	b, _ := json.Marshal(d)
	return string(b)
}

// newDocRig makes the rig; app are the options of the app it serves through, given the client id of the document (the app is made here, before the
// test lowers or raises a setting: the start checks them).
func newDocRig(t *testing.T, enabled bool, app ...func(clientID string) z0.Option) (*docRig, *asker) {
	t.Helper()
	m, pool, a := pm(t)
	m.reg.cimd.Default = enabled
	r := &docRig{m: m, pool: pool, status: 200}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.hits.Add(1)
		r.mu.Lock()
		body, status, cc := r.body, r.status, r.cc
		r.mu.Unlock()
		if q.URL.Path != "/client.json" {
			body = metaDoc("https://"+q.Host+q.URL.Path, nil)
		}
		if cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	pl := x509.NewCertPool()
	pl.AddCert(srv.Certificate())
	m.fetch = &fetcher{port: port, tlsConf: &tls.Config{RootCAs: pl}, dialOK: func(netip.Addr, string) bool { return true },
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}
	r.id = "https://meta.example.com:" + port + "/client.json"
	r.set(metaDoc(r.id, nil), 200, "")
	var opts []z0.Option
	for _, f := range app {
		opts = append(opts, f(r.id))
	}
	if len(opts) == 0 { // a document client's ceiling is agent: its people consent at that kind
		anyKindConsents(m)
	} else {
		servedWith(m, opts...)
	}
	return r, a
}

func (r *docRig) set(body string, status int, cc string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.body, r.status, r.cc = body, status, cc
}

func (r *docRig) client() cfx { return cfx{id: r.id} }

// expire ends the freshness of the cached document (the next use fetches again); stale ends its use altogether.
func (r *docRig) expire(t *testing.T, stale bool) {
	t.Helper()
	q := `UPDATE client_metadata SET expires_at = now() - interval '1 second'`
	if stale {
		q += `, stale_until = now() - interval '1 second'`
	}
	exec(t, r.pool, q)
}

// cached counts the rows of the cache that are not deleted: a deleted one (evicted, pruned, dropped for room) waits for core's retention.
func (r *docRig) cached(t *testing.T) int {
	return countWhere(t, r.pool, "client_metadata", "deleted_at IS NULL")
}

// The whole flow for a client that is a document: the code, the token, a kind no higher than agent, no row of oauth_clients, one fetch.
// Spec MCP-auth-reg-5, CIMD-20, CIMD-22, RFC6749-2.3-1, v2.1-2.4-3, RFC9700-2.6-2.
func TestADocumentClientRunsTheCodeFlowAsAnAgent_Spec_CIMD20_v21_2_4_3(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	v, chal := pkce()
	a := newAgent(t, r.m)
	code, w := a.code(r.client(), "ann@example.com", chal)
	if code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	st, out, _ := a.token(exchange(code, v, r.client()))
	if st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	p, err := r.m.Verify(context.Background(), out["access_token"].(string))
	if err != nil || p.Kind != "agent" || p.Via != r.id || p.Claims["client_id"] != r.id {
		t.Fatalf("%+v %v", p, err)
	}
	if out["refresh_token"] != nil {
		t.Error("a refresh token without offline_access")
	}
	if r.hits.Load() != 1 {
		t.Errorf("the document was fetched %d times for authorize and token", r.hits.Load())
	}
	if n := countWhere(t, r.pool, "oauth_clients", "client_id = $1", r.id); n != 0 {
		t.Error("a document client is a row of oauth_clients")
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND consent_kind = 'agent'", r.id); n != 1 {
		t.Errorf("the grant: %d", n)
	}
}

// Off by default: no fetch, the id is unknown. Spec CIMD-32 (the member is true exactly when on: discovery test), MCP-auth-reg-5.
func TestDocumentsAreOffByDefault(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, false)
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || r.hits.Load() != 0 {
		t.Errorf("%d %v, fetched %d", w.Code, w.Header(), r.hits.Load())
	}
	a := newAgent(t, r.m)
	if st, out, _ := a.token(url.Values{"grant_type": {"authorization_code"}, "client_id": {r.id}, "code": {"x"}, "redirect_uri": {cb}, "code_verifier": {chal}}); st != 401 || out["error"] != "invalid_client" || r.hits.Load() != 0 {
		t.Errorf("%d %v", st, out)
	}
}

// Spec MCP-auth-reg-6, 8, 9; CIMD-8, 9, 10, 11, 12, 15..17, 21, 28, 30: a document that is not valid is an error page and a 401, is never cached,
// and is fetched again at the next request.
func TestADocumentThatIsNotValidIsRefusedAndNeverCached_Spec_CIMD8_to_30(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	r.m.reg.cimdRate.Default = 100000 // the limit has its own test
	_, chal := pkce()
	type tc struct {
		name, body string
		status     int
	}
	good := func(edit map[string]any) string { return metaDoc(r.id, edit) }
	cases := []tc{
		{"client_id of another address", good(map[string]any{"client_id": r.id + "/"}), 200},
		{"client_id differs in case", good(map[string]any{"client_id": strings.Replace(r.id, "meta", "Meta", 1)}), 200},
		{"no client_id", good(map[string]any{"client_id": nil}), 200},
		{"client_id not a string", good(map[string]any{"client_id": 5}), 200},
		{"no client_name", good(map[string]any{"client_name": nil}), 200},
		{"no redirect_uris", good(map[string]any{"redirect_uris": nil}), 200},
		{"empty redirect_uris", good(map[string]any{"redirect_uris": []string{}}), 200},
		{"http redirect", good(map[string]any{"redirect_uris": []string{"http://evil.example/cb"}}), 200},
		{"fragment redirect", good(map[string]any{"redirect_uris": []string{cb + "#x"}}), 200},
		{"client_secret", good(map[string]any{"client_secret": "s"}), 200},
		{"client_secret_expires_at", good(map[string]any{"client_secret_expires_at": 0}), 200},
		{"secret method", good(map[string]any{"token_endpoint_auth_method": "client_secret_basic"}), 200},
		{"secret method in the list", good(map[string]any{"token_endpoint_auth_methods_supported": []string{"client_secret_post", "none"}}), 200},
		{"only private_key_jwt", good(map[string]any{"token_endpoint_auth_methods_supported": []string{"private_key_jwt"}}), 200},
		{"method outside the list", good(map[string]any{"token_endpoint_auth_method": "none", "token_endpoint_auth_methods_supported": []string{"private_key_jwt"}}), 200},
		{"jwks and jwks_uri", good(map[string]any{"jwks": map[string]any{"keys": []any{}}, "jwks_uri": "https://a.example/j"}), 200},
		{"private key in jwks", good(map[string]any{"jwks": map[string]any{"keys": []any{map[string]any{"kty": "RSA", "n": "x", "e": "AQAB", "d": "y"}}}}), 200},
		{"client_credentials only", good(map[string]any{"grant_types": []string{"client_credentials"}}), 200},
		{"implicit response type only", good(map[string]any{"response_types": []string{"token"}}), 200},
		{"refresh only", good(map[string]any{"grant_types": []string{"refresh_token"}}), 200},
		{"web client with a loopback redirect", good(map[string]any{"application_type": "web", "redirect_uris": []string{"http://127.0.0.1/cb"}}), 200},
		{"not JSON", "<html>", 200}, {"trailing garbage", good(nil) + " x", 200}, {"an array", "[]", 200}, {"null", "null", 200},
		{"6 KB", good(map[string]any{"x": strings.Repeat("a", 6<<10)}), 200},
		{"a 201", good(nil), 201}, {"a 204", "", 204}, {"a 304", "", 304}, {"a 404", good(nil), 404}, {"a 301", good(nil), 301},
	}
	for i, c := range cases {
		r.set(c.body, c.status, "max-age=3600")
		before := r.hits.Load()
		w := get(r.m, authz(r.client(), chal))
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s: authorize %d %v", c.name, w.Code, w.Header().Get("Location"))
		}
		req := httptest.NewRequest("POST", "/token", strings.NewReader(url.Values{"grant_type": {"authorization_code"}, "client_id": {r.id}, "code": {"x"}, "redirect_uri": {cb}, "code_verifier": {chal}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "198.51.100." + strconv.Itoa(i+1) + ":1" // the failures of a client from one address are throttled (S1b)
		tw := httptest.NewRecorder()
		served(r.m).ServeHTTP(tw, req)
		if tw.Code != 401 || !strings.Contains(tw.Body.String(), "invalid_client") {
			t.Errorf("%s: token %d %s", c.name, tw.Code, tw.Body.String())
		}
		if r.hits.Load()-before != 2 || r.cached(t) != 0 { // not cached: each of the two requests fetched
			t.Errorf("%s: %d fetches, %d rows cached", c.name, r.hits.Load()-before, r.cached(t))
		}
	}
	// the same valid document, with grant_types given, is read
	r.set(good(map[string]any{"grant_types": []string{"authorization_code", "implicit"}, "response_types": []string{"code", "token"}}), 200, "")
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Errorf("types are intersected, not refused: %d", w.Code)
	}
	// CIMD-16: a method this server does not support beside none is not a refusal: the client is none
	r.expire(t, true)
	r.set(good(map[string]any{"token_endpoint_auth_methods_supported": []string{"private_key_jwt", "none"}}), 200, "")
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Errorf("private_key_jwt and none: %d", w.Code)
	}
}

// Spec CIMD-21: a document that declares no refresh grant gets no refresh token.
func TestAGrantTypeTheDocumentDoesNotDeclareIsNotIssued_Spec_CIMD21(t *testing.T) {
	t.Parallel()
	for _, grants := range [][]string{{"authorization_code"}, {"authorization_code", "refresh_token"}} {
		r, _ := newDocRig(t, true)
		r.set(metaDoc(r.id, map[string]any{"grant_types": grants}), 200, "")
		signed(t, r.m, "ann@example.com", goodPassword, true)
		out := issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:read offline_access")
		if has := out["refresh_token"] != nil; has != (len(grants) == 2) {
			t.Errorf("%v: refresh token %v", grants, has)
		}
	}
}

// Spec CIMD-7, 34, MCP-auth-sec-17: no normalisation; the issuer's own address is not a client.
func TestAnIdentifierOfThisServerIsNotAClient_Spec_CIMD34(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com/tenant", WithScopes("notes:read"))
	m.reg.cimd.Default = true
	var hit atomic.Int32
	m.fetch = &fetcher{port: "443", dialOK: func(netip.Addr, string) bool { hit.Add(1); return false },
		lookup: func(context.Context, string) ([]netip.Addr, error) { hit.Add(1); return nil, nil }}
	_, chal := pkce()
	for _, id := range []string{"https://id.example.com/tenant", "https://id.example.com/tenant/"} {
		if w := get(m, "/authorize?"+url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {cb}, "code_challenge": {chal}, "code_challenge_method": {"S256"}}.Encode()); w.Code != http.StatusBadRequest || hit.Load() != 0 {
			t.Errorf("%s: %d, %d network calls", id, w.Code, hit.Load())
		}
	}
	for _, own := range append([]string{m.cfg.Resource, m.cfg.Resource + "/"}, m.audiences()...) { // CIMD 10.1: the identifiers of the resource and its audiences too
		if !m.ownIdentifier(own) {
			t.Errorf("%s is an identifier of this server", own)
		}
	}
	if m.ownIdentifier("https://id.example.com/tenant2") {
		t.Error("a prefix is not the identifier")
	}
}

// Spec CIMD-23, 29, MCP-auth-reg-7: two uses inside the lifetime fetch once; the lifetime follows max-age between the bounds, and is the
// minimum when the response says none.
func TestTheCacheFollowsTheHeadersBetweenTheBounds_Spec_CIMD29(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	for cc, want := range map[string]time.Duration{"max-age=3600": time.Hour, "max-age=31536000": 24 * time.Hour, "max-age=1": 5 * time.Minute, "no-store": 5 * time.Minute, "": 5 * time.Minute, "max-age=0": 5 * time.Minute} {
		exec(t, r.pool, `DELETE FROM client_metadata`)
		r.set(metaDoc(r.id, nil), 200, cc)
		before := r.hits.Load()
		for range 3 {
			if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
				t.Fatalf("%q: %d", cc, w.Code)
			}
		}
		var secs float64
		if err := r.pool.QueryRow(context.Background(), `SELECT extract(epoch FROM expires_at - fetched_at) FROM client_metadata`).Scan(&secs); err != nil {
			t.Fatal(err)
		}
		if r.hits.Load()-before != 1 || time.Duration(secs*float64(time.Second)).Round(time.Second) != want {
			t.Errorf("%q: %d fetches, kept %v, want %v", cc, r.hits.Load()-before, time.Duration(secs*float64(time.Second)), want)
		}
	}
	// after the lifetime the document is fetched again and the new one takes effect
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"client_name": "Renamed"}), 200, "")
	before := r.hits.Load()
	get(r.m, authz(r.client(), chal))
	var name string
	_ = r.pool.QueryRow(context.Background(), `SELECT name FROM client_metadata`).Scan(&name)
	if r.hits.Load()-before != 1 || name != "Renamed" {
		t.Errorf("a refetch after the lifetime: %d, %q", r.hits.Load()-before, name)
	}
}

// Spec CIMD-25, 26, 28, 30: a server that does not answer: a known client keeps its cache until stale_until (a transient failure discards
// nothing); past it, a page and a 503 (never a redirect); a document never read before is the same; a 4xx is terminal (invalid_client).
func TestADocumentServerThatFailsIsATransientFailure_Spec_CIMD26_28(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	v, chal := pkce()
	a := newAgent(t, r.m)
	code, _ := a.code(r.client(), "ann@example.com", chal)
	if code == "" {
		t.Fatal("no code")
	}
	r.set("", 500, "")
	r.expire(t, false)
	if st, out, _ := a.token(exchange(code, v, r.client())); st != 200 { // the document is stale but inside its bound: the code is redeemed
		t.Fatalf("the cache was dropped on a transient failure: %d %v", st, out)
	}
	_, chal2 := pkce()
	if w := get(r.m, authz(r.client(), chal2)); w.Code != http.StatusSeeOther {
		t.Errorf("a stale document inside its bound: %d", w.Code)
	}
	r.expire(t, true)
	if w := get(r.m, authz(r.client(), chal2)); w.Code != http.StatusServiceUnavailable || w.Header().Get("Location") != "" {
		t.Errorf("past the bound: %d %v", w.Code, w.Header())
	}
	st, out, w := a.token(url.Values{"grant_type": {"authorization_code"}, "client_id": {r.id}, "code": {"x"}, "redirect_uri": {cb}, "code_verifier": {chal}})
	if st != 503 || out["error"] != "temporarily_unavailable" || w.Header().Get("Retry-After") == "" {
		t.Errorf("token past the bound: %d %v", st, out)
	}
	exec(t, r.pool, `DELETE FROM client_metadata`)
	for _, s := range []int{500, 429, 503} {
		r.set("", s, "")
		if w := get(r.m, authz(r.client(), chal2)); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%d for a document never read: %d", s, w.Code)
		}
	}
	r.set("", 404, "")
	if w := get(r.m, authz(r.client(), chal2)); w.Code != http.StatusBadRequest {
		t.Errorf("404: %d", w.Code)
	}
	// the server comes back: the next request fetches, nothing was cached of the failures
	r.set(metaDoc(r.id, nil), 200, "")
	if w := get(r.m, authz(r.client(), chal2)); w.Code != http.StatusSeeOther {
		t.Errorf("after the failures: %d", w.Code)
	}
}

// Spec CIMD-27, 6.1 and the brief: a re-fetch whose client_id does not match, or whose redirect addresses or scopes changed, ends the grants
// and every token of the client in the transaction; an unchanged document keeps them.
func TestAChangedDocumentEndsTheConsentsGivenToTheOldOne_Spec_CIMD27(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]map[string]any{
		"mismatch":      {"client_id": "https://meta.example.com/other.json"},
		"new redirect":  {"redirect_uris": []string{cb, "https://app.example.com/cb2"}},
		"other scopes":  {"scope": "notes:write"},
		"same document": nil,
	} {
		r, _ := newDocRig(t, true)
		signed(t, r.m, "ann@example.com", goodPassword, true)
		out := issued(t, r.m, r.client(), "ann@example.com")
		access := out["access_token"].(string)
		if _, err := r.m.Verify(context.Background(), access); err != nil {
			t.Fatal(err)
		}
		r.expire(t, false)
		if change != nil {
			r.set(metaDoc(r.id, change), 200, "")
		}
		_, chal := pkce()
		get(r.m, authz(r.client(), chal))
		_, err := r.m.Verify(context.Background(), access)
		live := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", r.id)
		if change == nil && (err != nil || live != 1) {
			t.Errorf("%s: the consent was ended: %v %d", name, err, live)
		}
		if change != nil && (err == nil || live != 0) {
			t.Errorf("%s: the consent stands: %v %d", name, err, live)
		}
	}
}

// Spec CIMD-36 (the cost side), ASVS V4.2.5: what a stranger can make the server fetch is bounded, per document and in rows.
func TestFetchesAndRowsAreBounded(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	r.m.reg.cimdRate.Default = 3
	r.set("", 500, "")
	_, chal := pkce()
	for range 8 {
		get(r.m, authz(r.client(), chal))
	}
	if r.hits.Load() != 3 {
		t.Errorf("a document that fails was fetched %d times in a window of 3", r.hits.Load())
	}
	r.m.reg.cimdRate.Default = 100
	r.m.reg.cimdMaxDocs.Default = 1
	r.set(metaDoc(r.id, nil), 200, "")
	for i, want := range []int{http.StatusSeeOther, http.StatusSeeOther} { // at the limit the older document goes (TestAFullCacheDropsTheOldestRowThatNoConsentStandsOn)
		u := strings.Replace(r.id, "client.json", "d"+string(rune('a'+i))+".json", 1)
		if w := get(r.m, authz(cfx{id: u}, chal)); w.Code != want {
			t.Errorf("document %d: %d, want %d", i, w.Code, want)
		}
	}
	if r.cached(t) != 1 {
		t.Errorf("%d rows", r.cached(t))
	}
}

// Spec CIMD-5: a client of a document that sends a secret is refused at the token endpoint, whatever the method.
func TestAClientOfADocumentThatSendsASecretIsRefused_Spec_CIMD5(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	v, chal := pkce()
	a := newAgent(t, r.m)
	code, _ := a.code(r.client(), "ann@example.com", chal)
	f := exchange(code, v, r.client())
	f.Set("client_secret", "anything")
	if st, out, _ := a.token(f); st != 401 || out["error"] != "invalid_client" {
		t.Errorf("client_secret_post: %d %v", st, out)
	}
	f = exchange(code, v, r.client())
	f.Del("client_id")
	for _, secret := range []string{"anything", ""} { // by Basic even an empty one: the client of a document has no such method
		req := httptest.NewRequest("POST", "/token", strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(url.QueryEscape(r.id), secret)
		w := httptest.NewRecorder()
		served(r.m).ServeHTTP(w, req)
		if w.Code != 401 {
			t.Errorf("client_secret_basic %q: %d", secret, w.Code)
		}
	}
	if st, out, _ := a.token(exchange(code, v, r.client())); st != 200 { // the refused attempts did not use the code
		t.Errorf("the right request after them: %d %v", st, out)
	}
}

func getFrom(m *Module, path, addr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.RemoteAddr = addr + ":1"
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, req)
	return w
}

// Spec CIMD-27, 6.1: a document that was cached, goes bad (every terminal way) and returns with other redirect addresses or scopes does not keep the
// consents given to the first one; one that returns unchanged keeps them.
func TestADocumentThatWentBadAndReturnsChangedEndsTheConsents_Spec_CIMD27(t *testing.T) {
	t.Parallel()
	bad := map[string]struct {
		body   string
		status int
	}{"not an object": {"[]", 200}, "not JSON": {"<html>", 200}, "a 404": {"", 404}, "an http redirect": {metaDoc("@ID", map[string]any{"redirect_uris": []string{"http://evil.example/cb"}}), 200},
		"another client_id": {metaDoc("https://meta.example.com/other.json", nil), 200}}
	for name, b := range bad {
		for _, back := range []string{"same", "new redirect", "other scopes"} {
			r, _ := newDocRig(t, true)
			signed(t, r.m, "ann@example.com", goodPassword, true)
			access := issued(t, r.m, r.client(), "ann@example.com")["access_token"].(string)
			r.expire(t, false)
			r.set(strings.ReplaceAll(b.body, "@ID", r.id), b.status, "")
			_, chal := pkce()
			if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusBadRequest {
				t.Fatalf("%s: the bad document: %d", name, w.Code)
			}
			edit := map[string]any{}
			switch back {
			case "new redirect":
				edit["redirect_uris"] = []string{cb, "https://app.example.com/cb2"}
			case "other scopes":
				edit["scope"] = "notes:write"
			}
			r.set(metaDoc(r.id, edit), 200, "")
			get(r.m, authz(r.client(), chal)) // the refresh is what compares; with other scopes the request itself may be refused
			_, err := r.m.Verify(context.Background(), access)
			live := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", r.id)
			// a mismatch of the client_id is a terminal failure that revokes at once (CIMD 6.1)
			keeps := back == "same" && name != "another client_id"
			if keeps != (err == nil && live == 1) {
				t.Errorf("%s, back %s: the consent should stand: %v (token %v, %d grants)", name, back, keeps, err, live)
			}
		}
	}
}

// getWithin is a request to the provider that must answer without waiting for a fetch slot: when it does not answer in a few seconds the test fails at once
// (a limit that blocks instead of refusing would hold the run until the timeout of the whole test binary). addr "" is the address of get.
func getWithin(t *testing.T, m *Module, path, addr string) *httptest.ResponseRecorder {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		if addr == "" {
			done <- get(m, path)
		} else {
			done <- getFrom(m, path, addr)
		}
	}()
	select {
	case w := <-done:
		return w
	case <-time.After(pgtest.Patience):
		t.Fatal("the request waits for a fetch slot instead of being refused or served from the cache")
		return nil
	}
}

// A cached document that is still usable (past expires_at, inside stale_until) is served when the server of the document fails and when a limit of ours
// forbids the fetch (our throttle, the slots): it grants nothing new, and an error for every client of a document would let a stranger deny them all. A
// document past stale_until or dropped is never served, and a no-store one is never kept past its lifetime. Spec CIMD-26, 28, 29 (no-store), ASVS V4.2.5.
func TestAStaleDocumentIsServedWhenTheServerFailsOrOurLimitsForbidAFetch_Spec_CIMD26(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	slots := func(f func()) {
		for range cap(r.m.cimdSlots) {
			r.m.cimdSlots <- struct{}{}
		}
		f()
		for range cap(r.m.cimdSlots) {
			<-r.m.cimdSlots
		}
	}
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	// the address is over its limit: the stale document serves, and nothing is fetched
	r.m.reg.cimdRate.Default = 1
	r.expire(t, false)
	before := r.hits.Load()
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.7"); w.Code != http.StatusSeeOther { // inside the limit: fetched, fresh
		t.Fatalf("inside the limit: %d", w.Code)
	}
	r.expire(t, false)
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.7"); w.Code != http.StatusSeeOther || r.hits.Load()-before != 1 {
		t.Errorf("over the limit: %d, %d fetches", w.Code, r.hits.Load()-before)
	}
	// every slot is taken: the same
	r.m.reg.cimdRate.Default = 1000
	before = r.hits.Load()
	slots(func() {
		if w := getWithin(t, r.m, authz(r.client(), chal), ""); w.Code != http.StatusSeeOther || r.hits.Load() != before {
			t.Errorf("no slot: %d, %d fetches", w.Code, r.hits.Load()-before)
		}
	})
	// the server fails: the stale document serves
	r.set("", 502, "")
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Errorf("the server failed: %d", w.Code)
	}
	// past stale_until: not served, whatever the reason there is no fetch
	r.expire(t, true)
	slots(func() {
		if w := getWithin(t, r.m, authz(r.client(), chal), ""); w.Code != http.StatusServiceUnavailable {
			t.Errorf("past stale_until, no slot: %d", w.Code)
		}
	})
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("past stale_until, the server failed: %d", w.Code)
	}
	// a document that was dropped is not served either
	r.set(metaDoc(r.id, nil), 200, "")
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatalf("the server is back: %d", w.Code)
	}
	r.expire(t, false)
	r.set(metaDoc("https://meta.example.com/other.json", nil), 200, "")
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusBadRequest {
		t.Fatalf("the document of another client_id: %d", w.Code)
	}
	slots(func() {
		if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusServiceUnavailable {
			t.Errorf("dropped, no slot: %d", w.Code)
		}
	})
	r.set(metaDoc(r.id, nil), 200, "")
	// no-store: never kept past its lifetime
	exec(t, r.pool, `DELETE FROM client_metadata`)
	r.set(metaDoc(r.id, nil), 200, "no-store")
	get(r.m, authz(r.client(), chal))
	if n := countWhere(t, r.pool, "client_metadata", "stale_until = expires_at"); n != 1 {
		t.Error("a no-store document has a stale bound after its lifetime")
	}
	exec(t, r.pool, `DELETE FROM client_metadata`)
	r.set(metaDoc(r.id, nil), 200, "max-age=60")
	get(r.m, authz(r.client(), chal))
	if n := countWhere(t, r.pool, "client_metadata", "stale_until > expires_at + interval '1 hour'"); n != 1 {
		t.Error("a document with a lifetime has no stale bound")
	}
}

// ASVS V4.2.5: the fetch budget is the requester's own: another address that uses up its budget on a document address does not take the budget
// of the client of that document.
func TestOneRequestersFetchesDoNotUseUpAnothersBudget(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	r.m.reg.cimdRate.Default = 2
	_, chal := pkce()
	r.set("", 500, "")
	for range 6 {
		getFrom(r.m, authz(r.client(), chal), "198.51.100.1")
	}
	if r.hits.Load() != 2 {
		t.Fatalf("the stranger fetched %d times with a budget of 2", r.hits.Load())
	}
	r.set(metaDoc(r.id, nil), 200, "")
	if w := getFrom(r.m, authz(r.client(), chal), "203.0.113.9"); w.Code != http.StatusSeeOther || r.hits.Load() != 3 {
		t.Errorf("the client of the document: %d, %d fetches", w.Code, r.hits.Load())
	}
}

// ASVS V4.2.5: the limit of documents counts the ones that can be used; a row past its use is pruned (the module's delete, a soft one: core's retention
// erases it), unless a grant or a live token stands on it.
func TestTheDocumentLimitCountsLiveRowsAndPruneKeepsWhatAGrantStandsOn(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	r.m.reg.cimdMaxDocs.Default = 1
	signed(t, r.m, "ann@example.com", goodPassword, true)
	_, chal := pkce()
	other := strings.Replace(r.id, "client.json", "other.json", 1)
	issued(t, r.m, r.client(), "ann@example.com") // a grant stands on r.id
	r.expire(t, true)
	if w := get(r.m, authz(cfx{id: other}, chal)); w.Code != http.StatusSeeOther { // the row of r.id is past its use: it does not fill the limit
		t.Errorf("a new document with only a dead row cached: %d", w.Code)
	}
	prune := func(want int, what string) {
		t.Helper()
		if _, err := r.m.Prune(appCtx(r.m)); err != nil {
			t.Fatal(err)
		}
		if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL", r.id); n != want {
			t.Errorf("%s: %d rows", what, n)
		}
	}
	exec(t, r.pool, `UPDATE token SET deleted_at = now() WHERE client_id = $1`, r.id)
	prune(1, "a live grant, no live token") // the grant stands on the row
	exec(t, r.pool, `UPDATE oauth_grants SET revoked_at = now() WHERE client_id = $1`, r.id)
	exec(t, r.pool, `UPDATE token SET deleted_at = NULL WHERE client_id = $1`, r.id)
	prune(1, "a live token, no live grant")
	exec(t, r.pool, `UPDATE token SET deleted_at = now() WHERE client_id = $1`, r.id)
	prune(0, "no consent stands")
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NOT NULL AND deleted_by IS NULL", r.id); n != 1 {
		t.Errorf("%d rows of the pruned document kept soft-deleted by the module (no actor), want the one: core's retention erases it", n)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL", other); n != 1 {
		t.Error("a live row was pruned")
	}
}

// ASVS V4.2.5: documents that go dead between two prunes (a stranger's, dropped or aged out) never grow the table past the limit and the rows a
// consent stands on, and a new client can still be fetched afterwards.
func TestDeadDocumentsDoNotPileUpBetweenPrunes(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	const limit = 5
	r.m.reg.cimdMaxDocs.Default = limit
	r.m.reg.cimdRate.Default = 1000
	_, chal := pkce()
	for i := range 40 {
		u := strings.Replace(r.id, "client.json", fmt.Sprintf("hostile%d.json", i), 1)
		if w := get(r.m, authz(cfx{id: u}, chal)); w.Code != http.StatusSeeOther {
			t.Fatalf("document %d: %d", i, w.Code)
		}
		r.expire(t, true) // the document is past its use: the cache no longer serves it
		if n := r.cached(t); n > limit {
			t.Fatalf("after %d dead documents the table holds %d rows, the limit is %d", i+1, n, limit)
		}
	}
	// one that went bad: dropDocument leaves a dead row too
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatalf("the legitimate client after the pile of dead documents: %d", w.Code)
	}
	r.expire(t, false)
	r.set("not json", 200, "")
	get(r.m, authz(r.client(), chal))
	if n := r.cached(t); n > limit {
		t.Errorf("%d rows after a document went bad", n)
	}
	r.set(metaDoc(r.id, nil), 200, "")
	other := strings.Replace(r.id, "client.json", "legit.json", 1)
	if w := get(r.m, authz(cfx{id: other}, chal)); w.Code != http.StatusSeeOther {
		t.Errorf("a new client after the dead rows: %d", w.Code)
	}
}

// Spec MCP-auth-reg-8: a redirect address that is not in the document is an error page, never a redirect, and the one in it is not refused.
func TestARedirectAddressNotInTheDocumentIsRefused_Spec_MCPauthreg8(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	for _, other := range []string{"https://evil.example.com/cb", cb + "/x", cb + "?a=b"} {
		q := authz(r.client(), chal)
		q = strings.Replace(q, url.QueryEscape(cb), url.QueryEscape(other), 1)
		if w := get(r.m, q); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d %q", other, w.Code, w.Header().Get("Location"))
		}
	}
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Errorf("the address of the document: %d", w.Code)
	}
}

// slowHostRig makes every document of a host that starts with "slow." wait in the lookup until the test closes release; it counts the ones waiting.
func slowHostRig(r *docRig) (release chan struct{}, waiting *atomic.Int32) {
	release, waiting = make(chan struct{}), new(atomic.Int32)
	inner := r.m.fetch.lookup
	r.m.fetch.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if strings.HasPrefix(host, "slow.") {
			waiting.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return inner(ctx, host)
	}
	return release, waiting
}

// ASVS V4.2.5, CIMD 6.1 and 6.2: strangers who hold every slot a NEW document may use (slow documents from several /64s) cannot keep a cached client from
// being refreshed: the reserved slots and the separate refresh budget are for the refresh of a cached document alone, so a changed redirect of the
// victim is picked up and its consent ends. A seventh stranger finds no slot (a 503 for the new document, not for the victim).
func TestHoldingEverySlotANewDocumentMayUseDoesNotStopTheRefreshOfACachedDocument_Spec_CIMD26(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	out := issued(t, r.m, r.client(), "ann@example.com")
	access := out["access_token"].(string)
	_, chal := pkce()
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{cb, "https://app.example.com/cb2"}}), 200, "")
	release, waiting := slowHostRig(r)
	open := cap(r.m.cimdSlots) - int(r.m.reg.cimdReserved.Get(context.Background()))
	var wg sync.WaitGroup
	for i := range cap(r.m.cimdSlots) { // as many strangers as there are slots
		wg.Add(1)
		go func() {
			defer wg.Done()
			u := fmt.Sprintf("https://slow.attacker.example:%s/c%d.json", r.m.fetch.port, i)
			getFrom(r.m, authz(cfx{id: u}, chal), fmt.Sprintf("[2001:db8:0:%x::1]", i))
		}()
	}
	for end := time.Now().Add(pgtest.Patience); int(waiting.Load()) < open && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // the ones past the open slots have had their chance
	if int(waiting.Load()) != open {
		t.Fatalf("%d fetches are waiting, %d slots are open to new documents", waiting.Load(), open)
	}
	if w := getWithin(t, r.m, authz(r.client(), chal), "198.51.100.77"); w.Code != http.StatusSeeOther {
		t.Errorf("the victim, every open slot held: %d", w.Code)
	}
	if _, err := r.m.Verify(context.Background(), access); err == nil {
		t.Error("the refresh was not made: the consent for the old redirects stands")
	}
	close(release)
	wg.Wait()
}

// The new documents of strangers do not charge the refresh budget of an address, and its refresh budget does not charge the new ones: an address that has
// used up its fetches of new documents still refreshes the cached one. Spec CIMD-26.
func TestTheRefreshBudgetIsNotTheBudgetOfNewDocuments_Spec_CIMD26(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	r.m.reg.cimdRate.Default = 1
	if w := getFrom(r.m, authz(cfx{id: r.other("a")}, chal), "198.51.100.9"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := getFrom(r.m, authz(cfx{id: r.other("b")}, chal), "198.51.100.9"); w.Code == http.StatusSeeOther {
		t.Fatalf("the new documents are not limited: %d", w.Code)
	}
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"client_name": "Renamed"}), 200, "")
	before := r.hits.Load()
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.9"); w.Code != http.StatusSeeOther || r.hits.Load()-before != 1 {
		t.Errorf("the refresh after the new documents: %d, %d fetches", w.Code, r.hits.Load()-before)
	}
}

// When the reserved slots are used up as well, the stale document is the last resort: served (and logged) only until stale_until and no longer than
// stale_limit past its expiry. Spec CIMD-26, 6.2.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestStaleServedOnOurOwnLimitsIsBoundedAndLogged_Spec_CIMD26(t *testing.T) {
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	for range cap(r.m.cimdSlots) {
		r.m.cimdSlots <- struct{}{}
	}
	before := r.hits.Load()
	r.expire(t, false) // expired a second ago: inside stale_limit
	if w := getWithin(t, r.m, authz(r.client(), chal), ""); w.Code != http.StatusSeeOther || r.hits.Load() != before {
		t.Errorf("inside the bound: %d, %d fetches", w.Code, r.hits.Load()-before)
	}
	if !strings.Contains(logs.String(), "served stale") || !strings.Contains(logs.String(), r.id) {
		t.Errorf("the stale serve was not logged: %q", logs.String())
	}
	exec(t, r.pool, `UPDATE client_metadata SET expires_at = now() - interval '2 hours'`) // past stale_limit (an hour), inside stale_until (a day)
	if w := getWithin(t, r.m, authz(r.client(), chal), ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("past stale_limit: %d", w.Code)
	}
	for range cap(r.m.cimdSlots) {
		<-r.m.cimdSlots
	}
}

// urls reads the urls of the documents cached (the rows that are not deleted), oldest first.
func (r *docRig) urls(t *testing.T) []string {
	t.Helper()
	rows, err := r.pool.Query(context.Background(), `SELECT url FROM client_metadata WHERE deleted_at IS NULL ORDER BY fetched_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

func (r *docRig) other(name string) string {
	return strings.Replace(r.id, "client.json", name+".json", 1)
}

// ASVS V4.2.5, CIMD 6.2: a stranger who fills the cache with documents of his own does not keep a new client out: at the limit the document fetched
// longest ago that no consent stands on goes, and a document a grant stands on is never dropped (it is what a returning document is compared with).
func TestAFullCacheDropsTheOldestRowThatNoConsentStandsOn(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	const limit = 4
	r.m.reg.cimdMaxDocs.Default = limit
	r.m.reg.cimdRate.Default = 1000
	signed(t, r.m, "ann@example.com", goodPassword, true)
	_, chal := pkce()
	for i := range limit {
		if w := get(r.m, authz(cfx{id: r.other(fmt.Sprintf("hostile%d", i))}, chal)); w.Code != http.StatusSeeOther {
			t.Fatalf("hostile %d: %d", i, w.Code)
		}
	}
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatalf("a legitimate client when the cache is full of hostile documents: %d", w.Code)
	}
	have := r.urls(t)
	if len(have) != limit || slices.Contains(have, r.other("hostile0")) || !slices.Contains(have, r.other("hostile1")) || have[limit-1] != r.id {
		t.Errorf("the oldest should be dropped and the new one kept: %v", have)
	}
	// a grant stands on the legitimate client: a flood of hostile documents never drops its row
	issued(t, r.m, r.client(), "ann@example.com")
	for i := range 3 * limit {
		if w := get(r.m, authz(cfx{id: r.other(fmt.Sprintf("flood%d", i))}, chal)); w.Code != http.StatusSeeOther {
			t.Fatalf("flood %d: %d", i, w.Code)
		}
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1", r.id); n != 1 || r.cached(t) != limit {
		t.Errorf("the row of the client a grant stands on: %d; rows %d", n, r.cached(t))
	}
	// the limit reached with every row consented to: the new document is refused (a transient failure), nothing is dropped
	r.m.reg.cimdMaxDocs.Default = 1
	exec(t, r.pool, `DELETE FROM client_metadata WHERE url <> $1`, r.id)
	if w := get(r.m, authz(cfx{id: r.other("new")}, chal)); w.Code != http.StatusServiceUnavailable || r.cached(t) != 1 {
		t.Errorf("every row has a consent: %d, %d rows", w.Code, r.cached(t))
	}
}

// ASVS V4.2.5: one address (an IPv4 address, an IPv6 /64) may have only so many documents in the cache: past it its own oldest document goes, and the
// documents of the others are left.
func TestOneAddressMayHaveOnlySoManyDocumentsInTheCache(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	r.m.reg.cimdPerAddr.Default = 3
	r.m.reg.cimdRate.Default = 1000
	_, chal := pkce()
	getFrom(r.m, authz(cfx{id: r.other("friend")}, chal), "198.51.100.9")
	for i := range 7 {
		if w := getFrom(r.m, authz(cfx{id: r.other(fmt.Sprintf("a%d", i))}, chal), "[2001:db8:0:7::"+fmt.Sprint(i+1)+"]"); w.Code != http.StatusSeeOther {
			t.Fatalf("document %d: %d", i, w.Code)
		}
	}
	have := r.urls(t)
	want := []string{r.other("friend"), r.other("a4"), r.other("a5"), r.other("a6")} // the same /64 whatever the last 64 bits
	if !slices.Equal(have, want) {
		t.Errorf("rows %v, want %v", have, want)
	}
}

// CIMD 6.2 (no invalid or expired document is used): a document that goes bad while the user is on the consent page gets no grant and no code: the
// submit reads the cache, which no longer serves it.
func TestADocumentThatGoesBadWhileTheUserIsOnTheConsentPageGetsNoGrant_Spec_CIMD30(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	a := newAgent(t, r.m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(r.client(), chal), nil))
	if w := a.login(id, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("login %d", w.Code)
	}
	if w := a.do("GET", "/consent?request="+url.QueryEscape(id), nil); w.Code != http.StatusOK {
		t.Fatalf("consent page %d", w.Code)
	}
	r.expire(t, true) // the document went bad: no longer served
	w := a.do("POST", "/consent", a.consentForm(id, "approve"))
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("the submit: %d %q", w.Code, w.Header().Get("Location"))
	}
	if g, tk := countWhere(t, r.pool, "oauth_grants", "client_id = $1", r.id), countWhere(t, r.pool, "token", "client_id = $1 AND deleted_at IS NULL", r.id); g != 0 || tk != 0 {
		t.Errorf("%d grants and %d tokens of a document that is no longer served", g, tk)
	}
}
