// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// regRig is an app with the provider whose dynamic registration is on (or not) and whose policy row for creating a client is the test's.
type regRig struct {
	pool *pgxpool.Pool
	m    *identity.Module
	srv  *httptest.Server
	mode value // "": no row (refuses), "open": the allow-all row, "person": a person only
	// signupClient is the open client the rig made: its sign-up helper sends it as client_id (the global switch is gone with the provider).
	signupClient string
}

// clientRows are the rows of oauth_client for each mode.
var clientRows = map[any]string{
	"open":   rowsTable("", allowAllRow),
	"person": rowsTable("", `{"key":"person","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`, moduleDeletesClients, identityReadsClients),
}

func newRegRig(t *testing.T, on bool, rate, maxClients int) *regRig {
	t.Helper()
	pool := identity.NewDB(t, nil)
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	cfg := identity.Config{Prefix: "/auth", Resource: resource, Issuer: "http://localhost", TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	m, err := identity.New(context.Background(), pool, cfg, identity.WithScopes("notes:read", "notes:write"), identity.WithKeyEncryptionKey(kek))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.SetRegistration(on, rate, maxClients)
	addModeClient(t, pool, rigClientID, "open")
	r := &regRig{pool: pool, m: m, signupClient: rigClientID}
	app, err := z0.New(m.Resources(), append(append([]z0.Option{m.Plugin()}, z0.WithPool(pool), z0.WithAuth(resource, withOwner(m.Verify), m.Issuer())),
		ownSeed(tableOf("oauth_grant", "", moduleEndsGrants), tableOf("oauth_client", "", seededClientRows), tableOf("oauth_client_secret", "", personWritesSecrets))...)...) // a client's delete ends its secret: a person's rows must let them
	if err != nil {
		t.Fatal(err)
	}
	r.mode.sync = func() {
		tb, ok := clientRows[r.mode.Load()]
		if !ok {
			tb = rowsTable("", moduleDeletesClients, identityReadsClients) // the module's get of a client is a Need of the start (W5-I)
		}
		setTable(t, r.srv.URL, "oauth_client", tb)
	}
	t.Cleanup(app.Close)
	r.srv = httptest.NewServer(app)
	t.Cleanup(r.srv.Close)
	return r
}

// visitorRow admits a visitor's create: the open registration an operator writes (docs/identity.md).
const visitorRow = `{"key":"visitor","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`

// grantsTable lets a signed-in actor give and end a grant (a consent), as the rig's grants switch does.
const grantsTable = `{"name":"grants","resource":"oauth_grant","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
	`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[{"key":"signed","when":{"field":"$actor.present","eq":true},"then":{"effect":"allow"}},` + moduleEndsGrants + `]}}`

// newSeededRegRig is a regRig with registration on, rate and maxClients its limits, whose permission tables are the one row of
// oauth_client given and the tables more (WithSeed), with no Go rule: a visitor's write is admitted only by a row.
func newSeededRegRig(t *testing.T, rate, maxClients int, row string, more ...string) *regRig {
	t.Helper()
	pool := identity.NewDB(t, nil) // its schema has the owner table the seed writes to
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	cfg := identity.Config{Prefix: "/auth", Resource: resource, Issuer: "http://localhost", TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	m, err := identity.New(context.Background(), pool, cfg, identity.WithScopes("notes:read", "notes:write"), identity.WithKeyEncryptionKey(kek))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.SetRegistration(true, rate, maxClients)
	addModeClient(t, pool, rigClientID, "open")
	if !tabled(more, "oauth_grant") {
		more = append(more, tableOf("oauth_grant", "", moduleEndsGrants)) // the row the start of a provider's app needs
	}
	if !tabled(more, "signing_key") {
		more = append(more, tableOf("signing_key", "", moduleSigns(moduleKeys)))
	}
	if !tabled(more, "api_key") {
		more = append(more, tableOf("api_key", "", moduleEndsKeys)) // every app of the module has the row for the module's delete of a key
	}
	if !tabled(more, "user") {
		more = append(more, tableOf("user", "", moduleWritesUser, moduleReadsUsers)) // and for the person's own writes of their user, and the module's read of one
	}
	seed := `[{"name":"registration","resource":"oauth_client","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + row + `,` + moduleDeletesClients + `,` + identityReadsClients + `]}}` + strings.Join(append([]string{""}, more...), ",") + `]`
	app, err := z0.New(m.Resources(), append([]z0.Option{m.Plugin()}, z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()), z0.WithSeed([]byte(seed)))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	r := &regRig{pool: pool, m: m, srv: httptest.NewServer(app), signupClient: rigClientID}
	t.Cleanup(r.srv.Close)
	return r
}

// A registration asks as a visitor (audit I7): a row on $actor.id "anonymous", which a real outside user could be, admits none; a row on
// row marked "anonymous": true admits it.
func TestDCRAnonymous(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		row  string
		want int
	}{
		"$actor.id anonymous":     {`{"key":"anon","when":{"all":[{"field":"$actor.id","eq":"anonymous"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`, http.StatusForbidden},
		"$request.anonymous true": {visitorRow, http.StatusCreated},
	} {
		r := newSeededRegRig(t, 100, 100, c.row)
		if st, out, _ := r.register(t, goodReg); st != c.want {
			t.Errorf("%s: %d %v, want %d", name, st, out, c.want)
		}
	}
}

