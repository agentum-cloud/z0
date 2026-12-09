// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

func ccUser(t *testing.T, m *Module, email string) string {
	t.Helper()
	served(m) // the rows of the operator are in force before AddUser
	a, err := AddUser(context.Background(), m.pool, email, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

// machine is a client the operator made for a machine.
func machine(t *testing.T, m *Module, edit func(*ClientSpec)) (cfx, string) {
	t.Helper()
	s := ClientSpec{Name: "robot", Method: authBasic, Scopes: []string{"notes:read", "notes:write"}, Actor: ccUser(t, m, "robot-"+newID(t)+"@example.com")}
	if edit != nil {
		edit(&s)
	}
	id, secret, err := AddClient(context.Background(), m.pool, s)
	if err != nil {
		t.Fatal(err)
	}
	return cfx{id, secret}, s.Actor
}

func newID(t *testing.T) string {
	t.Helper()
	return newUUID()
}

// ccAsk is the grant with the secret in the Basic header.
func ccAsk(t *testing.T, m *Module, c cfx, extra url.Values) (int, map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	f := url.Values{"grant_type": {"client_credentials"}}
	for k, v := range extra {
		f[k] = v
	}
	return newAgent(t, m).token(f, basic(c.id, c.secret)...)
}

func accessRows(t *testing.T, m *Module, c cfx) int {
	return countWhere(t, m.pool, "identity.token", "client_id = $1", c.id)
}

func TestClientCredentialsIssuesOneAccessToken_Spec_RFC6749_4_4(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	for _, method := range []string{authBasic, authPost} {
		c, actor := machine(t, m, func(s *ClientSpec) { s.Method = method; s.Ceiling = "service" })
		f := url.Values{"grant_type": {"client_credentials"}}
		var hdr []string
		if method == authBasic {
			hdr = basic(c.id, c.secret)
		} else {
			f.Set("client_id", c.id)
			f.Set("client_secret", c.secret)
		}
		st, out, w := newAgent(t, m).token(f, hdr...)
		tok := str(out, "access_token")
		if st != 200 || len(out) != 4 || out["token_type"] != "Bearer" || out["scope"] != "notes:read notes:write" || out["expires_in"].(float64) <= 0 || tok == "" {
			t.Fatalf("%s: %d %v", method, st, out)
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" {
			t.Errorf("an answer that can be cached: %v", w.Header())
		}
		// one access row, no refresh row, no grant row
		if n := accessRows(t, m, c); n != 1 || countWhere(t, pool, "identity.token", "client_id = $1 AND kind = 'access' AND grant_id IS NULL", c.id) != 1 || countWhere(t, pool, "oauth_grants", "client_id = $1", c.id) != 0 {
			t.Errorf("rows: %d", n)
		}
		p, err := m.Verify(context.Background(), tok)
		if err != nil || p.Actor != actor || p.Kind != z0.KindService || p.Via != "" || !p.CheckScopes || p.Claims["client_id"] != c.id ||
			!slices.Equal(p.Audience, []string{m.cfg.Resource}) {
			t.Errorf("principal %+v %v", p, err)
		}
		// $request.amr of a machine token is the known empty set, not NULL (docs/policy.md)
		if amr, ok := p.Claims["amr"].([]string); !ok || amr == nil || len(amr) != 0 {
			t.Errorf("amr %#v", p.Claims["amr"])
		}
		// the account of the machine user is not its own to change with it (a row with a client_id is no session, and makes no key)
		for _, route := range [][2]string{{"POST", "/keys"}, {"POST", "/password"}, {"POST", "/email"}, {"GET", "/sessions"}, {"GET", "/apps"}} {
			req := httptest.NewRequest(route[0], m.cfg.Prefix+route[1], strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			served(m).ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
				t.Errorf("%v with a machine token: %d %s", route, rec.Code, rec.Body)
			}
		}
		// the client ends its own token at /revoke
		if w := revokeAt(m, url.Values{"token": {tok}, "client_id": {c.id}, "client_secret": {c.secret}}); method == authPost && w.Code != 200 {
			t.Errorf("revoke %d %s", w.Code, w.Body)
		} else if method == authPost {
			if _, err := m.Verify(context.Background(), tok); err == nil {
				t.Error("a revoked token verifies")
			}
		}
	}
}

func TestClientCredentialsRefusals_Spec_RFC6749_5_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c, actor := machine(t, m, nil)
	wrong := cfx{c.id, "not-the-secret"}
	for name, w := range map[string]struct {
		form url.Values
		hdr  []string
	}{
		"no credentials": {},
		"wrong secret":   {hdr: basic(wrong.id, wrong.secret)},
		"no secret":      {form: url.Values{"client_id": {c.id}}},
		"unknown client": {hdr: basic("nobody", "x")},
	} {
		f := url.Values{"grant_type": {"client_credentials"}}
		for k, v := range w.form {
			f[k] = v
		}
		st, out, rec := newAgent(t, m).token(f, w.hdr...)
		if st != 401 || out["error"] != "invalid_client" {
			t.Errorf("%s: %d %v", name, st, out)
		}
		if name != "no secret" && rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: no WWW-Authenticate", name)
		}
	}
	public := newClient(t, pool, nil)
	confidential := rs(t, pool, "")
	st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"client_credentials"}, "client_id": {public.id}})
	if st != 400 || out["error"] != "unauthorized_client" {
		t.Errorf("a public client: %d %v", st, out)
	}
	for name, ask := range map[string]struct {
		c     cfx
		extra url.Values
		want  string
	}{
		"no actor":          {confidential, nil, "unauthorized_client"},
		"no scope is left":  {c, url.Values{"scope": {"identity:keys openid"}}, "invalid_scope"},
		"two scope members": {c, url.Values{"scope": {"notes:read", "notes:write"}}, "invalid_request"},
		"unknown resource":  {c, url.Values{"resource": {"https://other.example"}}, "invalid_target"},
		"two resources":     {c, url.Values{"resource": {rsA, rsB}}, "invalid_target"},
	} {
		if st, out, _ := ccAsk(t, m, ask.c, ask.extra); st != 400 || out["error"] != ask.want {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// a row that says person (never written by the module) issues nothing
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'person' WHERE client_id = $1`, c.id)
	if st, out, _ := ccAsk(t, m, c, nil); st != 400 || out["error"] != "unauthorized_client" {
		t.Errorf("a person ceiling: %d %v", st, out)
	}
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id)
	for _, col := range []string{"disabled_at", "deleted_at"} {
		exec(t, pool, `UPDATE users SET `+col+` = now() WHERE id = $1::uuid`, actor)
		if st, out, _ := ccAsk(t, m, c, nil); st != 400 || out["error"] != "unauthorized_client" {
			t.Errorf("actor %s: %d %v", col, st, out)
		}
		exec(t, pool, `UPDATE users SET `+col+` = NULL WHERE id = $1::uuid`, actor)
	}
	if n := accessRows(t, m, c); n != 0 {
		t.Errorf("a refusal wrote %d rows", n)
	}
}

func TestClientCredentialsScopeAndResource_Spec_RFC8707_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	api := rs(t, pool, rsA)
	c, actor := machine(t, m, nil)
	st, out, _ := ccAsk(t, m, c, url.Values{"scope": {"notes:read admin"}, "resource": {"HTTPS://A.RS.Example/api"}})
	tok := str(out, "access_token")
	if st != 200 || out["scope"] != "notes:read" {
		t.Fatalf("%d %v", st, out)
	}
	if got := about(t, m, api, tok); got["active"] != true || got["client_id"] != c.id || got["sub"] != actor {
		t.Errorf("introspection %v", got)
	}
	if got := about(t, m, rs(t, pool, rsB), tok); !inactive(got) {
		t.Errorf("another resource server sees %v", got)
	}
	// a disabled actor ends the live token; deleting the client ends it for good
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1::uuid`, actor)
	if _, err := m.Verify(context.Background(), tok); err == nil || !inactive(about(t, m, api, tok)) {
		t.Error("the token of a disabled actor lives")
	}
	exec(t, pool, `UPDATE users SET disabled_at = NULL WHERE id = $1::uuid`, actor)
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, c.id)
	if _, err := m.Verify(context.Background(), tok); err == nil || !inactive(about(t, m, api, tok)) {
		t.Error("the token of a deleted client lives")
	}
	if st, out, _ := ccAsk(t, m, c, nil); st != 401 || out["error"] != "invalid_client" {
		t.Errorf("a deleted client: %d %v", st, out)
	}
}

