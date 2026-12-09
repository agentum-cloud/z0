// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

const rsA, rsB = "https://a.rs.example/api", "https://b.rs.example"

// rs makes a confidential client and, when resource is not "", gives it the resource as z0identity client set does.
func rs(t *testing.T, pool *pgxpool.Pool, resource string) cfx {
	t.Helper()
	operatorReady(pool) // the rows of the operator are in force before SetClient
	c := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authBasic, "s3cret-of-the-rs" })
	c.secret = "s3cret-of-the-rs"
	if resource != "" {
		if err := SetClient(context.Background(), pool, c.id, ClientChange{Resource: &resource}); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

// askAt is POST /introspect through the served application; it answers the status and the body.
func askAt(t *testing.T, m *Module, form url.Values, authorization ...string) (int, map[string]any) {
	t.Helper()
	w := formThrough(m, "/introspect", form, authorization...)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
	if w.Code == 200 && (w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache") {
		t.Errorf("an answer that can be cached: %v", w.Header())
	}
	return w.Code, out
}

func about(t *testing.T, m *Module, c cfx, token string) map[string]any {
	t.Helper()
	st, out := askAt(t, m, url.Values{"token": {token}}, basic(c.id, c.secret)[1])
	if st != 200 {
		t.Fatalf("introspect %d %v", st, out)
	}
	return out
}

func inactive(out map[string]any) bool { return len(out) == 1 && out["active"] == false }

func TestIntrospectionNeedsAConfidentialClient_Spec_RFC7662_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c, a := newClient(t, pool, nil), rs(t, pool, rsA)
	token := issued(t, m, c, "ann@example.com", "resource", rsA)["access_token"].(string)
	form := url.Values{"token": {token}}
	for name, call := range map[string]struct {
		form url.Values
		hdr  []string
	}{
		"no credentials": {form: form},
		"public client":  {form: url.Values{"token": {token}, "client_id": {c.id}}},
		"wrong secret":   {form: form, hdr: []string{basic(a.id, "nope")[1]}},
		"bearer":         {form: form, hdr: []string{"Bearer " + token}},
		"no secret":      {form: url.Values{"token": {token}, "client_id": {a.id}}},
	} {
		if st, out := askAt(t, m, call.form, call.hdr...); st != 401 || len(out) != 1 || out["error"] != "invalid_client" {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// client_secret_basic is the row's method: the same client by the form is refused, a client_secret_post one is served
	p := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authPost, "post-secret" })
	if st, out := askAt(t, m, url.Values{"token": {token}, "client_id": {p.id}, "client_secret": {"post-secret"}}); st != 200 || !inactive(out) {
		t.Errorf("client_secret_post: %d %v", st, out)
	}
	for _, bad := range []url.Values{{}, {"token": {""}}, {"token": {token, token}}} {
		if st, out := askAt(t, m, bad, basic(a.id, a.secret)[1]); st != 400 || out["error"] != "invalid_request" {
			t.Errorf("%v: %d %v", bad, st, out)
		}
	}
}