func (r *regRig) do(t *testing.T, method, path, ctype, body string, hdr ...string) (int, map[string]any, http.Header) {
	t.Helper()
	if r.signupClient != "" && path == "/auth/signup" {
		body = withClientID(body, r.signupClient)
	}
	req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	req.Host = "localhost"
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out, res.Header
}

func (r *regRig) register(t *testing.T, body string, hdr ...string) (int, map[string]any, http.Header) {
	t.Helper()
	return r.do(t, "POST", "/register", "application/json", body, hdr...)
}

func (r *regRig) dynamic(t *testing.T) int {
	t.Helper()
	var n int
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM oauth_clients WHERE source = 'dynamic' AND deleted_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// person makes a verified user and returns the id and the access token of its login.
func (r *regRig) person(t *testing.T, email string) (id, token string) {
	t.Helper()
	ctx := context.Background()
	if c, b, _ := r.do(t, "POST", "/auth/signup", "application/json", `{"email":"`+email+`","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c, b)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE users SET email_verified_at = now() WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	c, tk, _ := r.do(t, "POST", "/auth/login", "application/json", `{"email":"`+email+`","password":"correct horse battery"}`)
	if c != 200 {
		t.Fatal(c, tk)
	}
	return id, s(tk, "access_token")
}

const goodReg = `{"redirect_uris":["https://app.example.com/cb"],"client_name":"Notes"}`

// RFC 7591 is opt-in (MCP-auth-reg: the server MAY support it): with the setting off there is no endpoint, and nothing is written.
func TestRegistrationIsOffByDefault_Spec_RFC7591_optin(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, false, 10, 100)
	r.mode.Store("open")
	if c, _, _ := r.register(t, goodReg); c != http.StatusNotFound || r.dynamic(t) != 0 {
		t.Errorf("off: %d, %d clients", c, r.dynamic(t))
	}
}

// RFC7591-1.2, D6: who may register is a row of the policy; with none the answer is no, for an anonymous caller and for a person alike.
func TestRegistrationIsRefusedWhenNoRowAllowsIt_Spec_RFC7591_1_2(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, true, 10, 100)
	_, tok := r.person(t, "ann@example.com")
	for name, hdr := range map[string][]string{"anonymous": nil, "person": {"Authorization", "Bearer " + tok}} {
		c, out, _ := r.register(t, goodReg, hdr...)
		if c != http.StatusForbidden || out["error"] != "access_denied" {
			t.Errorf("%s: %d %v", name, c, out)
		}
	}
	if r.dynamic(t) != 0 {
		t.Error("a client was written")
	}
}

// RFC7591-3-1, 3-2, 3.2.1-1..3, RFC6749-10.1-1, RFC6819-5.2.3.3-1, MCP-auth-sec-9, D6: whatever the body says, the client is public, PKCE-bound, untrusted, below
// the service ceiling; the answer carries what was registered and what the server gave and no management credential (RFC7592-all).
func TestARegistrationMakesAPublicUntrustedClientWhateverTheBodySays(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 100, 100, visitorRow)
	body := `{"redirect_uris":["https://app.example.com/cb","http://127.0.0.1:8123/cb"],"client_name":"Notes","grant_types":["authorization_code","refresh_token"],
	  "response_types":["code"],"scope":"notes:read offline_access","trusted":true,"kind_ceiling":"service","pkce_required":false,"source":"static","client_id":"mine",
	  "owner":"someone","id":"x","secret":"s","software_statement":"eyJ.x.y","software_id":"sw","logo_uri":"https://evil.example/l.png","client_uri":"https://evil.example",
	  "tos_uri":"https://evil.example/t","policy_uri":"https://evil.example/p","contacts":["a@b.c"],"foo":"bar","token_endpoint_auth_method":"none"}`
	c, out, h := r.register(t, body)
	if c != http.StatusCreated || h.Get("Cache-Control") != "no-store" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Fatalf("%d %v %v", c, out, h)
	}
	id := s(out, "client_id")
	if id == "" || id == "mine" || out["client_id_issued_at"] == nil || out["token_endpoint_auth_method"] != "none" || out["client_name"] != "Notes" || out["scope"] != "notes:read offline_access" {
		t.Errorf("the answer: %v", out)
	}
	for k := range out {
		switch k {
		case "client_id", "client_id_issued_at", "redirect_uris", "client_name", "grant_types", "response_types", "token_endpoint_auth_method", "scope", "application_type", "id_token_signed_response_alg":
		default:
			t.Errorf("the answer echoes or invents %q", k)
		}
	}
	var ceiling, method, source, name string
	var pkce, trusted bool
	var owner *string // who registered it: created_by, none for a visitor
	if err := r.pool.QueryRow(context.Background(), `SELECT kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source, created_by, name FROM oauth_clients WHERE client_id = $1`, id).
		Scan(&ceiling, &method, &pkce, &trusted, &source, &owner, &name); err != nil {
		t.Fatal(err)
	}
	if ceiling != "agent" || method != "none" || !pkce || trusted || source != "dynamic" || owner != nil {
		t.Errorf("the row: %s %s %v %v %s %v", ceiling, method, pkce, trusted, source, owner)
	}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets`); n != 0 {
		t.Errorf("a registered client has %d secret rows", n)
	}
	c2, out2, _ := r.register(t, body)
	if c2 != 201 || out2["client_id"] == id {
		t.Errorf("a second registration: %d %v", c2, out2)
	}
	// the redirect and the client are usable: the authorization endpoint knows it (it asks for a login, it does not say unknown client)
	if c, _, h := r.do(t, "GET", "/authorize?response_type=code&client_id="+id+"&redirect_uri=https%3A%2F%2Fapp.example.com%2Fcb&code_challenge=E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM&code_challenge_method=S256", "", ""); c != http.StatusSeeOther && c != http.StatusOK || strings.Contains(h.Get("Location"), "error=") {
		t.Errorf("authorize: %d %v", c, h)
	}
}

// RFC7591-2-1..2-6, 2.1-1, 3.2.2-1, 5-2, 5-3, 5-5, 5-7: what a registration refuses, with the code RFC 7591 3.2.2 gives, and writes nothing.
func TestARegistrationThatIsNotValidIsRefused(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 1000, 100, visitorRow)
	big := `{"redirect_uris":["https://app.example.com/cb"],"padding":"` + strings.Repeat("a", 9<<10) + `"}` // valid but for its size
	type tc struct{ name, ctype, body, code string }
	cases := []tc{
		{"form body", "application/x-www-form-urlencoded", "redirect_uris=https://app.example.com/cb", "invalid_client_metadata"},
		{"JSON as text/plain", "text/plain", goodReg, "invalid_client_metadata"},
		{"JSON as a form", "application/x-www-form-urlencoded", goodReg, "invalid_client_metadata"},
		{"no content type", "", goodReg, "invalid_client_metadata"},
		{"an array", "application/json", `[]`, "invalid_client_metadata"},
		{"null", "application/json", `null`, "invalid_client_metadata"},
		{"not JSON", "application/json", `{"redirect_uris":`, "invalid_client_metadata"},
		{"trailing garbage", "application/json", goodReg + ` {}`, "invalid_client_metadata"},
		{"over 8 KB", "application/json", big, "invalid_client_metadata"},
		{"no redirect_uris", "application/json", `{"client_name":"x"}`, "invalid_redirect_uri"},
		{"empty redirect_uris", "application/json", `{"redirect_uris":[]}`, "invalid_redirect_uri"},
		{"redirect_uris a string", "application/json", `{"redirect_uris":"https://app.example.com/cb"}`, "invalid_redirect_uri"},
		{"http redirect", "application/json", `{"redirect_uris":["http://app.example.com/cb"]}`, "invalid_redirect_uri"},
		{"fragment", "application/json", `{"redirect_uris":["https://app.example.com/cb#x"]}`, "invalid_redirect_uri"},
		{"javascript scheme", "application/json", `{"redirect_uris":["javascript:alert(1)"]}`, "invalid_redirect_uri"},
		{"web with loopback", "application/json", `{"application_type":"web","redirect_uris":["http://127.0.0.1/cb"]}`, "invalid_redirect_uri"},
		{"response type token", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"response_types":["token"]}`, "invalid_client_metadata"},
		{"implicit grant", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"grant_types":["implicit"]}`, "invalid_client_metadata"},
		{"client_credentials", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"grant_types":["client_credentials"]}`, "invalid_client_metadata"},
		{"refresh only", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"grant_types":["refresh_token"]}`, "invalid_client_metadata"},
		{"code grant with no code response", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"response_types":[]}`, "invalid_client_metadata"},
		{"secret basic", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"token_endpoint_auth_method":"client_secret_basic"}`, "invalid_client_metadata"},
		{"secret post", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"token_endpoint_auth_method":"client_secret_post"}`, "invalid_client_metadata"},
		{"private_key_jwt", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"token_endpoint_auth_method":"private_key_jwt"}`, "invalid_client_metadata"},
		{"a secret in the body", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"client_secret":"s"}`, "invalid_client_metadata"},
		{"jwks and jwks_uri", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"jwks":{"keys":[]},"jwks_uri":"https://a.example/j"}`, "invalid_client_metadata"},
		{"no scope this server has", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"scope":"admin"}`, "invalid_client_metadata"},
		{"a name that is not text", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"client_name":"a\u0000b"}`, "invalid_client_metadata"},
		{"a name over 100", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"client_name":"` + strings.Repeat("a", 101) + `"}`, "invalid_client_metadata"},
		{"application_type unknown", "application/json", `{"redirect_uris":["https://app.example.com/cb"],"application_type":"kiosk"}`, "invalid_client_metadata"},
	}
	for _, c := range cases {
		st, out, _ := r.do(t, "POST", "/register", c.ctype, c.body)
		if st != http.StatusBadRequest || out["error"] != c.code {
			t.Errorf("%s: %d %v, want 400 %s", c.name, st, out, c.code)
		}
	}
	if r.dynamic(t) != 0 {
		t.Errorf("%d clients were written by refused registrations", r.dynamic(t))
	}
	for _, ok := range []string{`{"redirect_uris":["http://127.0.0.1:8080/cb"]}`, `{"redirect_uris":["http://[::1]:8080/cb"],"application_type":"native"}`, `{"redirect_uris":["com.example.app:/cb"]}`,
		`{"redirect_uris":["https://app.example.com/cb"],"grant_types":["authorization_code"],"response_types":["code"],"token_endpoint_auth_method":"none"}`} {
		if st, out, _ := r.register(t, ok); st != 201 {
			t.Errorf("%s: %d %v", ok, st, out)
		}
	}
}

// RFC7591-1.2, D6: the row sees who asks: always a visitor, no actor and the kind unknown (z0 removes an Authorization header from a public route, so an
// initial access token cannot be carried: written non-support), and the record it would write: no trust, the agent ceiling, no owner.
func TestTheRowForARegistrationSeesAnAnonymousCaller_Spec_RFC7591_1_2(t *testing.T) {
	t.Parallel()
	person := `{"key":"person","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	r := newSeededRegRig(t, 100, 100, person)
	_, tok := r.person(t, "ann@example.com")
	headers := [][]string{nil, {"Authorization", "Bearer " + tok}, {"Authorization", "Bearer nonsense"}}
	for _, hdr := range headers {
		if c, out, _ := r.register(t, goodReg, hdr...); c != http.StatusForbidden || out["error"] != "access_denied" {
			t.Fatalf("a person-only row, %v: %d %v", hdr, c, out)
		}
	}
	// the row admits only what it was asked: a visitor (no actor, the kind unknown) creating a client with no trust, the agent ceiling, no owner
	seen := `{"key":"seen","anonymous":true,"when":{"all":[{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":true},` +
		`{"field":"$request.action","eq":"create"},{"field":"trusted","eq":false},{"field":"kind_ceiling","eq":"agent"},{"field":"source","eq":"dynamic"},` +
		`{"field":"created_by","eq":null},{"field":"token_endpoint_auth_method","eq":"none"}]},"then":{"effect":"allow"}}`
	r = newSeededRegRig(t, 100, 100, seen)
	_, tok = r.person(t, "ann@example.com")
	headers[1][1] = "Bearer " + tok
	var out map[string]any
	for _, hdr := range headers {
		var c int
		if c, out, _ = r.register(t, goodReg, hdr...); c != http.StatusCreated {
			t.Fatalf("an operator's row that allows anonymous registration, %v: %d %v", hdr, c, out)
		}
	}
	var owner *string
	if err := r.pool.QueryRow(context.Background(), `SELECT created_by FROM oauth_clients WHERE client_id = $1`, out["client_id"]).Scan(&owner); err != nil || owner != nil {
		t.Errorf("owner %v %v", owner, err)
	}
}

