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

// A JWT of an outside identity provider carries the scopes of the IdP, and z0 holds it to the name of each operation only when the app asks for it:
// the mapper of WithClaims sets Principal.CheckScopes (ScopeCheck.issued_token_always_checked is the module's own tokens' law; this is the same
// setting for the verifier of another issuer). A token that holds only a name no operation has (legacy:write) is refused a delete naming
// notes:delete when the mapper asks, and passes (the rows allow) when it does not.
func TestAJWTIsHeldToTheNamesOfItsOperationsWhenTheMapperAsksForTheCheck(t *testing.T) {
	t.Parallel()
	a := newKey(t, "a", "RS256")
	p := newProvider(t, a)
	exp := time.Now().Add(time.Hour).Unix()
	tok := func(scope string) string {
		return a.sign(t, p.claims("exp", exp, "sub", "ann", "scope", scope))
	}
	app := func(opts ...Option) *z0.App {
		t.Helper()
		v, err := New(context.Background(), p.srv.URL, opts...)
		if err != nil {
			t.Fatal(err)
		}
		app, err := z0.New([]z0.Interface{Note{}}, poolOption(t), z0.WithAuth(resource, v, p.srv.URL), z0.WithSeed([]byte(allowAllNotes)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return app
	}
	held := app(WithClaims(func(_ map[string]any, pr z0.Principal) (z0.Principal, error) {
		pr.CheckScopes = true
		return pr, nil
	}))
	loose := app()

	// the app that does not ask: a token with no name of the catalogue is not checked
	w := call(loose, "POST", "/notes", `{"text":"a"}`, tok("legacy:write"))
	var rec map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
		t.Fatalf("an unchecked token creates: %d %s", w.Code, w.Body)
	}
	lpath := "/notes/" + rec["id"].(string)
	if w := httpDelete(loose, lpath, call(loose, "GET", lpath, "", tok("legacy:write")).Header().Get("ETag"), tok("legacy:write")); w.Code != 204 {
		t.Errorf("an unchecked token deletes: %d %s", w.Code, w.Body)
	}

	// the app that asks: the same token is refused, naming the scope
	if w := call(held, "POST", "/notes", `{"text":"a"}`, tok("legacy:write")); w.Code != 403 {
		t.Fatalf("a token with a foreign name creates: %d %s", w.Code, w.Body)
	}
	w = call(held, "POST", "/notes", `{"text":"a"}`, tok("notes:create notes:read"))
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
		t.Fatalf("a token with the names creates: %d %s", w.Code, w.Body)
	}
	path := "/notes/" + rec["id"].(string)
	etag := call(held, "GET", path, "", tok("notes:read")).Header().Get("ETag")
	for _, scope := range []string{"legacy:write", "notes:update", "notes:create"} {
		// a token that may read the note is told which scope it lacks; one with no scope of notes is told nothing: the 404 of an absent id
		w := httpDelete(held, path, etag, tok(scope+" notes:read"))
		var b map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || w.Code != 403 || b["code"] != "insufficient_scope" || b["scope"] != "notes:delete" {
			t.Errorf("a delete with %q and notes:read: %d %s, want the 403 naming notes:delete", scope, w.Code, w.Body)
		}
		if w := httpDelete(held, path, etag, tok(scope)); w.Code != 404 {
			t.Errorf("a delete with %q alone: %d %s, want 404", scope, w.Code, w.Body)
		}
	}
	if w := httpDelete(held, path, etag, tok("notes:delete")); w.Code != 204 {
		t.Errorf("a delete with notes:delete: %d %s", w.Code, w.Body)
	}
}
