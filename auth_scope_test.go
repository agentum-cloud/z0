// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Ledger is the example rule of docs/auth.md ("Scopes: a rule asks, the client steps up").
type Ledger struct{ Schema }

func (Ledger) Fields() []Field { return []Field{String("text").MaxLen(50)} }
func (Ledger) Policy() Rule {
	return func(ctx context.Context, _ Reader, req Request) (Decision, error) {
		p, ok := PrincipalFrom(ctx)
		if !ok { // stdio has no principal: deny, never allow because no scope was found to check
			return Deny(), nil
		}
		if req.Op != OpGet && req.Op != OpList && !slices.Contains(p.Scopes, "ledgers:write") {
			return Decision{}, InsufficientScope("ledgers:write")
		}
		return Allow(), nil
	}
}

func scopeVerifier(_ context.Context, tok string) (Principal, error) {
	switch tok {
	case "reader":
		return Principal{Actor: "rob", Scopes: []string{"ledgers:read"}, Audience: bothAud}, nil
	case "writer":
		return Principal{Actor: "wes", Scopes: []string{"ledgers:read", "ledgers:write"}, Audience: bothAud}, nil
	}
	return Principal{}, ErrInvalidToken
}

func TestInsufficientScopeIsAChallengeOnTheAPI(t *testing.T) {
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	req := httptest.NewRequest("POST", "/ledgers", strings.NewReader(`{"text":"x"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer reader")
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	want := `Bearer error="insufficient_scope", scope="ledgers:write", resource_metadata="` + authMeta + `"`
	var p map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	if w.Code != 403 || w.Header().Get("WWW-Authenticate") != want || w.Header().Get("Cache-Control") != "no-store" || p["code"] != "insufficient_scope" || p["scope"] != "ledgers:write" {
		t.Fatalf("a reader creates: %d %v %v: %s", w.Code, w.Header(), p, w.Body)
	}
	if w := f.do("GET", "/ledgers", bearerOf("reader")...); w.Code != 200 {
		t.Errorf("a reader lists: %d %s", w.Code, w.Body)
	}
	// without WithAuth there is no principal: the rule denies, 403 forbidden, no challenge
	a, err := newApp(context.Background(), resourcesOf(t, Ledger{}), envOf(), io.Discard, newConfig([]Option{InMemory()}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	req = httptest.NewRequest("POST", "/ledgers", strings.NewReader(`{"text":"x"}`))
	req.Host, req.Header["Content-Type"] = "localhost", []string{"application/json"}
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	if rec.Code != 403 || strings.Contains(rec.Body.String(), "insufficient_scope") || rec.Header().Get("WWW-Authenticate") != "" {
		t.Errorf("no principal: %d %s", rec.Code, rec.Body)
	}
}

// The hop of /mcp to the API returns the 403 to the tool: the problem is in the document of the tool result. The HTTP challenge on
// /mcp itself is later (docs/mcp.md).
func TestInsufficientScopeReachesTheMCPToolAsAProblem(t *testing.T) {
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, "reader")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/ledgers")
	text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"text": "no"}})
	var got struct {
		Status   int
		Document map[string]any
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	if !isErr || got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "ledgers:write" {
		t.Errorf("the tool result: %v %s", isErr, text)
	}
}