// RFC7591-5-5, ASVS V4.2.5: registrations are throttled per address and the number of dynamic clients is capped; a throttled or a full
// answer writes nothing.
func TestRegistrationsAreThrottledPerAddressAndCapped(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 2, 3, visitorRow)
	from := func(ip string) (int, map[string]any, http.Header) {
		return r.register(t, goodReg, "X-Forwarded-For", ip)
	}
	for range 2 {
		if c, _, _ := from("198.51.100.1"); c != 201 {
			t.Fatal(c)
		}
	}
	if c, out, h := from("198.51.100.1"); c != http.StatusTooManyRequests || out["error"] != "temporarily_unavailable" || h.Get("Retry-After") == "" {
		t.Errorf("the third from one address: %d %v %v", c, out, h)
	}
	if c, _, _ := from("198.51.100.2"); c != 201 { // another address has its own budget
		t.Errorf("another address: %d", c)
	}
	if c, out, _ := from("198.51.100.3"); c != 201 || r.dynamic(t) != 3 { // at the cap nobody has a consent: the oldest unused client goes, so a flood cannot keep this one out
		t.Errorf("at the cap: %d %v, %d clients", c, out, r.dynamic(t))
	}
}

// ASVS V4.2.5: the clients one address (an IPv6 /64, an IPv4 address) has made are limited too: past it that address's own oldest unused client goes, and
// the clients of another address are left. Spec MCP-auth-sec-20 (a farmed registration).
func TestOneAddressMayRegisterOnlySoManyClients(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 100, 100, visitorRow)
	r.m.SetRegistrationPerAddress(2)
	made := func(ip string) string {
		c, out, _ := r.register(t, goodReg, "X-Forwarded-For", ip)
		id, _ := out["client_id"].(string)
		if c != 201 {
			t.Fatalf("%s: %d %v", ip, c, out)
		}
		return id
	}
	friend := made("198.51.100.9")
	first := made("2001:db8:0:7::1")
	second := made("2001:db8:0:7::2") // the same /64
	third := made("2001:db8:0:7::3")
	has := func(id string) (n int) {
		if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if has(first) != 0 || has(second) != 1 || has(third) != 1 || has(friend) != 1 {
		t.Errorf("first %d, second %d, third %d, the other address's %d", has(first), has(second), has(third), has(friend))
	}
}

