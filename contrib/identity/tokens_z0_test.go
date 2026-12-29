// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

// Note is a resource whose rows (noteRows) decide on Principal.Scopes as they are: z0 carries the scopes, the rows check them.
type Note struct{ z0.Schema }

func (Note) Scopes() []string { return []string{"notes:write"} } // no operation of the resource names it, and the tables of these tests do

func (Note) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }

// Hook is the test's double: it records who writes each note (seen).
func (Note) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		n, _ := rec["name"].(string)
		if p, ok := z0.PrincipalFrom(ctx); ok && n != "" && req.Op == z0.OpCreate { // who wrote, by the name of the note (see TestKindOfAToken)
			seen.Store(n, string(p.Kind)+"|"+p.Via+"|"+p.Actor)
		}
		return nil
	}
}

// seen is who wrote each note: "kind|via|actor", by the name of the note.
var seen sync.Map

// makeRoute is POST /mk?email=<address>, a route of the application that makes that user with CreateUser in the context of the request (a handler's
// context, with the principal of its token), as the application's own code does; mod is the module of the rig, given once the rig is built. It answers
// 201, or 409 for an address a user has, 403 for a refusal of the rows.
func makeRoute(mod *atomic.Pointer[identity.Identity]) z0.Option {
	return z0.WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != "/mk" {
				next.ServeHTTP(w, req)
				return
			}
			switch _, err := mod.Load().CreateUser(req.Context(), req.URL.Query().Get("email"), false); {
			case err == nil:
				w.WriteHeader(http.StatusCreated)
			case errors.Is(err, identity.ErrEmailTaken):
				w.WriteHeader(http.StatusConflict)
			case errors.Is(err, z0.ErrForbidden):
				w.WriteHeader(http.StatusForbidden)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		})
	})
}

type tokRig struct {
	control *pgxpool.Pool
	pool    *pgxpool.Pool
	m       *identity.Identity
	app     *z0.App // the app of srv: app.Context is what a module's code outside a request gives to z0.Do
	srv     *httptest.Server
	hook    atomic.Value // func(): runs after the Verifier accepted a token
	kind    atomic.Value // z0.Kind: when set, the Verifier lowers every token to it (an app's own wrapper that narrows a login)
	edit    atomic.Value // func(z0.Principal) z0.Principal: when set, the Verifier hands the Principal on through it (a verifier of another issuer)
	say     func(bool)   // policyRig's: the grants' rows say yes or no
	// foreign is a z0.Verifier tried when the module says the token is not its own (the Linked verifier of another provider: its ID token as a bearer)
	foreign atomic.Value
	// signupClient is the client_id of the one static client with the mode open that a rig with the provider (Config.Issuer) makes: its signup
	// and accept helpers send it as client_id unless the body names one (a provider's sign-up goes through a client, and the global switch is gone).
	signupClient string
}

// rigClientID is the client_id of the open client a rig with the provider makes.
const rigClientID = "rig-signup-open"