func TestClientSecretRotationKeepsAtMostTwo(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	c, _ := machine(t, m, nil)
	works := func(secret string) bool {
		st, _, _ := ccAsk(t, m, cfx{c.id, secret}, nil)
		return st == 200
	}
	rotate := func(overlap time.Duration) string {
		s, err := RotateClientSecret(ctx, pool, c.id, overlap)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := c.secret
	second := rotate(time.Hour)
	if !works(first) || !works(second) {
		t.Fatal("both secrets work in the window")
	}
	third := rotate(time.Hour)
	if works(first) || !works(second) || !works(third) {
		t.Error("a second rotation ends the oldest at once and keeps two")
	}
	exec(t, pool, `UPDATE oauth_clients SET secret_previous_until = now() - interval '1 second' WHERE client_id = $1`, c.id)
	if works(second) || !works(third) {
		t.Error("the replaced secret works after its window")
	}
	fourth := rotate(0)
	if works(third) || !works(fourth) {
		t.Error("overlap 0 does not end the old secret now")
	}
	if _, err := RotateClientSecret(ctx, pool, c.id, -time.Second); err == nil {
		t.Error("a negative overlap")
	}
	public := newClient(t, pool, nil)
	viaAPI := newClient(t, pool, func(o *cOpts) { o.source, o.method, o.secret = sourceAPI, authBasic, "s" })
	for name, id := range map[string]string{"public": public.id, "api": viaAPI.id, "none": "nobody"} {
		if _, err := RotateClientSecret(ctx, pool, id, 0); err == nil {
			t.Errorf("rotated the secret of %s", name)
		}
	}
}

func TestOnlyTheOperatorMakesAMachineClient(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	c, actor := machine(t, m, nil)
	spec := ClientSpec{Name: "robot", Method: authBasic, Scopes: []string{"notes:read"}, Actor: actor}
	for name, edit := range map[string]func(*ClientSpec){
		"redirect":       func(s *ClientSpec) { s.RedirectURIs = []string{cb} },
		"person":         func(s *ClientSpec) { s.Ceiling = "person" },
		"public":         func(s *ClientSpec) { s.Method = authNone },
		"openid":         func(s *ClientSpec) { s.Scopes = []string{"openid"} },
		"offline_access": func(s *ClientSpec) { s.Scopes = []string{"offline_access"} },
		"no such user":   func(s *ClientSpec) { s.Actor = newID(t) },
	} {
		s := spec
		edit(&s)
		if _, _, err := AddClient(ctx, pool, s); err == nil {
			t.Errorf("added: %s", name)
		}
	}
	person := "person"
	if err := SetClient(ctx, pool, c.id, ClientChange{Ceiling: &person}); err == nil {
		t.Error("a machine became a person")
	}

	hook := OAuthClient{}.Hook()
	row := func(over map[string]any) map[string]any {
		r := map[string]any{"redirect_uris": []any{cb}, "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false}
		for k, v := range over {
			r[k] = v
		}
		return r
	}
	for _, f := range []string{"actor", "secret_previous", "secret_previous_until"} {
		for _, op := range []z0.Op{z0.OpCreate, z0.OpPatch} {
			err := hook(ctx, z0.Request{Op: op, Kind: z0.KindPerson, Actor: "x", Old: row(nil)}, row(map[string]any{f: "v"}))
			var fe z0.FieldError
			if !errors.As(err, &fe) || fe.Field != "/"+f || fe.Code != "operator_only" {
				t.Errorf("%s %v: %v", f, op, err)
			}
		}
	}
	// a machine's row stays one: it is renamed, but gets no redirect address and never loses its secret
	old := row(map[string]any{"actor": actor, "redirect_uris": []any{}, "token_endpoint_auth_method": authBasic})
	for name, w := range map[string]struct {
		over    map[string]any
		refused bool
	}{
		"rename":   {over: map[string]any{"name": "other"}},
		"redirect": {over: map[string]any{"redirect_uris": []any{cb}}, refused: true},
		"public":   {over: map[string]any{"token_endpoint_auth_method": authNone}, refused: true},
	} {
		next := map[string]any{}
		for k, v := range old {
			next[k] = v
		}
		for k, v := range w.over {
			next[k] = v
		}
		if err := hook(ctx, z0.Request{Op: z0.OpPatch, Kind: z0.KindPerson, Actor: "x", Old: old}, next); (err != nil) != w.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}
