// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A login is unchecked only while its stored list is the module's whole list (ScopeCheck.lean models the login as the whole list): a login row whose
// list was narrowed (no path of the module does it; the rule does not rest on that) keeps its scopes and z0 holds it to them.
func TestANarrowedLoginIsHeldToItsScopes(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "narrow@example.com")
	login := s(tk, "access_token")
	if c, b, _ := r.do(t, "POST", "/notes", login, `{"name":"whole"}`); c != 201 {
		t.Fatalf("the login with the whole list creates: %d %v", c, b)
	}
	r.exec(t, `UPDATE identity.token SET scopes = ARRAY['notes:read','notes:list'] WHERE kind = 'access' AND client_id IS NULL`)
	if c, b, _ := r.do(t, "POST", "/notes", login, `{"name":"narrow"}`); c != 403 || b["code"] != "insufficient_scope" || b["scope"] != "notes:create" {
		t.Errorf("a login narrowed to notes:read and notes:list creates:%d %v", c, b)
	}
	if c, b, _ := r.do(t, "GET", "/notes", login, ""); c != 200 {
		t.Errorf("a login narrowed to notes:read and notes:list lists:%d %v", c, b)
	}
	if n := r.count(t, `SELECT count(*) FROM notes WHERE name = 'narrow'`); n != 0 {
		t.Errorf("a refused create wrote %d notes", n)
	}
}

// A token issued to an OAuth client is held by z0 to its scopes (Principal.CheckScopes), through the REST routes and through /mcp; a login's
// token is not (its scopes are all the module has and the app's rules read them). The Rule of "open" notes allows anyone, so only z0's own
// check can refuse. Spec rows: MCP index:424 (scopes are enforced), ASVS V10.3.2.
func TestAClientTokenIsHeldToItsScopesByZ0_RESTAndMCP(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "scope@example.com")
	client := func(token string, scopes ...string) string {
		tok := "z0at_" + token + strings.Repeat("Q", 43-len(token))
		r.exec(t, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, grant_id)
			SELECT sha256(convert_to($1, 'UTF8')), gen_random_uuid(), 'access', gen_random_uuid(), actor, $2::text[], ARRAY[$3, $4], now(), amr, now() + interval '1 hour', 'person', 'client-1', 'client-1', gen_random_uuid()
			FROM identity.token WHERE kind = 'access' AND client_id IS NULL LIMIT 1`, tok, scopes, resource, resource+"/mcp")
		return tok
	}
	lacking := client("a", "notes:read", "notes:write") // names no scope of a create
	holding := client("b", "notes:read", "notes:list", "notes:create")
	// the login's token is not checked
	if c, b, _ := r.do(t, "POST", "/notes", s(tk, "access_token"), `{"name":"open-login"}`); c != 201 {
		t.Errorf("a login creates: %d %v", c, b)
	}
	if c, b, _ := r.do(t, "POST", "/notes", lacking, `{"name":"open-a"}`); c != 403 || b["code"] != "insufficient_scope" || b["scope"] != "notes:create" {
		t.Errorf("a client token without the scope creates: %d %v", c, b)
	}
	if c, b, _ := r.do(t, "POST", "/notes", holding, `{"name":"open-b"}`); c != 201 {
		t.Errorf("a client token with the scope: %d %v", c, b)
	}
	call := func(token string, name string) string {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
			&mcp.StreamableClientTransport{Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{token}}}, nil)
		if err != nil {
			t.Fatalf("MCP: %v", err)
		}
		defer func() { _ = cs.Close() }()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "run", Arguments: map[string]any{"href": "/notes", "control": "create", "input": map[string]any{"name": name}}})
		if e, ok := errors.AsType[*jsonrpc.Error](err); ok { // the 403 of /mcp: the problem is the data of the error
			return e.Message + " " + string(e.Data)
		}
		if err != nil || len(res.Content) == 0 {
			t.Fatalf("run over MCP: %v %v", res, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if out := call(lacking, "open-c"); !strings.Contains(out, "insufficient_scope") || strings.Contains(out, `"status":201`) {
		t.Errorf("over /mcp, a token without the scope: %s", out)
	}
	if out := call(holding, "open-d"); !strings.Contains(out, `"status":201`) {
		t.Errorf("over /mcp, a token with the scope: %s", out)
	}
	if n := r.count(t, `SELECT count(*) FROM notes WHERE name IN ('open-a', 'open-c')`); n != 0 {
		t.Errorf("a refused create wrote %d notes", n)
	}
}
