// The provider asked THROUGH the real policy engine: a z0 app with identity and core's decision tables, whose consent and client registration are rows of data
// (testdata/seed.json, decision tables), never Go. Needs PostgreSQL (Z0_TEST_PG, default
// 127.0.0.1:5464); the test fails when none answers.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

const (
	apiAudience = "https://api.example.com"
	appCallback = "https://app.example.com/cb"
	csrfCookie  = "__Host-z0_csrf"
	annMail     = "ann@example.com"
	bobMail     = "bob@example.com"
	userSecret  = "correct horse battery"
	// userHash is the argon2id hash of userSecret (the module's parameters), so a test makes a user with a password without a sign-up.
	userHash = "$argon2id$v=19$m=19456,t=2,p=1$lIr7li3o1NSjFaFh/3gIjQ$vd7Og4qayqw+Y4leCBO6lTUnIHkJgPLDr4pEZoXgXxo"
)

// kindField is the hidden field of the consent page that names the kind it shows; the form posts it back.
var kindField = regexp.MustCompile(`name="kind" value="([^"]*)"`)

// markField is the one that names what the client was when the page was shown.
var markField = regexp.MustCompile(`name="mark" value="([^"]*)"`)

// TestMain prints the DDL of the app's tables when the test binary is run as `ddl` (the way the outbox example makes its database): the
// app's, the provider module's (its Private tables come with its plugin) and the module's SQL file after them.
func TestMain(m *testing.M) {
	if os.Getenv("IDENTITY_EXAMPLE_DDL") != "" {
		schemas, opts, err := engine("testdata/seed.json")
		if err != nil {
			panic(err)
		}
		lazy, err := pgxpool.New(context.Background(), "") // ddl reads the declarations only: the pool never connects
		if err != nil {
			panic(err)
		}
		mod, err := identity.New(context.Background(), lazy, identity.Config{Prefix: "/auth", Resource: apiAudience, Issuer: "http://localhost"})
		if err != nil {
			panic(err)
		}
		z0.Run(schemas, append([]z0.Option{mod.Plugin()}, opts...)...) // exits
	}
	os.Exit(pgtest.Run(m))
}

// engine is the example's resources and those of the decision tables, with the options of the engine: the first start puts the tables of the
// file seed in force.
func engine(seed string) ([]z0.Interface, []z0.Option, error) {
	tables, err := os.ReadFile(seed)
	if err != nil {
		return nil, nil, err
	}
	return []z0.Interface{User{}, identity.OAuthClient{}, identity.OAuthClientSecret{}, identity.OAuthGrant{}, identity.APIKey{}, identity.Invitation{}, identity.SigningKey{}, identity.Session{}, identity.LoginIdentity{}, identity.ClientMetadata{}}, // the module's two tables with no resource route are not in the catalogue
		[]z0.Option{z0.WithSeed(tables)}, nil
}

// newDatabase makes a database of its own with the tables of the app (the example's, the decision tables) and the identity module's SQL, and returns a pool on it.
func newDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("no PostgreSQL at %s: %v", dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "z0_idpolicy_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(ctx)
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "IDENTITY_EXAMPLE_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		t.Fatalf("the ddl of the app: %v", err)
	}
	if _, err := pool.Exec(ctx, string(ddl)); err != nil { // the module's SQL file is in it, after the tables
		t.Fatalf("apply the ddl: %v", err)
	}
	return pool
}

// rig is a z0 app with the identity provider on and the policy engine in force, over a database of its own.
type rig struct {
	t    *testing.T
	pool *pgxpool.Pool
	h    http.Handler
	m    *identity.Identity
}

// newRig starts the app. The tables in force are those of testdata/seed.json after edit changed the list (nil: as it is).
func newRig(t *testing.T, edit func(tables []any) []any) *rig {
	t.Helper()
	return newRigScopes(t, edit, "notes:read", "notes:list")
}