// RFC7592-all: no management: the answer has no registration_access_token and no registration_client_uri, and no route reads, changes or
// deletes a client by its id.
func TestThereIsNoRegistrationManagement_Spec_RFC7592(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 100, 100, visitorRow)
	c, out, _ := r.register(t, goodReg)
	if c != 201 || out["registration_access_token"] != nil || out["registration_client_uri"] != nil {
		t.Fatalf("%d %v", c, out)
	}
	id := s(out, "client_id")
	for _, m := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		for _, p := range []string{"/register/" + id, "/register"} {
			if c, _, _ := r.do(t, m, p, "application/json", goodReg); c < 400 {
				t.Errorf("%s %s: %d", m, p, c)
			}
		}
	}
	if r.dynamic(t) != 1 {
		t.Error("a client was changed or deleted")
	}
}

// A client that makes itself known never has the scope that makes keys: not in the answer and not in what is stored, whatever it asks for.
func TestAClientMadeByItselfNeverHasTheScopeThatMakesKeys(t *testing.T) {
	t.Parallel()
	r := newSeededRegRig(t, 100, 100, visitorRow)
	for _, scope := range []string{"", `,"scope":"notes:read identity:keys"`} {
		c, out, _ := r.register(t, `{"redirect_uris":["https://app.example.com/cb"],"client_name":"Notes"`+scope+`}`)
		if c != http.StatusCreated {
			t.Fatalf("%q: %d %v", scope, c, out)
		}
		var allowed string
		if err := r.pool.QueryRow(context.Background(), `SELECT allowed_scopes FROM oauth_clients WHERE client_id = $1`, s(out, "client_id")).Scan(&allowed); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(s(out, "scope"), "identity:keys") || strings.Contains(allowed, "identity:keys") || !strings.Contains(allowed, "notes:read") {
			t.Errorf("%q: the answer lists %q, the row %q", scope, s(out, "scope"), allowed)
		}
	}
}
