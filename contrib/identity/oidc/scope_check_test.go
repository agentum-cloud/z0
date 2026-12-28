// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// allowAllNotes is a table that allows every action of the notes: only the check of the token's scopes can refuse.
const allowAllNotes = `[{"name":"notes","resource":"note","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[
 {"key":"all","then":{"effect":"allow"},"when":{"field":"$request.action","ne":null}}]}}]`

// httpDelete is a DELETE with the If-Match of the record.
func httpDelete(app *z0.App, path, etag, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("DELETE", path, nil)
	req.Host = "localhost"
	req.Header.Set("If-Match", etag)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	return w
}

// login is the client id of the app's own login client at the fake provider.
const login = "web"

// Law: OidcScope.h_c1_closed. Every token of an outside IdP is held to the names of its operations, except one issued to the app's
// login client (WithLoginClient), which the table alone judges. A third party's openid token is refused every operation (fewer scopes
// never give more); the login client's openid token creates and deletes; the login client's token holding notes:read reads and is refused a delete
// naming notes:delete (core's catalogue OR); an agent's token holding notes:create creates (an AI acts within its names). Without the option
// the login client's token is checked too.
func TestAnOutsideTokenIsCheckedUnlessIssuedToTheLoginClient(t *testing.T) {
	t.Parallel()
	a := newKey(t, "a", "RS256")
	p := newProvider(t, a)
	exp := time.Now().Add(time.Hour).Unix()
	tok := func(azp, scope string) string {
		return a.sign(t, p.claims("exp", exp, "sub", "ann", "azp", azp, "scope", scope))
	}
	appOf := func(opts ...Option) *z0.App {
		t.Helper()
		v, err := New(context.Background(), p.srv.URL, opts...)
		if err != nil {
			t.Fatal(err)
		}
		app, err := z0.New([]z0.Interface{Note{}}, poolOption(t), z0.WithAuth(resource, v, p.srv.URL), platformtest.Fixture([]byte(allowAllNotes)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return app
	}
	app := appOf(WithLoginClient(login))
	create := func(app *z0.App, token string) (int, string) {
		w := call(app, "POST", "/notes", `{"text":"a"}`, token)
		var rec map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &rec)
		id, _ := rec["id"].(string)
		return w.Code, id
	}

	// a third party: openid alone, and a name no operation has, are refused every operation
	for _, scope := range []string{"openid", "legacy:write"} {
		w := call(app, "POST", "/notes", `{"text":"a"}`, tok("notesApp", scope))
		var b map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || w.Code != 403 || b["code"] != "insufficient_scope" || b["scope"] != "notes:create" {
			t.Errorf("a third party's %q creates: %d %s, want the 403 naming notes:create", scope, w.Code, w.Body)
		}
		if w := call(app, "GET", "/notes", "", tok("notesApp", scope)); w.Code != 403 {
			t.Errorf("a third party's %q lists: %d %s", scope, w.Code, w.Body)
		}
	}

	// the login client: the table alone, a create and a delete with openid
	c, id := create(app, tok(login, "openid"))
	if c != 201 {
		t.Fatalf("the login client's openid token creates: %d", c)
	}
	path := "/notes/" + id
	etag := call(app, "GET", path, "", tok(login, "openid")).Header().Get("ETag")
	if w := httpDelete(app, path, etag, tok(login, "openid")); w.Code != 204 {
		t.Errorf("the login client's openid token deletes: %d %s", w.Code, w.Body)
	}

	// the login client holding a name of the catalogue is checked like a third party
	_, id = create(app, tok(login, "openid"))
	path = "/notes/" + id
	if w := call(app, "GET", path, "", tok(login, "openid notes:read")); w.Code != 200 {
		t.Errorf("the login client's notes:read reads: %d %s", w.Code, w.Body)
	}
	etag = call(app, "GET", path, "", tok(login, "openid")).Header().Get("ETag")
	w := httpDelete(app, path, etag, tok(login, "openid notes:read"))
	var b map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || w.Code != 403 || b["code"] != "insufficient_scope" || b["scope"] != "notes:delete" {
		t.Errorf("the login client's notes:read deletes: %d %s, want the 403 naming notes:delete", w.Code, w.Body)
	}

	// an agent's own client acts within its names
	if c, _ := create(app, tok("agent-client", "notes:create")); c != 201 {
		t.Errorf("an agent's notes:create creates: %d", c)
	}

	// without WithLoginClient no token is exempt
	if c, _ := create(appOf(), tok(login, "openid")); c != 403 {
		t.Errorf("with no login client the openid token of the login client creates: %d", c)
	}
}

// checked is whether the verifier v sets CheckScopes on the token: the Principal before any mapper.
func checked(t *testing.T, v z0.Verifier, token string) bool {
	t.Helper()
	return accept(t, v, token).CheckScopes
}

// Law: OidcScope.login_key
// Law: OidcScope.vendor_claim_no_id_step. The key, one row each (the Go list of OidcScope.lean): azp, else client_id, else for an
// ID token only a single aud; never aud membership, the kind claim or a client claim that is not a string. An exempt token has CheckScopes false.
func TestTheLoginKey(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	plain, _ := verifierOf(t, p, WithLoginClient(login), WithKindClaim("kind"))
	ids, _ := verifierOf(t, p, WithLoginClient(login), WithIDTokens(), WithAudience(login))
	none, _ := verifierOf(t, p)
	idTok := []any{"aud", login, "scope", nil, "nonce", "n"} // an ID token issued to the login client
	for name, c := range map[string]struct {
		v      z0.Verifier
		typ    string
		kv     []any
		exempt bool
	}{
		"azp is the login client":                        {plain, "", []any{"azp", login}, true},
		"azp is another":                                 {plain, "", []any{"azp", "notesApp"}, false},
		"client_id is the login client, no azp":          {plain, "", []any{"client_id", login}, true},
		"azp and client_id agree":                        {plain, "", []any{"azp", login, "client_id", login}, true},
		"azp the login client, client_id another":        {plain, "", []any{"azp", login, "client_id", "notesApp"}, false},
		"client_id the login client, azp another":        {plain, "", []any{"azp", "notesApp", "client_id", login}, false},
		"neither claim":                                  {plain, "", nil, false},
		"azp a number":                                   {plain, "", []any{"azp", 42}, false},
		"azp an array":                                   {plain, "", []any{"azp", []any{login}}, false},
		"azp null":                                       {plain, "", []any{"azp", json.RawMessage("null")}, false},
		"client_id a number":                             {plain, "", []any{"client_id", 42}, false},
		"client_id null":                                 {plain, "", []any{"client_id", json.RawMessage("null")}, false},
		"client_id null, azp the login client":           {plain, "", []any{"azp", login, "client_id", json.RawMessage("null")}, false},
		"aud holds the login client alone":               {plain, "", []any{"aud", login}, false},
		"a person kind claim on a third party":           {plain, "", []any{"azp", "notesApp", "kind", "person"}, false},
		"azp, an undeclared cid of another":              {plain, "", []any{"azp", login, "cid", "notesApp"}, true},
		"an ID token, one aud":                           {ids, "", idTok, true},
		"an ID token by its typ, one aud":                {ids, "id_token+jwt", []any{"aud", login}, true},
		"an ID token, two auds":                          {ids, "", append(idTok, "aud", []any{login, "other"}), false},
		"an ID token with appid":                         {ids, "", append(idTok, "appid", login), false},
		"an ID token with cid":                           {ids, "", append(idTok, "cid", "notesApp"), false},
		"an ID token with azp another":                   {ids, "", append(idTok, "azp", "notesApp"), false},
		"an access token, aud holds it, azp another":     {ids, "", []any{"aud", []any{resource, login}, "azp", "notesApp"}, false},
		"an at+jwt with a nonce, one aud, no client":     {ids, "at+jwt", idTok, false},
		"a scope-less token, no marker, one aud":         {ids, "", []any{"aud", login, "scope", nil}, false},
		"an Entra v1 daemon, WithIDTokens":               {ids, "", []any{"aud", login, "scope", nil, "roles", []any{"notes.write"}, "appid", "notesApp"}, false},
		"an Entra v1 daemon":                             {plain, "", []any{"aud", login, "scope", nil, "roles", []any{"notes.write"}, "appid", "notesApp"}, false},
		"no WithLoginClient, azp the login client":       {none, "", []any{"azp", login}, false},
		"no WithLoginClient, client_id the login client": {none, "", []any{"client_id", login}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tok := k.sign(t, p.claims(c.kv...))
			if c.typ != "" {
				tok = k.signTyp(t, c.typ, p.claims(c.kv...))
			}
			if got := checked(t, c.v, tok); got == c.exempt {
				t.Errorf("CheckScopes %v, want %v", got, !c.exempt)
			}
		})
	}
	// the same ID token without WithIDTokens is refused, never exempt
	v, _ := verifierOf(t, p, WithLoginClient(login))
	refuse(t, v, k.sign(t, p.claims(idTok...)))
}

