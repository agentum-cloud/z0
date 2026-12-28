// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

const resource = "https://api.example.com"

// Note may be read by a token with the scope read and written by one with the scope write.
type Note struct{ z0.Schema }

func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(100)} }

const noteSeed = `[{"name":"notes","resource":"note","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[
 {"key":"read","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","has":"notes:read"}]}},
 {"key":"write","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","not_in":["get","list"]},{"field":"$request.scopes","has":"notes:create"}]}}]}}]`

func appOf(t *testing.T, p *provider) *z0.App {
	t.Helper()
	v, err := New(context.Background(), p.srv.URL) // the default refresh time: the gate is on the path
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New([]z0.Interface{Note{}}, poolOption(t), z0.WithAuth(resource, v, p.srv.URL), platformtest.Fixture([]byte(noteSeed))) // a token that names catalogue scopes is held to them too: the rows test the names of the schema
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

func call(app *z0.App, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	return w
}

// TestThroughZ0 runs the verifier in z0.WithAuth against the fake provider, on the real clock.
func TestThroughZ0(t *testing.T) {
	t.Parallel()
	a, b := newKey(t, "a", "RS256"), newKey(t, "b", "ES256")
	p := newProvider(t, a)
	app := appOf(t, p)
	exp := time.Now().Add(time.Hour).Unix()
	tok := func(k key, kv ...any) string { // the scopes of the schema's names, a read, a list and a create
		return k.sign(t, p.claims(append([]any{"exp", exp, "sub", "ann", "scope", "notes:read notes:list notes:create"}, kv...)...))
	}
	body := `{"text":"hello"}`

	if w := call(app, "POST", "/notes", body, ""); w.Code != 401 {
		t.Errorf("no token: %d", w.Code)
	}
	w := call(app, "POST", "/notes", body, tok(a))
	var rec map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 || rec["created_by"] != "ann" {
		t.Fatalf("a valid token: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		name, tok string
		want      int
	}{
		{"another audience", tok(a, "aud", "https://other.example.com"), 401},
		{"no audience", tok(a, "aud", nil), 401},
		{"the mcp audience on rest", tok(a, "aud", resource+"/mcp"), 401},
		{"expired", tok(a, "exp", time.Now().Add(-time.Hour).Unix()), 401},
		{"another issuer", tok(a, "iss", "https://evil.example.com"), 401},
		{"signed by a key not published", tok(newKey(t, "a", "ES256")), 401},
		{"garbage", "not-a-jwt", 401},
		{"a rule that reads the scopes: read only", tok(a, "scope", "notes:read"), 403},
	} {
		w := call(app, "POST", "/notes", body, c.tok)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
		if c.want == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "invalid_token") {
			t.Errorf("%s: WWW-Authenticate %q", c.name, w.Header().Get("WWW-Authenticate"))
		}
	}
	if w := call(app, "GET", "/notes", "", tok(a, "scope", "notes:read notes:list")); w.Code != 200 {
		t.Errorf("read and list scopes on GET: %d", w.Code)
	}

	// the key set goes away: a key it holds still verifies
	p.srv.Close()
	if w := call(app, "GET", "/notes", "", tok(a)); w.Code != 200 {
		t.Errorf("a cached key during the outage: %d", w.Code)
	}

	// a key set that was never had is 503, never 401 and never anonymous
	down := newProvider(t, b)
	app = appOf(t, down)
	down.srv.Close()
	if w := call(app, "GET", "/notes", "", tok(b)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("no key set: %d, want 503: %s", w.Code, w.Body)
	}
}