// newRigScopes is newRig with the scopes the provider advertises.
func newRigScopes(t *testing.T, edit func(tables []any) []any, scopes ...string) *rig {
	t.Helper()
	pool := newDatabase(t)
	raw, err := os.ReadFile("testdata/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	var tables []any
	if err := json.Unmarshal(raw, &tables); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		tables = edit(tables)
	}
	raw, _ = json.Marshal(tables)
	seed := filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(seed, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	ctx := context.Background()
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: apiAudience, Issuer: "http://localhost"}, identity.WithScopes(scopes...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	schemas, engineOpts, err := engine(seed)
	if err != nil {
		t.Fatal(err)
	}
	opts := append([]z0.Option{m.Plugin()}, engineOpts...)
	opts = append(opts, z0.WithPool(pool), z0.WithAuth(apiAudience, m.Verify, m.Issuer()), z0.WithKeyEncryptionKey(kek)) // the app's key seals the signing keys and the second factors
	app, err := z0.New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	r := &rig{t: t, pool: pool, h: app, m: m}
	for _, mail := range []string{annMail, bobMail} {
		a, err := m.CreateUser(app.Context(ctx), mail, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO password (user_id, hash, changed_at) VALUES ($1, $2, now())`, a.ID, userHash); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// No row of the seed grants rights to an actor name: a person whose actor is the string cli (an outside subject, anyone) patches no client of
// another person (the one row for it is admin-writes-clients); the admin the seed names does. (A create is open to any person by `register`.)
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAPersonNamedCliPatchesNoClient(t *testing.T) {
	r := newRig(t, nil)
	app := r.h.(*z0.App)
	as := func(actor string, fn func(tx z0.Tx) error) error {
		return z0.Do(app.Context(context.Background()), z0.As(z0.Principal{Actor: actor, Kind: z0.KindPerson}), fn)
	}
	err := as("someone", func(tx z0.Tx) error {
		_, e := tx.Create("oauth_client", map[string]any{"name": "c", "redirect_uris": []any{appCallback}, "allowed_scopes": "notes:read", "kind_ceiling": "agent", "token_endpoint_auth_method": "none", "pkce_required": true, "trusted": false, "signup_mode": "closed"})
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	patch := func(tx z0.Tx) error {
		_, e := tx.Patch("oauth_client", id, map[string]any{"name": "renamed"})
		return e
	}
	if err := as("cli", patch); !errors.Is(err, z0.ErrNotFound) && !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a person named cli patches a client of another: %v, want a refusal", err)
	}
	if err := as("00000000-0000-4000-8000-0000000000ad", patch); err != nil {
		t.Errorf("the admin of the seed patches a client: %v", err)
	}
}

func (r *rig) serve(req *http.Request) *httptest.ResponseRecorder {
	req.Host = "localhost"
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w
}

// api is a JSON call with a bearer token ("" for none).
func (r *rig) api(token, method, path, body string) (int, string) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := r.serve(req)
	return w.Code, w.Body.String()
}

// login is the API login: an access token of the person.
func (r *rig) login(email string) string {
	r.t.Helper()
	st, body := r.api("", "POST", "/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, email, userSecret))
	var out struct {
		Access string `json:"access_token"`
	}
	if st != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Access == "" {
		r.t.Fatalf("login of %s: %d %s", email, st, body)
	}
	return out.Access
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// browser keeps cookies and goes through the app, not through the module alone: the consent question is put to the engine of the app.
type browser struct {
	r       *rig
	cookies map[string]string
}

func (r *rig) browser() *browser { return &browser{r, map[string]string{}} }

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := b.r.serve(req)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return w
}

func pkcePair() (verifier, challenge string) {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	d := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(d[:])
}

// walk is the round trip of a person at the authorization endpoint: login, then the consent page when it is shown, answered "approve". It
// returns the code ("" when none was issued), whether the consent page was shown, and the last answer.
func (b *browser) walk(email, clientID, challenge string) (code string, shown bool, last *httptest.ResponseRecorder) {
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {appCallback}, "state": {"st-1"}, "scope": {"notes:read"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	w := b.do("GET", "/authorize?"+q.Encode(), nil)
	for range 6 {
		loc := w.Header().Get("Location")
		u, _ := url.Parse(loc)
		switch {
		case strings.HasPrefix(loc, "/login"):
			b.do("GET", loc, nil)
			w = b.do("POST", "/login", url.Values{"request": {u.Query().Get("request")}, "csrf": {b.cookies[csrfCookie]}, "username": {email}, "password": {userSecret}})
		case strings.HasPrefix(loc, "/consent"):
			shown = true
			page := b.do("GET", loc, nil)
			switch page.Code {
			case http.StatusOK:
				w = b.do("POST", "/consent", url.Values{"request": {u.Query().Get("request")}, "csrf": {b.cookies[csrfCookie]}, "decision": {"approve"}, "kind": {kindField.FindStringSubmatch(page.Body.String())[1]}, "mark": {markField.FindStringSubmatch(page.Body.String())[1]}})
			case http.StatusSeeOther: // a trusted client has no page: the answer is already the redirect
				shown = false
				w = page
			default:
				return "", shown, page
			}
		case strings.HasPrefix(loc, "/"):
			w = b.do("GET", loc, nil)
		default:
			if u != nil {
				code = u.Query().Get("code")
			}
			return code, shown, w
		}
	}
	return "", shown, w
}

// redeem exchanges the code at the token endpoint as a public client.
func (b *browser) redeem(clientID, code, verifier string) (int, map[string]any) {
	w := b.do("POST", "/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {appCallback}, "code_verifier": {verifier}, "client_id": {clientID}})
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// operatorClient makes a static client by SQL, as an app's deploy would (the API may not set a person ceiling or trusted).
func (r *rig) operatorClient(name, ceiling string, trusted bool) string {
	r.t.Helper()
	var b [12]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	if _, err := r.pool.Exec(context.Background(), `INSERT INTO oauth_clients (id, version, created_at, updated_at, created_by, created_kind, client_id, name, redirect_uris, post_logout_redirect_uris,
		allowed_scopes, kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source)
		VALUES (gen_random_uuid(), 1, now(), now(), 'cli', 'person', $1, $2, jsonb_build_array($3::text), '[]', 'notes:read notes:list', $4, 'none', true, $5, 'static')`,
		id, name, appCallback, ceiling, trusted); err != nil {
		r.t.Fatal(err)
	}
	return id
}

// apiClient registers a client by the API as the person with this token.
func (r *rig) apiClient(token, name, ceiling string) (int, string, string) {
	r.t.Helper()
	body := fmt.Sprintf(`{"name":%q,"redirect_uris":[%q],"allowed_scopes":"notes:read notes:list","kind_ceiling":%q,"signup_mode":"closed"}`, name, appCallback, ceiling)
	st, out := r.api(token, "POST", "/oauth_clients", body)
	var rec struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal([]byte(out), &rec)
	return st, out, rec.ClientID
}

// outcome runs the whole round trip for a client and says what the provider did: the consent page, the code, the grant, the token.
type outcome struct {
	shown            bool
	code             bool
	grants, codeRows int
	tokenKind, via   string
	redeemStatus     int
	location         string
	accessRows       int
}

func (r *rig) try(email, clientID string) outcome {
	r.t.Helper()
	verifier, challenge := pkcePair()
	b := r.browser()
	code, shown, last := b.walk(email, clientID, challenge)
	o := outcome{shown: shown, code: code != "", location: last.Header().Get("Location")}
	o.grants = r.count(`SELECT count(*) FROM oauth_grants WHERE client_id = $1`, clientID)
	o.codeRows = r.count(`SELECT count(*) FROM token WHERE kind ='code' AND client_id = $1`, clientID)
	if code != "" {
		o.redeemStatus, _ = b.redeem(clientID, code, verifier)
		o.accessRows = r.count(`SELECT count(*) FROM token WHERE kind ='access' AND client_id = $1`, clientID)
		_ = r.pool.QueryRow(context.Background(), `SELECT principal_kind, coalesce(via, '') FROM token WHERE kind ='access' AND client_id = $1 LIMIT 1`, clientID).Scan(&o.tokenKind, &o.via)
	}
	return o
}

// TestClientRegistrationIsJudgedByTheClientsRowsLikeAnyRequest: the clients example rows say who registers a client and with what ceiling; a
// person may make one for themselves with a ceiling of agent, never a person ceiling or a trusted one (the operator-only fields), and nobody
// reads or changes the client of another.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestClientRegistrationIsJudgedByTheClientsRowsLikeAnyRequest(t *testing.T) {
	r := newRig(t, nil)
	ann, bob := r.login(annMail), r.login(bobMail)
	if st, out := r.api("", "POST", "/oauth_clients", `{"name":"x"}`); st != 401 && st != 403 {
		t.Errorf("no token registers a client: %d %s", st, out)
	}
	st, out, id := r.apiClient(ann, "Ann's agent app", "agent")
	if st != 201 || id == "" {
		t.Fatalf("a person registers a client with a ceiling of agent: %d %s", st, out)
	}
	var owner string
	if err := r.pool.QueryRow(context.Background(), `SELECT created_by FROM oauth_clients WHERE client_id = $1`, id).Scan(&owner); err != nil || owner == "" {
		t.Errorf("the client records who made it: %q %v", owner, err)
	}
	if st, out, _ := r.apiClient(ann, "Elevated", "person"); st != 403 {
		t.Errorf("a person ceiling is refused by the rows: %d %s", st, out)
	}
	st, out = r.api(ann, "POST", "/oauth_clients", fmt.Sprintf(`{"name":"Trusted","redirect_uris":[%q],"allowed_scopes":"notes:read","kind_ceiling":"agent","trusted":true,"signup_mode":"closed"}`, appCallback))
	if st != 403 {
		t.Errorf("trusted is refused by the rows: %d %s", st, out)
	}
	if n := r.count(`SELECT count(*) FROM oauth_clients WHERE name IN ('Elevated', 'Trusted')`); n != 0 {
		t.Errorf("a refused registration left %d rows", n)
	}
	if st, out := r.api(ann, "GET", "/oauth_clients/"+rowID(r, id), ""); st != 200 {
		t.Errorf("the owner reads the client: %d %s", st, out)
	}
	// the row client-names lets any person get the name, the client id and the source of a client, and nothing else of it
	if st, out := r.api(bob, "GET", "/oauth_clients/"+rowID(r, id), ""); st != 200 || !strings.Contains(out, `"name"`) || strings.Contains(out, "redirect_uris") || strings.Contains(out, "allowed_scopes") {
		t.Errorf("another person reads the client: %d %s", st, out)
	}
	if st, out := r.api(bob, "PATCH", "/oauth_clients/"+rowID(r, id), `{"name":"mine now"}`); st == 200 {
		t.Errorf("another person changes the client: %d %s", st, out)
	}
}

// TestARegistrantCannotOpenSignup: the sign-up mode of a client is the admin's to pick. The shipped row `register` admits a create whose signup_mode is
// closed and no other, so a person (or an agent) cannot make a client through which anyone may sign up; the admin the row admin-writes-clients names can.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestARegistrantCannotOpenSignup(t *testing.T) {
	r := newRig(t, nil)
	if _, err := r.pool.Exec(context.Background(), `WITH p AS (UPDATE password SET user_id = $1::uuid WHERE user_id = (SELECT id FROM users WHERE email = $2)) UPDATE users SET id = $1::uuid WHERE email = $2`, adminID, bobMail); err != nil {
		t.Fatal(err)
	}
	ann, admin := r.login(annMail), r.login(bobMail)
	create := func(token, mode string) (int, string) {
		return r.api(token, "POST", "/oauth_clients", fmt.Sprintf(`{"name":"mode-%s","redirect_uris":[%q],"allowed_scopes":"notes:read","kind_ceiling":"agent","signup_mode":%q}`, mode, appCallback, mode))
	}
	for _, mode := range []string{"open", "invitation_only"} {
		if st, out := create(ann, mode); st != 403 {
			t.Errorf("a person creates a client with the mode %s: %d %s, want 403", mode, st, out)
		}
	}
	if n := r.count(`SELECT count(*) FROM oauth_clients WHERE signup_mode IN ('open', 'invitation_only')`); n != 0 {
		t.Errorf("a refused create left %d clients that admit a sign-up", n)
	}
	if st, out := create(ann, "closed"); st != 201 {
		t.Errorf("a person creates a closed client: %d %s, want 201", st, out)
	}
	if st, out := create(admin, "open"); st != 201 {
		t.Errorf("the admin creates an open client: %d %s, want 201", st, out)
	}
	if n := r.count(`SELECT count(*) FROM oauth_clients WHERE signup_mode = 'open'`); n != 1 {
		t.Errorf("%d open clients, want the admin's one", n)
	}
	// a patch of the person's own client may not open it either: own-change lists no signup in its fields
	st, out, id := r.apiClient(ann, "Ann's closed app", "agent")
	if st != 201 {
		t.Fatalf("register: %d %s", st, out)
	}
	req := httptest.NewRequest("GET", "/oauth_clients/"+rowID(r, id), nil)
	req.Header.Set("Authorization", "Bearer "+ann)
	etag := r.serve(req).Header().Get("ETag")
	req = httptest.NewRequest("PATCH", "/oauth_clients/"+rowID(r, id), strings.NewReader(`{"signup_mode":"open"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ann)
	req.Header.Set("If-Match", etag)
	if w := r.serve(req); w.Code < 400 {
		t.Errorf("an owner opens their own client: %d %s", w.Code, w.Body.String())
	}
}

func rowID(r *rig, clientID string) (id string) {
	r.t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, clientID).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

// TestConsentIsAskedOfTheEngineAndItsRowsDecide walks the code grant for each kind of client against the consent example rows: a person
// consents (kind person), an agent client within its ceiling consents as an agent, a client whose ceiling is service is asked as a service and
// the shipped rows have none for it, so it is closed: no grant, no code. A trusted client skips the page and still asks.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestConsentIsAskedOfTheEngineAndItsRowsDecide(t *testing.T) {
	r := newRig(t, nil)
	ann := r.login(annMail)
	st, out, agentApp := r.apiClient(ann, "Agent app", "agent")
	if st != 201 {
		t.Fatalf("register: %d %s", st, out)
	}
	cases := []struct {
		name, client       string
		wantCode, wantPage bool
		wantKind           string
	}{
		{"a person ceiling: the person consents", r.operatorClient("Person app", "person", false), true, true, "person"},
		{"an agent ceiling: asked as an agent, within it", agentApp, true, true, "agent"},
		{"a service ceiling: asked as a service, closed", r.operatorClient("Service app", "service", false), false, true, ""},
		{"a trusted client skips the page", r.operatorClient("First party", "person", true), true, false, "person"},
		{"a trusted client still asks: a service ceiling is closed (it has the page, and approving it gives nothing)", r.operatorClient("First party service", "service", true), false, true, ""},
	}
	for _, c := range cases {
		o := r.try(annMail, c.client)
		if o.code != c.wantCode || o.shown != c.wantPage {
			t.Errorf("%s: code %v page %v, want code %v page %v (%s)", c.name, o.code, o.shown, c.wantCode, c.wantPage, o.location)
		}
		if c.wantCode {
			if o.grants != 1 || o.codeRows != 1 || o.redeemStatus != 200 || o.tokenKind != c.wantKind || o.via != c.client {
				t.Errorf("%s: %+v, want a grant, a code, a token of kind %s via the client", c.name, o, c.wantKind)
			}
			continue
		}
		if o.grants != 0 || o.codeRows != 0 || o.accessRows != 0 || strings.Contains(o.location, "code=") {
			t.Errorf("%s: a refused consent left %+v", c.name, o)
		}
	}
}

// TestTheConsentQuestionIsAskedAsTheLowerOfTheSessionKindAndTheCeiling cuts one row at a time from the consent example rows: with no person row a client
// of ceiling person is closed (it is asked as a person) while a client of ceiling agent still gets its grant (asked as an agent, by the agent
// row); with no agent row it is the other way round.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheConsentQuestionIsAskedAsTheLowerOfTheSessionKindAndTheCeiling(t *testing.T) {
	without := func(row string) func([]any) []any {
		return func(tables []any) []any {
			for _, e := range tables {
				if e := e.(map[string]any); e["name"] == "consent-oauth_grant" {
					tb := e["table"].(map[string]any)
					tb["rows"] = slices.DeleteFunc(tb["rows"].([]any), func(x any) bool { return x.(map[string]any)["key"] == row })
				}
			}
			return tables
		}
	}
	for _, c := range []struct{ cut, closed, open string }{
		{"person-consents", "person", "agent"},
		{"agent-consents", "agent", "person"},
	} {
		r := newRig(t, without(c.cut))
		if o := r.try(annMail, r.operatorClient("closed", c.closed, false)); o.code || o.grants != 0 || o.codeRows != 0 {
			t.Errorf("without %s a client of ceiling %s is refused: %+v", c.cut, c.closed, o)
		}
		if o := r.try(annMail, r.operatorClient("open", c.open, false)); !o.code || o.grants != 1 || o.tokenKind != c.open {
			t.Errorf("without %s a client of ceiling %s is allowed: %+v", c.cut, c.open, o)
		}
	}
}

// TestWithNoRuleForGrantsEveryConsentIsRefused: a policy whose table of the grants has no row for a consent closes them (and a trusted client
// does not open them). The row of the module's own delete stays: a provider's app does not start without it (docs/identity.md "The rows the
// module needs").
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestWithNoRuleForGrantsEveryConsentIsRefused(t *testing.T) {
	r := newRig(t, func(tables []any) []any {
		for _, e := range tables {
			if e := e.(map[string]any); e["name"] == "consent-oauth_grant" {
				tb := e["table"].(map[string]any)
				tb["rows"] = slices.DeleteFunc(tb["rows"].([]any), func(x any) bool { return x.(map[string]any)["key"] != "module-ends-grants" })
			}
		}
		return tables
	})
	for _, c := range []struct {
		name    string
		trusted bool
	}{{"asking", false}, {"trusted", true}} {
		if o := r.try(annMail, r.operatorClient(c.name, "person", c.trusted)); o.code || o.grants != 0 || o.codeRows != 0 || o.accessRows != 0 {
			t.Errorf("%s client with no rule for the grants: %+v", c.name, o)
		}
	}
	if n := r.count(`SELECT count(*) FROM oauth_grants`); n != 0 {
		t.Errorf("%d grants without a rule", n)
	}
}

// adminID is the person the shipped row admin-ends-grants names.
const adminID = "00000000-0000-4000-8000-0000000000ad"

// TestAPersonsDeleteOfTheirClientEndsEveryGrantOnlyWithTheRowThatLetsThem: the delete of a client ends every live grant of it as inner writes judged by the
// rows of the grants, whoever's they are (a row cannot say "asked by the delete of a client", and the client is already deleted when the grants end, so no
// row can ask whose client it was). The owner who is no admin, and an admin of an app whose rows lack admin-ends-grants, fail loudly and leave the client,
// its grants and its tokens; the owner the shipped row names ends them all.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAPersonsDeleteOfTheirClientEndsEveryGrantOnlyWithTheRowThatLetsThem(t *testing.T) {
	admin := false
	deleteClient := func(r *rig, token, row string) (int, string) { // a write needs the ETag of the record, read by the owner
		req := httptest.NewRequest("GET", "/oauth_clients/"+row, nil)
		req.Header.Set("Authorization", "Bearer "+r.login(annMail))
		etag := r.serve(req).Header().Get("ETag")
		req = httptest.NewRequest("DELETE", "/oauth_clients/"+row, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("If-Match", etag)
		w := r.serve(req)
		return w.Code, w.Body.String()
	}
	setup := func(edit func([]any) []any) (r *rig, ann, row, id string) {
		r = newRig(t, edit)
		if admin { // ann is the person the row names
			if _, err := r.pool.Exec(context.Background(), `WITH p AS (UPDATE password SET user_id = $1::uuid WHERE user_id = (SELECT id FROM users WHERE email = $2)) UPDATE users SET id = $1::uuid WHERE email = $2`, adminID, annMail); err != nil {
				t.Fatal(err)
			}
		}
		ann = r.login(annMail)
		st, out, id := r.apiClient(ann, "Ann's app", "agent")
		if st != 201 {
			t.Fatalf("register: %d %s", st, out)
		}
		for _, mail := range []string{annMail, bobMail} {
			if o := r.try(mail, id); !o.code || o.grants == 0 {
				t.Fatalf("%s consents: %+v", mail, o)
			}
		}
		if n := r.count(`SELECT count(*) FROM oauth_grants WHERE client_id = $1 AND deleted_at IS NULL`, id); n != 2 {
			t.Fatalf("%d live grants, want 2 (ann's and bob's)", n)
		}
		return r, ann, rowID(r, id), id
	}
	live := func(r *rig, id string) (clients, grants, tokens int) {
		return r.count(`SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL`, id),
			r.count(`SELECT count(*) FROM oauth_grants WHERE client_id = $1 AND deleted_at IS NULL AND revoked_at IS NULL`, id),
			r.count(`SELECT count(*) FROM token WHERE client_id = $1 AND deleted_at IS NULL`, id)
	}

	withoutTheRow := func(tables []any) []any {
		for _, e := range tables {
			if e := e.(map[string]any); e["name"] == "consent-oauth_grant" {
				tb := e["table"].(map[string]any)
				tb["rows"] = slices.DeleteFunc(tb["rows"].([]any), func(x any) bool { return x.(map[string]any)["key"] == "admin-ends-grants" })
			}
		}
		return tables
	}
	refused := func(what string, edit func([]any) []any, isAdmin bool) {
		admin = isAdmin
		r, ann, row, id := setup(edit)
		_, _, tokens := live(r, id)
		if st, out := deleteClient(r, ann, row); st < 400 || st == 428 {
			t.Errorf("%s: a person's delete of a client that has another person's grant: %d %s", what, st, out)
		}
		if c, g, k := live(r, id); c != 1 || g != 2 || k != tokens {
			t.Errorf("%s: a refused delete left %d clients, %d grants, %d tokens live; want 1, 2, %d", what, c, g, k, tokens)
		}
	}
	refused("the owner is no admin", nil, false)
	refused("the rows lack admin-ends-grants", withoutTheRow, true)

	admin = true
	r, ann, row, id := setup(nil)
	if st, out := deleteClient(r, r.login(bobMail), row); st != 403 { // bob gets the name of any client (the row client-names) but no row lets him delete it
		t.Errorf("a person who is not the owner deletes the client: %d %s", st, out)
	}
	if c, g, _ := live(r, id); c != 1 || g != 2 {
		t.Errorf("another person's delete left %d clients, %d grants live; want 1, 2", c, g)
	}
	if st, out := deleteClient(r, ann, row); st != 204 {
		t.Fatalf("with the shipped rows the admin who owns the client deletes it: %d %s", st, out)
	}
	if c, g, k := live(r, id); c != 0 || g != 0 || k != 0 {
		t.Errorf("the delete left %d clients, %d grants, %d tokens live", c, g, k)
	}
}