// Law: OidcScope.declared_claim_cases
// Law: OidcScope.undeclared_claim_never_exempts. The claim WithLoginClient declares (Okta cid, Entra v1 appid) is read
// with azp and client_id: each present must name the login client and one must; a vendor claim that is not declared is never read as the client.
func TestTheDeclaredClaim(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	cid, _ := verifierOf(t, p, WithLoginClient(login, "cid"))
	appid, _ := verifierOf(t, p, WithLoginClient(login, "appid"))
	plain, _ := verifierOf(t, p, WithLoginClient(login))
	cidIDs, _ := verifierOf(t, p, WithLoginClient(login, "cid"), WithIDTokens(), WithAudience(login))
	ids, _ := verifierOf(t, p, WithLoginClient(login), WithIDTokens(), WithAudience(login))
	idTok := []any{"aud", login, "scope", nil, "nonce", "n"}
	for name, c := range map[string]struct {
		v      z0.Verifier
		kv     []any
		exempt bool
	}{
		"cid is the login client":                        {cid, []any{"cid", login}, true},
		"cid is another":                                 {cid, []any{"cid", "notesApp"}, false},
		"cid the login client, azp another":              {cid, []any{"cid", login, "azp", "notesApp"}, false},
		"cid the login client, client_id another":        {cid, []any{"cid", login, "client_id", "notesApp"}, false},
		"cid a number":                                   {cid, []any{"cid", 42}, false},
		"cid an array":                                   {cid, []any{"cid", []any{login}}, false},
		"cid null":                                       {cid, []any{"cid", json.RawMessage("null")}, false},
		"cid absent, azp the login client":               {cid, []any{"azp", login}, true},
		"cid the login client, nothing declared":         {plain, []any{"cid", login}, false},
		"cid the login client, appid declared":           {appid, []any{"cid", login}, false},
		"appid the login client":                         {appid, []any{"appid", login}, true},
		"appid declared, an Entra v2 azp":                {appid, []any{"azp", login}, true},
		"appid declared, azp, an undeclared cid":         {appid, []any{"azp", login, "cid", "notesApp"}, true},
		"an ID token, cid declared":                      {cidIDs, idTok, true},
		"an ID token, cid declared, appid present":       {cidIDs, append(idTok, "appid", login), false},
		"an ID token, cid declared, cid another":         {cidIDs, append(idTok, "cid", "notesApp"), false},
		"an ID token, nothing declared":                  {ids, idTok, true},
		"an ID token, nothing declared, appid present":   {ids, append(idTok, "appid", login), false},
		"an ID token, nothing declared, cid another":     {ids, append(idTok, "cid", "notesApp"), false},
		"an ID token, cid declared and the login client": {cidIDs, append(idTok, "cid", login), true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := checked(t, c.v, k.sign(t, p.claims(c.kv...))); got == c.exempt {
				t.Errorf("CheckScopes %v, want %v", got, !c.exempt)
			}
		})
	}
}