// addModeClient inserts a static client with the sign-up mode given ("" is none, NULL: a registered client's) as WithClients writes one, with no
// row of the app needed. It makes a client to sign up or accept through; a test of the client's own writes goes through the API.
func addModeClient(t *testing.T, pool *pgxpool.Pool, id, mode string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO oauth_clients (id, version, created_at, updated_at, client_id, name, redirect_uris, allowed_scopes, kind_ceiling,
		token_endpoint_auth_method, pkce_required, trusted, source, signup_mode) VALUES (gen_random_uuid(), 1, now(), now(), $1, 'Rig client', '["https://app.example.com/cb"]'::jsonb, '', 'agent', 'none', true, false, 'static', nullif($2, ''))`, id, mode); err != nil {
		t.Fatal(err)
	}
}

// withClientID is the JSON body with client_id added when it names none; a body that is not a JSON object stays as it is.
func withClientID(body, id string) string {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil || m == nil {
		return body
	}
	if _, named := m["client_id"]; !named {
		m["client_id"] = id
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func newTokRig(t *testing.T, opts ...identity.Option) *tokRig { return newMailRig(t, nil, opts...) }

// newMailRig is newTokRig with the mail plugin, its Transport the send given.
func newMailRig(t *testing.T, send mail.Transport, opts ...identity.Option) *tokRig {
	return newCfgRig(t, nil, send, opts...)
}

// newCfgRig is newMailRig with a change of the Config.
func newCfgRig(t *testing.T, edit func(*identity.Config), send mail.Transport, opts ...identity.Option) *tokRig {
	return newAppRig(t, edit, send, nil, opts...)
}

// newAppRig is newCfgRig with options of the app too (a WithRules source of a test); nil gets the rows of ownRules.
func newAppRig(t *testing.T, edit func(*identity.Config), send mail.Transport, appOpts []z0.Option, opts ...identity.Option) *tokRig {
	t.Helper()
	return newTracedRig(t, nil, edit, send, appOpts, opts...)
}

// newTracedRig is newAppRig on a pool whose statements tr sees (nil: none).
func newTracedRig(t *testing.T, tr pgx.QueryTracer, edit func(*identity.Config), send mail.Transport, appOpts []z0.Option, opts ...identity.Option) *tokRig {
	t.Helper()
	return buildRig(t, rigSpec{tr: tr, edit: edit, send: send, app: appOpts, opts: opts})
}

// ownRouteAction is the action of the user each OLD route of the account stands for (method and path of the route before the overrides): POST
// /auth/password and /auth/email, then POST /auth/mfa/totp, /auth/mfa/totp/confirm, /auth/mfa/recovery and DELETE /auth/mfa.
var ownRouteAction = map[string]string{
	"POST /auth/password":         "change_password",
	"POST /auth/email":            "request_email_change",
	"POST /auth/mfa/totp":         "enrol_authenticator",
	"POST /auth/mfa/totp/confirm": "confirm_authenticator",
	"POST /auth/mfa/recovery":     "regenerate_recovery_codes",
	"DELETE /auth/mfa":            "remove_authenticator",
}

// ownRoute is the SHIM of the tests written for the routes of ownRouteAction, before they became the overrides POST /users/{id}/<action>: it maps the old method and path to the new ones, with the id read from the token's own row (an access token's actor, else the nil uuid:
// a key, a refresh token and no token are refused before the id is read, 403 or 401, as the old test wanted). A test that is about the route itself
// (its path, method, operationId, a 404 or a 405) calls the new path and never goes through this.
func (r *tokRig) ownRoute(t *testing.T, method, path, token string) (string, string) {
	t.Helper()
	action, ok := ownRouteAction[method+" "+path]
	if !ok {
		return method, path
	}
	return "POST", "/users/" + r.tokenUser(t, token) + "/" + action
}

// tokenUser is the user an access token is of (its actor), else the nil uuid.
func (r *tokRig) tokenUser(t *testing.T, token string) string {
	t.Helper()
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT coalesce((SELECT actor_id::text FROM token WHERE digest = $1), '00000000-0000-0000-0000-000000000000')`, z0.DigestOf(token)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (r *tokRig) do(t *testing.T, method, path, token, body string, hdr ...string) (int, map[string]any, http.Header) {
	t.Helper()
	method, path = r.ownRoute(t, method, path, token)
	if method == "DELETE" && strings.HasPrefix(path, "/sessions/") && !slices.Contains(hdr, "If-Match") { // a core delete wants the ETag of the record: read it first, as a client does
		_, _, h := r.do(t, "GET", path, token, "")
		hdr = append(hdr, "If-Match", cmp.Or(h.Get("ETag"), `"1"`))
	}
	if r.signupClient != "" && (path == "/auth/signup" || path == "/auth/invitations/accept") {
		body = withClientID(body, r.signupClient)
	}
	req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if slices.Contains([]string{"/token", "/revoke"}, path) || strings.HasPrefix(path, "/auth/token") || strings.HasPrefix(path, "/auth/revoke") {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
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
	if out == nil {
		out = map[string]any{"_raw": string(b)}
	}
	return res.StatusCode, out, res.Header
}

// user makes a verified user with a password and returns its id and the answer of its login.
func (r *tokRig) user(t *testing.T, email string) (string, map[string]any) {
	t.Helper()
	ctx := context.Background()
	if c, b, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"`+email+`","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c, b)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE users SET email_verified_at = now() WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := r.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	c, tk, _ := r.do(t, "POST", "/auth/login", "", `{"email":"`+email+`","password":"correct horse battery"}`)
	if c != 200 {
		t.Fatal(c, tk)
	}
	return id, tk
}

func (r *tokRig) count(t *testing.T, q string) (n int) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func s(m map[string]any, k string) string { v, _ := m[k].(string); return v }

// mint creates a key through core's POST /api_keys. A body with scopes or audience as arrays (the old shape of the mint) is turned to the strings the
// resource has, and the key core shows once (the member digest) is copied to "key", where the tests read it.
func (r *tokRig) mint(t *testing.T, token, body string, want int) map[string]any {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/api_keys", token, oldKeyBody(body))
	if c != want {
		t.Fatalf("mint %s: %d %v, want %d", body, c, out, want)
	}
	if d, ok := out["digest"].(string); ok {
		out["key"] = d
	}
	return out
}

// oldKeyBody turns the arrays scopes and audience of a mint's body to the strings of the resource, separated by spaces; any other body is as it is.
func oldKeyBody(body string) string {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		return body
	}
	for _, k := range []string{"scopes", "audience"} {
		if l, ok := m[k].([]any); ok {
			parts := make([]string, len(l))
			for i, v := range l {
				parts[i], _ = v.(string)
			}
			m[k] = strings.Join(parts, " ")
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// A key as the Bearer token of a real app, end to end: the scopes of the key are the scopes a Rule reads, the audience decides /mcp,
// and the key is listed without itself.
func TestKeyAsBearerEndToEnd(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	id, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	if c, _, _ := r.do(t, "POST", "/notes", acc, `{"name":"a"}`); c != 201 {
		t.Fatalf("the login token writes a note: %d", c)
	}
	api := r.mint(t, acc, `{"name":"reader","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201)
	both := r.mint(t, acc, `{"name":"mcp","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`","`+resource+`/mcp"]}`, 201)
	key := s(api, "key")
	if !strings.HasPrefix(key, "z0k_") || len(key) != 47 || s(api, "prefix") != key[:10] || api["name"] != "reader" {
		t.Fatalf("the answer: %v", api)
	}
	if c, out, _ := r.do(t, "GET", "/notes", key, ""); c != 200 {
		t.Errorf("a key reads: %d %v", c, out)
	}
	c, out, hdr := r.do(t, "POST", "/notes", key, `{"name":"b"}`)
	if c != 403 || out["code"] != "insufficient_scope" { // a key is held to the scopes of its minter's choice: a create needs notes:create
		t.Errorf("a read key writes: %d %v %v", c, out, hdr)
	}
	if c, _, _ := r.do(t, "GET", "/mcp", key, ""); c != 401 {
		t.Errorf("a key for the API on /mcp: %d", c)
	}
	// a key as the minter: refused; a refresh token as Bearer: refused
	r.mint(t, key, `{"name":"x","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 403)
	// even a key that holds every scope of the keys makes no key
	powerful := s(r.mint(t, acc, `{"name":"p","kind":"agent","scopes":["api_keys:read","api_keys:list","api_keys:update","api_keys:patch","api_keys:delete"],"audience":["`+resource+`"]}`, 201), "key")
	r.mint(t, powerful, `{"name":"x","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 403)
	var n int
	if _ = r.pool.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE name = 'x'`).Scan(&n); n != 0 {
		t.Errorf("a key made a key")
	}
	if c, _, _ := r.do(t, "GET", "/notes", s(tk, "refresh_token"), ""); c != 401 {
		t.Errorf("a refresh token authenticated: %d", c)
	}
	// MCP with the key whose audience holds /mcp
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{s(both, "key")}}}, nil)
	if err != nil {
		t.Fatalf("MCP with a key: %v", err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/notes"}})
	if err != nil || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, `"status":200`) {
		t.Errorf("open /notes over MCP: %v %v", res, err)
	}
	_ = cs.Close()

	// the listing: own keys, never the key or a digest
	c, list, _ := r.do(t, "GET", "/api_keys", acc, "")
	raw, _ := json.Marshal(list)
	if c != 200 || strings.Contains(string(raw), key) || strings.Contains(string(raw), "digest") || !strings.Contains(string(raw), s(api, "id")) || !strings.Contains(string(raw), id) {
		t.Errorf("list: %d %s", c, raw)
	}
	// another user sees none of them and changes none
	_, tk2 := r.user(t, "bob@example.com")
	if c, out, _ := r.do(t, "GET", "/api_keys/"+s(api, "id"), s(tk2, "access_token"), ""); c != 404 {
		t.Errorf("bob reads ann's key: %d %v", c, out)
	}
	for _, method := range []string{"DELETE", "PATCH"} {
		if c, _, _ := r.do(t, method, "/api_keys/"+s(api, "id"), s(tk2, "access_token"), `{"name":"mine"}`, "If-Match", `"1"`); c != 404 {
			t.Errorf("bob %ss ann's key: %d", method, c)
		}
	}
	// the owner renames; nothing else changes (the members the verifier reads are Immutable: core's 400 immutable once the rows allow the
	// patch; the rows refuse a key moved to another actor first, 403); nobody creates; delete revokes for good; restore is refused
	etag := func() string { _, _, h := r.do(t, "GET", "/api_keys/"+s(api, "id"), acc, ""); return h.Get("ETag") }
	if c, out, _ := r.do(t, "PATCH", "/api_keys/"+s(api, "id"), acc, `{"name":"renamed"}`, "If-Match", etag()); c != 200 || out["name"] != "renamed" {
		t.Errorf("rename: %d %v", c, out)
	}
	for name, body := range map[string]string{"scopes": `{"scopes":"notes:read notes:write"}`, "audience": `{"audience":"x"}`, "actor": `{"actor_id":"00000000-0000-4000-8000-0000000000b1"}`,
		"expiry": `{"expires_at":"2099-01-01T00:00:00Z"}`, "minted_by_session": `{"minted_by_session":"x"}`, "kind": `{"kind":"service"}`} {
		code, want := 400, "immutable" // the module's own member minted_by_session is refused as `generated` (no edit the rows ask: HookSet); the actor edge is Immutable, but the rows ask first
		switch name {
		case "minted_by_session":
			want = "generated"
		case "actor":
			code, want = 403, "forbidden"
		}
		if c, out, _ := r.do(t, "PATCH", "/api_keys/"+s(api, "id"), acc, body, "If-Match", etag()); c != code || !says(out, want) {
			t.Errorf("patch of %s: %d %v, want %d %s", name, c, out, code, want)
		}
	}
	// the hint and the digest are core's (a Digest field): a body that names one is refused as `generated` before the Hook is asked
	for name, body := range map[string]string{"prefix": `{"prefix":"z0k_zzzzzz"}`, "digest": `{"digest":"` + strings.Repeat("a", 64) + `"}`} {
		if c, out, _ := r.do(t, "PATCH", "/api_keys/"+s(api, "id"), acc, body, "If-Match", etag()); c != 400 || s(out, "code") != "invalid_record" {
			t.Errorf("patch of %s: %d %v, want 400 invalid_record (generated)", name, c, out)
		}
	}
	if c, _, _ := r.do(t, "POST", "/api_keys", acc, `{"name":"n","actor_id":"`+id+`","scopes":"notes:write","audience":"`+resource+`"}`); c != 422 {
		t.Errorf("a key that names its actor: %d, want 422 (the actor is the Hook's, which refuses a body that names it)", c)
	}
	if c, _, _ := r.do(t, "DELETE", "/api_keys/"+s(api, "id"), acc, "", "If-Match", etag()); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	if c, _, _ := r.do(t, "GET", "/notes", key, ""); c != 401 {
		t.Errorf("a deleted key still works: %d", c)
	}
	_, _, dh := r.do(t, "GET", "/api_keys/"+s(api, "id"), acc, "", "Accept", "application/vnd.z0+json") // a deleted record is a document in z0 Hypermedia
	if dh.Get("ETag") == "" {
		t.Fatal("no ETag of the deleted key")
	}
	if c, out, _ := r.do(t, "POST", "/api_keys/"+s(api, "id")+"/restore", acc, "", "If-Match", dh.Get("ETag")); c != 404 && c != 405 {
		t.Errorf("restore of a revoked key: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "GET", "/notes", key, ""); c != 401 {
		t.Errorf("a restored key works: %d", c)
	}
	// the other key is untouched
	if c, _, _ := r.do(t, "GET", "/notes", s(both, "key"), ""); c != 200 {
		t.Errorf("the other key: %d", c)
	}
}

// last_used_at is usage tracking, written by the verifier and by nobody else: a use of a key sets it and changes neither the version nor
// the ETag of the key (else every use would break the If-Match of a client that renames it), and no write through the API sets it.
func TestAKeyUseChangesNoVersion(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	api := r.mint(t, acc, `{"name":"reader","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201)
	path := "/api_keys/" + s(api, "id")
	_, before, h1 := r.do(t, "GET", path, acc, "")
	if before["last_used_at"] != nil {
		t.Fatalf("a key never used has last_used_at %v", before["last_used_at"])
	}
	if c, out, _ := r.do(t, "GET", "/notes", s(api, "key"), ""); c != 200 {
		t.Fatalf("the use: %d %v", c, out)
	}
	_, after, h2 := r.do(t, "GET", path, acc, "")
	if after["last_used_at"] == nil {
		t.Error("a use did not set last_used_at")
	}
	if h2.Get("ETag") != h1.Get("ETag") || after["version"] != before["version"] {
		t.Errorf("a use changed the version: ETag %q then %q, version %v then %v", h1.Get("ETag"), h2.Get("ETag"), before["version"], after["version"])
	}
	// the client's If-Match from before the use still holds
	if c, out, _ := r.do(t, "PATCH", path, acc, `{"name":"renamed"}`, "If-Match", h1.Get("ETag")); c != 200 {
		t.Errorf("a rename with the ETag read before the use: %d %v", c, out)
	}
	// and no write through the API sets it: the field is the database's (Generated), a 400 of its own
	_, now, h3 := r.do(t, "GET", path, acc, "")
	c, out, _ := r.do(t, "PATCH", path, acc, `{"last_used_at":"2020-01-01T00:00:00Z"}`, "If-Match", h3.Get("ETag"))
	if c != 400 || !strings.Contains(fmt.Sprint(out), "generated") {
		t.Errorf("a write of last_used_at: %d %v (stored %v)", c, out, now["last_used_at"])
	}
}

// The mint route: what a caller may not do.
func TestMintEscalation(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	id, tk := r.user(t, "ann@example.com")
	bid, _ := r.user(t, "bob@example.com")
	acc := s(tk, "access_token")
	keys := func() int {
		var n int
		_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM api_keys`).Scan(&n)
		return n
	}
	ok := `"name":"k","kind":"agent","scopes":["notes:read"],"audience":["` + resource + `"]`
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"owner in the body":      {`{` + ok + `,"owner":"` + bid + `"}`, 400},
		"user_id in the body":    {`{` + ok + `,"user_id":"` + bid + `"}`, 400},
		"actor in the body":      {`{` + ok + `,"actor_id":"` + bid + `"}`, 422}, // the Hook's: an edge is no HookSet field, so the module closes it itself
		"two documents":          {`{` + ok + `}{}`, 400},
		"not json":               {`name=x`, 400},
		"unknown scope":          {`{"name":"k","kind":"agent","scopes":["admin"],"audience":["` + resource + `"]}`, 422}, // the trigger: a scope the minter's login lacks
		"the old scope of keys":  {`{"name":"k","kind":"agent","scopes":["identity:keys"],"audience":["` + resource + `"]}`, 422},
		"no scope":               {`{"name":"k","scopes":[],"audience":["` + resource + `"]}`, 400},
		"no audience":            {`{"name":"k","kind":"agent","scopes":["notes:read"],"audience":[]}`, 400},
		"no name":                {`{"name":"","kind":"agent","scopes":["notes:read"],"audience":["` + resource + `"]}`, 400},
		"expiry in the past":     {`{` + ok + `,"expires_at":"2020-01-01T00:00:00Z"}`, 422},
		"another audience":       {`{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["https://evil.example"]}`, 422},
		"all that the login has": {`{"name":"k","kind":"agent","scopes":["notes:read","notes:write"],"audience":["` + resource + `","` + resource + `/mcp"]}`, 201},
	} {
		before := keys()
		out := r.mint(t, acc, c.body, c.want)
		if (c.want == 201) != (keys() == before+1) {
			t.Errorf("%s: the number of keys %d -> %d", name, before, keys())
		}
		if c.want == 201 {
			var actor string
			_ = r.pool.QueryRow(ctx, `SELECT actor_id::text FROM api_keys WHERE id = $1`, s(out, "id")).Scan(&actor)
			if actor != id {
				t.Errorf("the actor of the key is %s, not the caller %s", actor, id)
			}
		}
	}
	// a caller with fewer scopes and audiences than the module has
	// (a login whose list was narrowed is held to it, so the list names api_keys:create, the scope of the create, and api_keys:activate, the one a
	// person's create is judged by too: core's check)
	_, _ = r.pool.Exec(ctx, `UPDATE token SET whole = NULL, scopes = 'notes:read api_keys:create api_keys:activate', audience = $1 WHERE kind = 'access'`, resource)
	n := keys()
	r.mint(t, acc, `{"name":"k","kind":"agent","scopes":["notes:write"],"audience":["`+resource+`"]}`, 422)
	r.mint(t, acc, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`/mcp"]}`, 422)
	r.mint(t, acc, `{"name":"k","kind":"agent","scopes":["notes:read","notes:write"],"audience":["`+resource+`"]}`, 422)
	r.mint(t, acc, `{`+ok+`}`, 201) // a subset is fine
	// a key copies only the scopes its minter holds exactly: notes:write does not let it mint notes:read
	_, _ = r.pool.Exec(ctx, `UPDATE token SET whole = NULL, scopes = 'notes:write api_keys:create api_keys:activate' WHERE kind = 'access'`)
	r.mint(t, acc, `{`+ok+`}`, 422)
	// a narrowed login without api_keys:create is refused by core, before the rows and the Hook
	_, _ = r.pool.Exec(ctx, `UPDATE token SET whole = NULL, scopes = 'notes:read' WHERE kind = 'access'`)
	c, out, hdr := r.do(t, "POST", "/api_keys", acc, oldKeyBody(`{`+ok+`}`))
	if c != 403 || !strings.Contains(hdr.Get("WWW-Authenticate"), "insufficient_scope") || out["code"] != "insufficient_scope" {
		t.Errorf("%d %v %v", c, out, hdr)
	}
	if keys() != n+1 {
		t.Errorf("keys: %d, want %d", keys(), n+1)
	}
	// no token, a refresh token (a method is core's: GET /api_keys is the list, so the 405 of the module's route is gone)
	r.mint(t, "", `{`+ok+`}`, 401)
	r.mint(t, s(tk, "refresh_token"), `{`+ok+`}`, 401)
}

// A token revoked after the Verifier accepted it and before the write: the trigger reads the minter in the write's transaction and makes no key.
func TestMintReadsTheMinterInItsTransaction(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var whole string // the list of a login: the module's, which the kills below change and the reset restores
	if err := r.pool.QueryRow(context.Background(), `SELECT scopes FROM token WHERE kind = 'access'`).Scan(&whole); err != nil {
		t.Fatal(err)
	}
	for name, kill := range map[string]string{
		"revoked":  `UPDATE token SET deleted_at = now()`,
		"disabled": `UPDATE users SET disabled_at = now()`,
		"expired":  `UPDATE token SET expires_at = now() - interval '1 second'`,
		"scope":    `UPDATE token SET scopes = 'notes:write'`, // the key asks notes:read: no longer within the minter's list
	} {
		r.hook.Store(func() { _, _ = r.pool.Exec(context.Background(), kill) })
		c, out, _ := r.do(t, "POST", "/api_keys", acc, oldKeyBody(`{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`))
		r.hook.Store(func() {})
		if c != 422 {
			t.Errorf("%s: %d %v", name, c, out)
		}
		var n int
		_ = r.pool.QueryRow(context.Background(), `SELECT count(*) FROM api_keys`).Scan(&n)
		if n != 0 {
			t.Fatalf("%s: a key was made for a token that was revoked", name)
		}
		_, _ = r.pool.Exec(context.Background(), `UPDATE token SET deleted_at = NULL, expires_at = now() + interval '1 hour', scopes = $1`, whole)
		_, _ = r.pool.Exec(context.Background(), `UPDATE users SET disabled_at = NULL`)
	}
}

// A stopped pool is a 503 through the app, never anonymous and never a 401; /token and /revoke are in the OpenAPI document.
func TestStoppedPoolAnd503AndDocs(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	c, doc, _ := r.do(t, "GET", "/openapi.json", s(tk, "access_token"), "")
	if c != 200 {
		t.Fatal(c)
	}
	paths, _ := doc["paths"].(map[string]any)
	for _, p := range []string{"/auth/token", "/auth/revoke", "/auth/login", "/auth/signup"} {
		op, _ := paths[p].(map[string]any)["post"].(map[string]any)
		if sec, ok := op["security"].([]any); !ok || len(sec) != 0 {
			t.Errorf("%s: %v", p, op)
		}
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s(tk, "refresh_token")}}.Encode()
	r.pool.Close()
	if c, _, hdr := r.do(t, "GET", "/notes", s(tk, "access_token"), ""); c != 503 || hdr.Get("Retry-After") == "" {
		t.Errorf("GET with a stopped pool: %d", c)
	}
	if c, out, _ := r.do(t, "POST", "/auth/token", "", form); c != 503 || out["error"] != "temporarily_unavailable" {
		t.Errorf("/token with a stopped pool: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "POST", "/auth/revoke", "", "token="+s(tk, "access_token")); c != 503 {
		t.Errorf("/revoke with a stopped pool: %d", c)
	}
}

// A key records the family it came from, and outlives it: revoking the family (a logout) does not revoke the key.
func TestKeyRecordsItsFamilyAndOutlivesIt(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	key := s(r.mint(t, s(tk, "access_token"), `{"name":"k","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	var fam, want string
	if err := r.pool.QueryRow(context.Background(), `SELECT k.minted_by_session, t.family FROM api_keys k, token t WHERE t.kind = 'access'`).Scan(&fam, &want); err != nil || fam != want {
		t.Fatalf("minted_by_session %q, family %q: %v", fam, want, err)
	}
	if c, _, _ := r.do(t, "POST", "/auth/revoke", "", "token="+url.QueryEscape(s(tk, "access_token"))); c != 200 {
		t.Fatal(c)
	}
	if c, _, _ := r.do(t, "GET", "/notes", s(tk, "access_token"), ""); c != 401 {
		t.Errorf("the revoked family still works: %d", c)
	}
	if c, out, _ := r.do(t, "GET", "/notes", key, ""); c != 200 {
		t.Errorf("the key died with its family: %d %v", c, out)
	}
}

// WithMaxKeyTTL, and its default of 90 days: a key with no expires_at gets the longest life, a later one is refused, an earlier one is
// kept; with 0 there is no cap and a key may never end. The times asked are counted from the database's clock, which ends a key.
func TestMaxKeyTTL(t *testing.T) {
	t.Parallel()
	pre := `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["` + resource + `"]`
	for _, c := range []struct {
		name string
		life time.Duration
		opts []identity.Option
	}{
		{"default", 90 * 24 * time.Hour, nil},
		{"option", 24 * time.Hour, []identity.Option{identity.WithMaxKeyTTL(24 * time.Hour)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newTokRig(t, c.opts...)
			_, tk := r.user(t, "ann@example.com")
			acc := s(tk, "access_token")
			at := dbIn(t, r)
			if out := r.mint(t, acc, pre+`}`, 201); out["expires_at"] == nil {
				t.Errorf("no expires_at in the answer: %v", out)
			}
			r.mint(t, acc, pre+`,"expires_at":"`+at(c.life+time.Minute)+`"}`, 422)
			r.mint(t, acc, pre+`,"expires_at":"`+at(c.life-time.Minute)+`"}`, 201)
			r.mint(t, acc, pre+`,"expires_at":"`+at(time.Hour)+`"}`, 201)
			within := func(d time.Duration) int {
				return r.count(t, fmt.Sprintf(`SELECT count(*) FROM api_keys WHERE abs(extract(epoch FROM expires_at - created_at) - %d) < 30`, int64(d.Seconds())))
			}
			if a, b, e := within(c.life), within(c.life-time.Minute), within(time.Hour); a != 1 || b != 1 || e != 1 {
				t.Errorf("the default life %d, just under the longest %d, the earlier end %d: want 1 each", a, b, e)
			}
			if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 3 {
				t.Errorf("%d keys, want 3 (the refused one made none)", n)
			}
		})
	}

	t.Run("none", func(t *testing.T) {
		r := newTokRig(t, identity.WithMaxKeyTTL(0))
		_, tk := r.user(t, "ann@example.com")
		acc := s(tk, "access_token")
		r.mint(t, acc, pre+`}`, 201)
		r.mint(t, acc, pre+`,"expires_at":"`+dbIn(t, r)(10*365*24*time.Hour)+`"}`, 201)
		if n := r.count(t, `SELECT count(*) FROM api_keys WHERE expires_at IS NULL`); n != 1 {
			t.Errorf("with no cap a key with no expires_at does not expire: %d", n)
		}
	})
}

// The policy judges the key that is stored: a POST /api_keys without expires_at shows the rows the default end (the Hook sets it before the rows),
// so a row that refuses a key without an end lets it through, and with no cap it does not. (The old test read the end by the module's Spy; the
// module asks no question now, so the outcome is the proof: 201 only if the rows saw an end, and the stored end is set.)
func TestRowsSeeTheDefaultEndOfAKey(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		opts []identity.Option
		want int
	}{"default": {nil, 201}, "no cap": {[]identity.Option{identity.WithMaxKeyTTL(0)}, 403}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			noEnd := `{"key":"no-end","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"expires_at","eq":null}]},"then":{"effect":"deny"}}`
			r := newAppRig(t, nil, nil, nil, c.opts...)
			narrow(t, r.srv.URL, identity.RigEntry("api_key", identity.Keep("own-read", "own-change", "own-change-key", "person-mints", "person-activates", "module-ends-keys"), identity.After(noEnd)))
			_, tk := r.user(t, "ann@example.com")
			r.mint(t, s(tk, "access_token"), `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, c.want)
			if c.want != 201 {
				return
			}
			if n := r.count(t, `SELECT count(*) FROM api_keys WHERE expires_at IS NOT NULL`); n != 1 {
				t.Errorf("the stored end is not set: %d", n)
			}
		})
	}
}

// dbIn writes the time that is d after the database's now, as a request writes it.
func dbIn(t *testing.T, r *tokRig) func(d time.Duration) string {
	t.Helper()
	var now time.Time
	if err := r.pool.QueryRow(context.Background(), `SELECT now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	return func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
}

// A key stored with no end (made before there was a default, or under WithMaxKeyTTL(0)) keeps none under the default: it still works.
func TestStoredKeyWithNoExpiryIsNotShortened(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	key := s(r.mint(t, s(tk, "access_token"), `{"name":"k","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	if _, err := r.pool.Exec(context.Background(), `UPDATE api_keys SET expires_at = NULL, created_at = now() - interval '2 years'`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Verify(context.Background(), key); err != nil {
		t.Errorf("a stored key with no expiry: %v", err)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE expires_at IS NULL`); n != 1 {
		t.Errorf("its end was set: %d", n)
	}
}

// A key's end is on the database's clock, the one the verifier compares it with (893): with the host 5 minutes ahead of PostgreSQL, a mint with no
// end ends the longest life after the database's now() of the mint's transaction, not the host's instant (that would be 5 minutes later), and a
// body's end is judged on that clock (an end 2 minutes past the longest life on the database's clock is refused, which the host's clock admits).
func TestAKeysEndIsTheDatabasesClock(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the lag is a schema of the database
	r := buildRig(t, rigSpec{lag: "5 minutes", opts: []identity.Option{identity.WithMaxKeyTTL(24 * time.Hour)}})
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	pre := `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["` + resource + `"]`
	r.mint(t, acc, pre+`}`, 201)
	// r.pool's now() is the database's (lagging) clock: the end is a day after it, to the second the mint and this read are apart
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE abs(extract(epoch FROM expires_at - (now() + interval '1 day'))) < 60`); n != 1 {
		t.Errorf("a key's default end is not a day after the database's clock: %d", n)
	}
	r.mint(t, acc, pre+`,"expires_at":"`+dbIn(t, r)(24*time.Hour+2*time.Minute)+`"}`, 422)
	r.mint(t, acc, pre+`,"expires_at":"`+dbIn(t, r)(24*time.Hour-2*time.Minute)+`"}`, 201)
}

// SettingRow is the resource that holds the stored settings, as WithSettingsResource reads it.
type SettingRow struct{ z0.Schema }

// Fields of a stored setting.
func (SettingRow) Fields() []z0.Field {
	return []z0.Field{z0.String("key").MaxLen(165).Unique(), z0.String("value").MaxLen(100), z0.Enum("status").Values("active", "inactive")}
}

// The reuse grace is capped at a minute: a stored value above it is outside the bounds declared now, so it is ignored and the default
// (10 seconds) is in force; one inside it is used. A token used 40 seconds ago tells them apart.
func TestStoredReuseGraceAboveTheCap(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a table
	for stored, revoked := range map[string]bool{"3600000": true, "61000": true, "60000": false} {
		t.Run(stored, func(t *testing.T) {
			t.Parallel()
			// a provider: the rig's rows have the operator's rows for the AddClient below
			r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, nil)
			ctx := context.Background()
			if _, err := platformtest.Migrator(t, r.pool).Exec(ctx, `CREATE TABLE setting_rows (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
				created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, key text NOT NULL, value text NOT NULL, status text NOT NULL);
				CREATE UNIQUE INDEX setting_rows_key_key ON setting_rows (key) WHERE deleted_at IS NULL`); err != nil {
				t.Fatal(err)
			}
			if _, err := r.pool.Exec(ctx, `INSERT INTO setting_rows (id, version, created_at, updated_at, key, value, status)
				VALUES (gen_random_uuid(), 1, now(), now(), 'identity.token.reuse_grace', $1, 'active')`, stored); err != nil {
				t.Fatal(err)
			}
			app, err := identity.NewApp(append(r.m.Resources(), Note{}, SettingRow{}),
				r.m.Plugin(), platformtest.Pools(r.pool), withSettingsResource("setting_rows"), z0.WithAuth(resource, r.m.Verify, r.m.Issuer())) // the rows are in force: the first app of the database took the seed
			if err != nil {
				t.Fatal(err)
			}
			identity.AtEnd(t, app.Close)
			r.srv = httptest.NewServer(app)
			identity.AtEnd(t, r.srv.Close)
			// the grace is an authenticated confidential client's: a family of a client of the operator, made by hand (no code flow here)
			uid, _ := r.user(t, "ann@example.com")
			cid, secret, err := identity.AddClient(ctx, r.pool, identity.ClientSpec{Name: "conf", RedirectURIs: []string{"https://app.example.com/cb"}, Scopes: []string{"notes:read", "offline_access"}, Ceiling: "person", Method: "client_secret_post"})
			if err != nil {
				t.Fatal(err)
			}
			var raw [32]byte
			_, _ = rand.Read(raw[:])
			rt := "z0rt_" + base64.RawURLEncoding.EncodeToString(raw[:])
			if _, err := r.pool.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, oauth_client_id)
				VALUES ($1, 'refresh', gen_random_uuid()::text, $2, 'notes:read offline_access', $3, now(), 'pwd', now() + interval '1 day', 'person', $4,
				(SELECT id FROM oauth_clients WHERE client_id = $4))`, z0.DigestOf(rt), uid, resource, cid); err != nil {
				t.Fatal(err)
			}
			form := "grant_type=refresh_token&refresh_token=" + rt + "&client_id=" + cid + "&client_secret=" + secret
			c, next, _ := r.do(t, "POST", "/token", "", form)
			if c != 200 {
				t.Fatalf("refresh: %d %v", c, next)
			}
			if _, err := r.pool.Exec(ctx, `UPDATE token SET used_at = now() - interval '40 seconds' WHERE used_at IS NOT NULL`); err != nil {
				t.Fatal(err)
			}
			if c, out, _ := r.do(t, "POST", "/token", "", form); c != 400 {
				t.Errorf("reuse: %d %v", c, out)
			}
			_, err = r.m.Verify(ctx, s(next, "access_token"))
			if (err != nil) != revoked {
				t.Errorf("stored %s ms: the family is revoked: %v, want %v", stored, err != nil, revoked)
			}
		})
	}
}