func TestIntrospectionAnswersOnlyTheResourceServerOfTheToken_Spec_RFC7662_2_2_and_4_and_5_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	c, a, b, none := newClient(t, pool, nil), rs(t, pool, rsA), rs(t, pool, rsB), rs(t, pool, "")
	issue := func() (access, refresh string) {
		out := issued(t, m, c, "ann@example.com", "resource", rsA, "scope", "notes:read offline_access")
		return out["access_token"].(string), out["refresh_token"].(string)
	}
	access, refresh := issue()

	got := about(t, m, a, access)
	p, err := m.Verify(context.Background(), access)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"active": true, "scope": strings.Join(p.Scopes, " "), "client_id": c.id, "sub": ann, "aud": rsA, "iss": m.cfg.Issuer, "token_type": "Bearer",
		"exp": float64(p.Claims["exp"].(int64)), "auth_time": float64(p.Claims["auth_time"].(int64)), "amr": []any{"pwd"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if st, out := askAt(t, m, url.Values{"token": {access}, "token_type_hint": {"refresh_token"}}, basic(a.id, a.secret)[1]); st != 200 || out["active"] != true { // 2.1-1
		t.Errorf("a wrong hint: %d %v", st, out)
	}
	login, err := m.loginPair(context.Background(), ann, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	if lp, err := m.Verify(context.Background(), login.access); err != nil || !slices.Equal(lp.Audience, m.audiences()) { // a login is of this server only
		t.Errorf("a login's audience: %v %v", lp.Audience, err)
	}
	for name, got := range map[string]map[string]any{
		"another resource server":        about(t, m, b, access),
		"a client with no resource":      about(t, m, none, access),
		"a refresh token":                about(t, m, a, refresh),
		"a login's token":                about(t, m, a, login.access),
		"a token that is none":           about(t, m, a, "garbage"),
		"a token shaped but not made":    about(t, m, a, login.access[:len(login.access)-4]+"AAAA"),
		"another server's, of this form": about(t, m, a, "z0at_"+strings.Repeat("A", 43)),
	} {
		if !inactive(got) {
			t.Errorf("%s: %v", name, got)
		}
	}

	exec(t, pool, `UPDATE identity.token SET expires_at = now() - interval '1 second' WHERE digest = $1`, digestOf(access))
	if got := about(t, m, a, access); !inactive(got) {
		t.Errorf("expired: %v", got)
	}
	access, _ = issue()
	if w := revokeAt(m, url.Values{"token": {access}, "client_id": {c.id}}); w.Code != 200 {
		t.Fatalf("revoke %d %s", w.Code, w.Body)
	}
	if got := about(t, m, a, access); !inactive(got) {
		t.Errorf("revoked: %v", got)
	}
	access, _ = issue()
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1::uuid`, ann)
	if got := about(t, m, a, access); !inactive(got) {
		t.Errorf("a disabled user: %v", got)
	}
	exec(t, pool, `ALTER TABLE identity.token RENAME TO token_away`) // a database that cannot answer is never "inactive"
	if st, out := askAt(t, m, url.Values{"token": {access}}, basic(a.id, a.secret)[1]); st != 503 || out["active"] != nil {
		t.Errorf("no database: %d %v", st, out)
	}
}

// RFC 9470 7, RFC 7662 2.2: an agent's token from a multi-factor consent login says amr, acr and the login's auth_time at /introspect, after a
// refresh too; a key is no login and says neither.
func TestIntrospectionSaysTheLoginOfAToken_Spec_RFC9470_7(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	secret := factorOf(t, m, pool, ann, true)
	c, rsa := newClient(t, pool, nil), rs(t, pool, rsA)
	a := newAgent(t, m)
	v, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "resource", rsA, "scope", "notes:read offline_access"), nil))
	st, out, _ := a.token(exchange(a.stepped(t, pool, a.login(id, "ann@example.com", goodPassword), secret), v, c))
	if st != 200 {
		t.Fatalf("token %d %v", st, out)
	}
	refresh := out["refresh_token"].(string)
	exec(t, pool, `UPDATE identity.token SET auth_time = auth_time - interval '1 hour' WHERE digest = $1`, digestOf(refresh)) // the login was an hour ago
	var login int64
	if err := pool.QueryRow(context.Background(), `SELECT floor(extract(epoch FROM auth_time))::bigint FROM identity.token WHERE digest = $1`, digestOf(refresh)).Scan(&login); err != nil {
		t.Fatal(err)
	}
	if st, out, _ = a.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}}); st != 200 {
		t.Fatalf("refresh %d %v", st, out)
	}
	got := about(t, m, rsa, out["access_token"].(string))
	if !reflect.DeepEqual(got["amr"], []any{"pwd", "otp", "mfa"}) || got["acr"] != acrMFA || got["auth_time"] != float64(login) {
		t.Errorf("after a refresh: %v, login at %d", got, login)
	}
	key, d := newToken(prefixKey)
	exec(t, pool, `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor, prefix, scopes, audience, kind, status, digest, minted_by_token)
		VALUES (gen_random_uuid(), 1, now(), now(), 'k', $1, 'z0k_ffffff', 'notes:read', $2, 'agent', 'active', encode($3, 'hex'), '')`, ann, rsA, d)
	if got := about(t, m, rsa, key); got["active"] != true || got["acr"] != nil || got["amr"] != nil || got["auth_time"] != nil {
		t.Errorf("a key: %v", got)
	}
	mc, _ := machine(t, m, nil) // nor is a client_credentials token
	if st, out, _ = ccAsk(t, m, mc, url.Values{"resource": {rsA}}); st != 200 {
		t.Fatalf("client_credentials %d %v", st, out)
	}
	if got := about(t, m, rsa, out["access_token"].(string)); got["active"] != true || got["acr"] != nil || got["amr"] != nil || got["auth_time"] != nil {
		t.Errorf("a client_credentials token: %v", got)
	}
}

func TestATokenForAResourceServer_Spec_RFC8707(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c, a := newClient(t, pool, nil), rs(t, pool, rsA)
	extra := []string{"resource", rsA, "scope", "notes:read offline_access"}
	out := issued(t, m, c, "ann@example.com", extra...)
	access := out["access_token"].(string)
	app := userinfoApp(t, m, pool)
	if w := callUserinfo(app, "GET", access, ""); w.Code != 401 { // this server's own API refuses another audience
		t.Errorf("this server took a token of another audience: %d %s", w.Code, w.Body)
	}
	st, next, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}, "resource": {rsA}})
	if st != 200 || about(t, m, a, s2(next["access_token"]))["aud"] != rsA {
		t.Fatalf("a refresh keeps the resource server's audience: %d %v", st, next)
	}

	// a public row that holds a resource (its method was lowered through the API) is no resource server
	exec(t, pool, `UPDATE oauth_clients SET token_endpoint_auth_method = 'none' WHERE client_id = $1`, a.id)
	unknown := func(resource string) {
		t.Helper()
		_, chal := pkce()
		code, w := newAgent(t, m).code(c, "ann@example.com", chal, "resource", resource)
		if code != "" || w.Code != 400 || !strings.Contains(w.Body.String(), "not one of this server") {
			t.Errorf("%q: %d %q %s", resource, w.Code, w.Header().Get("Location"), w.Body)
		}
	}
	unknown(rsA)
	unknown(rsB)
	unknown("https://a.rs.example/\x00")
	exec(t, pool, `UPDATE oauth_clients SET token_endpoint_auth_method = $2 WHERE client_id = $1`, a.id, authBasic)

	// a resource server that is deleted between the consent and the redemption gets no token, and no new code
	v, chal := pkce()
	ag := newAgent(t, m)
	code, _ := ag.code(c, "ann@example.com", chal, extra...)
	if code == "" {
		t.Fatal("no code")
	}
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, a.id)
	if st, body, _ := ag.token(exchange(code, v, c)); st != 400 || body["error"] != "invalid_grant" {
		t.Errorf("a code for a resource server that is gone: %d %v", st, body)
	}
	// nor does a refresh: whoever next takes the address would see the token
	if st, body, _ := ag.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(next["refresh_token"])}, "client_id": {c.id}}); st != 400 || body["error"] != "invalid_grant" {
		t.Errorf("a refresh for a resource server that is gone: %d %v", st, body)
	}
	unknown(rsA)
}

func TestOnlyTheOperatorGivesAClientAResource(t *testing.T) {
	t.Parallel()
	_, pool, _ := pm(t)
	operatorReady(pool)
	ctx := context.Background()
	hook := OAuthClient{}.Hook()
	row := func(resource any) map[string]any {
		return map[string]any{"redirect_uris": []any{cb}, "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "resource": resource}
	}
	for name, w := range map[string]struct {
		op       z0.Op
		old, new any
		refused  bool
	}{
		"create":       {op: z0.OpCreate, new: rsA, refused: true},
		"create empty": {op: z0.OpCreate, new: "", refused: true},
		"set":          {op: z0.OpUpdate, new: rsA, refused: true},
		"change":       {op: z0.OpPatch, old: rsA, new: rsB, refused: true},
		"remove":       {op: z0.OpUpdate, old: rsA, refused: true},
		"keep":         {op: z0.OpUpdate, old: rsA, new: rsA},
		"none":         {op: z0.OpCreate},
	} {
		err := hook(ctx, z0.Request{Op: w.op, Kind: z0.KindPerson, Actor: "x", Old: row(w.old)}, row(w.new))
		var fe z0.FieldError
		if refused := errors.As(err, &fe) && fe.Field == "/resource" && fe.Code == "operator_only"; refused != w.refused || !w.refused && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	spec := ClientSpec{Name: "rs", RedirectURIs: []string{cb}, Method: authBasic, Resource: rsA}
	for _, bad := range []string{"http://a.rs.example", "a.rs.example", "https://", "https://a.rs.example/#f", "https://a.rs.example/#", "https://u@a.rs.example", "https://a.rs.example/a b",
		"https://a.rs.example/ ", "https://a.rs.example/" + strings.Repeat("a", maxResource)} {
		s := spec
		s.Resource = bad
		if _, _, err := AddClient(ctx, pool, s); err == nil {
			t.Errorf("added %q", bad)
		}
	}
	pub := spec
	pub.Method = authNone
	if _, _, err := AddClient(ctx, pool, pub); err == nil {
		t.Error("a public client is a resource server")
	}
	id, secret, err := AddClient(ctx, pool, spec)
	if err != nil {
		t.Fatal(err)
	}
	if got, found, err := readClient(ctx, pool, id); err != nil || !found || got.resource != rsA || !got.secretOK(secret) {
		t.Errorf("%+v %v %v", got, found, err)
	}
	if _, _, err := AddClient(ctx, pool, spec); err == nil {
		t.Error("two clients are one resource")
	}
	other := newClient(t, pool, nil)
	res := rsB
	if err := SetClient(ctx, pool, other.id, ClientChange{Resource: &res}); !errors.Is(err, ErrNoClient) {
		t.Errorf("a public client took a resource: %v", err)
	}
	if err := SetClient(ctx, pool, id, ClientChange{Resource: &res}); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, id) // a deleted owner frees its resource
	spec.Resource = rsB
	if _, _, err := AddClient(ctx, pool, spec); err != nil {
		t.Errorf("the resource of a deleted client: %v", err)
	}
}