// The key reads the claims before the WithClaims mapper. A mapper that writes the declared claim, azp or client_id on a third party's
// token exempts nothing; the mapper may still set CheckScopes on purpose.
func TestAMapperThatWritesAClientClaimDoesNotExempt(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	for _, claim := range []string{"cid", "azp", "client_id"} {
		v, _ := verifierOf(t, p, WithLoginClient(login, "cid"), WithClaims(func(cl map[string]any, pr z0.Principal) (z0.Principal, error) {
			cl[claim] = login // pr.Claims is the same map
			return pr, nil
		}))
		if !checked(t, v, k.sign(t, p.claims("azp", "notesApp"))) {
			t.Errorf("a mapper that sets %s exempted a third party's token", claim)
		}
	}
}

// Law: OidcScope.aud_key_breaks
// New refuses a login client with no id, an empty declared claim, two claims, a declared claim that is
// a registered or protocol claim (aud would exempt any token whose one aud is the login client), the kind claim, and WithIDTokens without a login
// client. One row per refused name.
func TestNewRefusesABadLoginClient(t *testing.T) {
	t.Parallel()
	p := newProvider(t)
	refused := map[string][]Option{
		"no id":           {WithLoginClient("")},
		"an empty claim":  {WithLoginClient(login, "")},
		"two claims":      {WithLoginClient(login, "cid", "appid")},
		"the kind claim":  {WithKindClaim("z0_kind"), WithLoginClient(login, "z0_kind")},
		"no login client": {WithIDTokens(), WithAudience(login)},
	}
	for _, n := range []string{"aud", "sub", "iss", "exp", "nbf", "iat", "jti", "azp", "client_id", "scope", "scp", "nonce", "at_hash", "c_hash"} {
		refused["the claim "+n] = []Option{WithLoginClient(login, n)}
	}
	for name, opts := range refused {
		if _, err := New(context.Background(), p.srv.URL, append(opts, WithJWKS(p.srv.URL+"/jwks"))...); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
	for name, opts := range map[string][]Option{
		"cid":          {WithLoginClient(login, "cid")},
		"appid":        {WithLoginClient(login, "appid")},
		"no claim":     {WithLoginClient(login)},
		"ID tokens":    {WithLoginClient(login), WithIDTokens(), WithAudience(login)},
		"another kind": {WithKindClaim("z0_kind"), WithLoginClient(login, "cid")},
	} {
		if _, err := New(context.Background(), p.srv.URL, append(opts, WithJWKS(p.srv.URL+"/jwks"))...); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