// A Principal another verifier made (an identity provider copies every claim of its JWT) with token_kind and token_id of a user's access
// token is not that user: the module trusts the claims only when the row they name has the actor of the Principal.
func TestMintRefusesForeignClaims(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	ann, _ := r.user(t, "ann@example.com")
	mallory, _ := r.user(t, "mallory@example.com") // an account that exists: the actor of a key is an edge, so a name that is no user never reaches the trigger
	var tokID string
	if err := r.pool.QueryRow(ctx, `SELECT id::text FROM token WHERE kind = 'access' AND actor_id = $1::uuid`, ann).Scan(&tokID); err != nil {
		t.Fatal(err)
	}
	verify := func(ctx context.Context, tok string) (z0.Principal, error) {
		if identity.Owns(tok) {
			return r.m.Verify(ctx, tok)
		}
		return z0.Principal{Actor: mallory, Scopes: []string{"api_keys:create", "api_keys:activate", "notes:read"}, Audience: []string{resource}, Kind: z0.KindPerson, // a person who has the scope, so the trigger's claim check is what refuses it
			Claims: map[string]any{"token_kind": "access", "token_id": tokID, "auth_time": time.Now().Unix()}}, nil
	}
	app, err := identity.NewApp(append(r.m.Resources(), Note{}), r.m.Plugin(), platformtest.Pools(r.pool), z0.WithAuth(resource, verify, r.m.Issuer(), "https://idp.example")) // the rows are in force: the rig's app took the seed
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, app.Close)
	srv := httptest.NewServer(app)
	identity.AtEnd(t, srv.Close)
	r.srv = srv
	c, out, _ := r.do(t, "POST", "/api_keys", "idp-jwt", oldKeyBody(`{"name":"pwn","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`))
	if c != 422 || out["code"] != "database_refused" { // the trigger finds the token's actor is not the key's
		t.Errorf("a foreign principal with the claims of ann's token: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 0 {
		t.Errorf("%d keys were made", n)
	}
}

