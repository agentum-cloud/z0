// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

// Ledger is the example of docs/auth.md ("Scopes: a hook asks, the client steps up"): its hook asks for ledgers:write on a write of a
// principal, and its rows (actorRows) let an actor in and nobody without one (stdio has no principal: deny, never allow because no
// scope was found to check).
type Ledger struct{ Schema }

func (Ledger) Fields() []Field { return []Field{String("text").MaxLen(50)} }
func (Ledger) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		if p, ok := PrincipalFrom(ctx); ok && !slices.Contains(p.Scopes, "ledgers:write") {
			return InsufficientScope("ledgers:write")
		}
		return nil
	}
}

func scopeVerifier(_ context.Context, tok string) (Principal, error) {
	switch tok {
	case "reader":
		return Principal{Actor: "rob", Scopes: []string{"ledgers:list", "ledgers:read"}, Audience: bothAud}, nil
	case "writer":
		return Principal{Actor: "wes", Scopes: []string{"ledgers:list", "ledgers:read", "ledgers:create", "ledgers:write"}, Audience: bothAud}, nil // ledgers:list and :read are names of the catalogue: the token is checked, so it holds the create too
	}
	return Principal{}, ErrInvalidToken
}

func TestInsufficientScopeIsAChallengeOnTheAPI(t *testing.T) {
	t.Parallel()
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
	// without WithAuth there is no principal: the rows deny, 403 forbidden, no challenge
	a, err := newApp(context.Background(), resourcesOf(t, Ledger{}), envOf(), io.Discard, newConfig(append(append([]Option(nil), allowAllSeed([]Interface{Ledger{}})...), pgStore(t, []Interface{Ledger{}}, allowAllSeed([]Interface{Ledger{}})...))))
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

// stepUpHandler is the OAuth handler of an SDK client: it keeps the refusal it was given and steps up to the writer's token.
type stepUpHandler struct {
	token              string
	asked, status      int
	challenge, caching string
}

func (h *stepUpHandler) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: h.token}), nil
}

func (h *stepUpHandler) Authorize(_ context.Context, _ *http.Request, res *http.Response) error {
	h.asked, h.status, h.challenge, h.caching, h.token = h.asked+1, res.StatusCode, res.Header.Get("WWW-Authenticate"), res.Header.Get("Cache-Control"), "writer"
	return res.Body.Close()
}

// MCP authorization, index-36: a tool call refused for scopes answers HTTP 403 with the challenge of /mcp, the client steps up and
// sends the call again, and that writes once: a refusal writes nothing and is not kept as the answer of the Idempotency-Key.
func TestAScopeRefusalOnMCPIsA403TheClientStepsUpFrom(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	h := &stepUpHandler{token: "reader"}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", OAuthHandler: h}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	create := map[string]any{"href": hrefOf(t, cs, "/ledgers"), "control": "create", "input": map[string]any{"text": "once"}, "key": "k-1"}
	text, isErr := tool(t, cs, "run", create)
	want := `Bearer error="insufficient_scope", scope="ledgers:write", resource_metadata="` + authMeta + `/mcp"`
	if h.asked != 1 || h.status != 403 || h.challenge != want || h.caching != "no-store" {
		t.Errorf("the refusal on /mcp: asked %d, %d %q %q", h.asked, h.status, h.challenge, h.caching)
	}
	if isErr || !strings.Contains(text, `"status":201`) {
		t.Fatalf("the call sent again with the same key: %v %s", isErr, text)
	}
	if again, _ := tool(t, cs, "run", create); !strings.Contains(again, `"status":201`) {
		t.Errorf("the key again: %s", again)
	}
	if list, _ := tool(t, cs, "open", map[string]any{"href": create["href"]}); strings.Count(list, `"text":"once"`) != 1 {
		t.Errorf("one record is written: %s", list)
	}
}

type toolRefusal struct {
	Status   int
	Document map[string]any
}

// refusedRun calls run for a session with no OAuth handler, wants the JSON-RPC error of a scope refusal and gives its data.
func refusedRun(t *testing.T, cs *mcp.ClientSession, args map[string]any) (got toolRefusal) {
	t.Helper()
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: args})
	e, ok := errors.AsType[*jsonrpc.Error](err)
	if !ok || e.Code != -32010 {
		t.Fatalf("want the JSON-RPC error -32010, got %v", err)
	}
	if err := json.Unmarshal(e.Data, &got); err != nil {
		t.Fatalf("%v: %s", err, e.Data)
	}
	return got
}

// Without an OAuth handler the refused call is a JSON-RPC error that holds the problem, and the connection lives.
func TestAScopeRefusalOnMCPIsAJSONRPCErrorAndTheSessionLives(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, "reader")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/ledgers")
	got := refusedRun(t, cs, map[string]any{"href": href, "control": "create", "input": map[string]any{"text": "no"}})
	if got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "ledgers:write" {
		t.Errorf("the data: %v", got)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); isErr {
		t.Errorf("the next call on the session: %s", text)
	}
}

// A plain 403 stays a tool result, and so does a scope refusal where there is no challenge to send (no WithAuth: nothing to step up);
// an answer that holds a JSON-RPC batch keeps its 200, since sending it again would repeat the calls that wrote.
func TestOnlyASingleScopeRefusalWithAChallengeIsLifted(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeToken, []Interface{AskedTwice{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	call := func(token, body string) (int, string, string) {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString([]byte(token)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Protocol-Version", "2025-03-26")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("WWW-Authenticate"), string(b)
	}
	run := func(id int, note string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"run","arguments":{"href":"/asked_twices","control":"create","input":{"note":%q}}}}`, id, note)
	}
	if c, ch, b := call("u|asked_twices:list asked_twices:read", run(1, "n")); c != 403 || !strings.Contains(ch, `scope="asked_twices:create"`) || !strings.Contains(b, "-32010") {
		t.Errorf("one refused call: %d %q %s", c, ch, b)
	}
	// 33 scopes: no challenge, so a plain 403 in a tool result
	if c, ch, b := call("u|asked_twices:list asked_twices:read", run(1, "many")); c != 200 || ch != "" || !strings.Contains(b, "forbidden") || strings.Contains(b, "-32010") {
		t.Errorf("a plain 403: %d %q %s", c, ch, b)
	}
	c, ch, b := call("u|asked_twices:create", "["+run(1, "n")+","+run(2, "ask-x")+"]")
	if c != 200 || ch != "" || !strings.Contains(b, "-32010") || !strings.Contains(b, `201`) {
		t.Errorf("a batch with one refused call: %d %q %s", c, ch, b)
	}
}