// Rename and delete of a key need the scopes of the operation (core's check, one operation one scope): a key with only api_keys:read and
// api_keys:list lists and reads its owner's keys and changes none; one with api_keys:patch renames and does not delete, one with api_keys:update (a PUT's) does not rename.
func TestAKeyWithoutTheUpdateScopeIsRefusedAChange(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	target := r.mint(t, acc, `{"name":"target","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201)
	weak := s(r.mint(t, acc, `{"name":"weak","kind":"agent","scopes":["api_keys:read","api_keys:list"],"audience":["`+resource+`"]}`, 201), "key")
	strong := s(r.mint(t, acc, `{"name":"strong","kind":"agent","scopes":["api_keys:read","api_keys:list","api_keys:patch","api_keys:delete"],"audience":["`+resource+`"]}`, 201), "key")
	onlyNotes := s(r.mint(t, acc, `{"name":"notes","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")
	url := "/api_keys/" + s(target, "id")
	etag := func(tok string) string { _, _, h := r.do(t, "GET", url, tok, ""); return h.Get("ETag") }
	if c, _, _ := r.do(t, "GET", "/api_keys", weak, ""); c != 200 {
		t.Errorf("a weak key lists: %d", c)
	}
	if c, _, _ := r.do(t, "GET", url, weak, ""); c != 200 {
		t.Errorf("a weak key reads: %d", c)
	}
	c, out, hdr := r.do(t, "PATCH", url, weak, `{"name":"renamed"}`, "If-Match", etag(weak))
	if c != 403 || out["code"] != "insufficient_scope" { // core's check of the operation's own scope, before the rows
		t.Errorf("a weak key renames: %d %v %v", c, out, hdr)
	}
	// a key that reads keys but holds no api_keys:delete is refused the delete (the catalogue's check api_keys:delete)
	noDelete := s(r.mint(t, acc, `{"name":"nodelete","kind":"agent","scopes":["api_keys:read","api_keys:update"],"audience":["`+resource+`"]}`, 201), "key")
	if c, out, _ := r.do(t, "DELETE", url, noDelete, "", "If-Match", etag(weak)); c != 403 {
		t.Errorf("a key without api_keys:delete deletes a key: %d %v", c, out)
	}
	// a rename is a PATCH, whose scope is api_keys:patch: api_keys:update is that of PUT
	c, out, hdr = r.do(t, "PATCH", url, noDelete, `{"name":"renamed"}`, "If-Match", etag(weak))
	if c != 403 || out["code"] != "insufficient_scope" || !strings.Contains(hdr.Get("WWW-Authenticate"), `scope="api_keys:patch"`) {
		t.Errorf("a key with api_keys:update alone renames: %d %v %v", c, out, hdr)
	}
	// a key with only notes:read cannot even read the key it would delete: not found, and nothing is deleted
	if c, out, _ := r.do(t, "DELETE", url, onlyNotes, "", "If-Match", etag(weak)); c != 404 && c != 403 {
		t.Errorf("a key with only notes:read deletes a key: %d %v", c, out)
	}
	if c, _, _ := r.do(t, "DELETE", url, weak, "", "If-Match", etag(weak)); c != 403 {
		t.Errorf("a weak key deletes: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE name = 'target' AND deleted_at IS NULL`); n != 1 {
		t.Errorf("a weak key changed a key: %d", n)
	}
	if c, _, _ := r.do(t, "PATCH", url, strong, `{"name":"renamed"}`, "If-Match", etag(strong)); c != 200 {
		t.Errorf("a key with api_keys:patch renames: %d", c)
	}
	if c, _, _ := r.do(t, "DELETE", url, strong, "", "If-Match", etag(strong)); c != 204 {
		t.Errorf("a key with api_keys:delete deletes: %d", c)
	}
}

// (The 16 KiB cap of the body and the Location of the answer under a base path are core's now, with core's own tests; the two tests of the
// module's route, TestMintBodyCap and TestMintLocationFollowsTheBasePath, are deleted with the route.)

func TestDeletedKeyCannotAuthenticateOnEitherAudience(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, login := r.user(t, "ann@example.com")
	access := s(login, "access_token")
	mint := func(name string) map[string]any {
		t.Helper()
		return r.mint(t, access, `{"name":"`+name+`","kind":"agent","scopes":"notes:read notes:list","audience":"`+resource+` `+resource+`/mcp"}`, 201)
	}
	check := func(key map[string]any, want int) {
		t.Helper()
		token := s(key, "key")
		const init = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
		rest, _, _ := r.do(t, "GET", "/notes", token, "")
		mcp, _, _ := r.do(t, "POST", "/mcp", token, init, "Accept", "application/json, text/event-stream")
		if token == "" || rest != want || mcp != want {
			t.Fatalf("%s: REST %d, MCP %d, want both %d", s(key, "name"), rest, mcp, want)
		}
	}
	first, second := mint("first"), mint("second")
	check(first, 200)
	check(second, 200)
	path := "/api_keys/" + s(first, "id")
	_, _, h := r.do(t, "GET", path, access, "")
	if c, _, _ := r.do(t, "DELETE", path, access, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	check(first, 401)
	check(second, 200)
	if c, doc, _ := r.do(t, "GET", path, access, "", "Accept", "application/vnd.z0+json"); c != 200 || doc["deleted_at"] == nil || doc["status"] != "active" {
		t.Errorf("deleted record: %d, want the original activation status and deletion time", c)
	}
}
