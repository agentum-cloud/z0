// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A Doc belongs to a team; a Member puts a user in a team. The rule of Doc reads the memberships through the Reader.
type Doc struct{ Schema }

func (Doc) Fields() []Field {
	return []Field{String("title").MaxLen(50), Enum("team").Values("a", "b").Filter()}
}

func (Doc) Policy() Rule {
	return func(ctx context.Context, r Reader, req Request) (Decision, error) {
		if req.Actor == "" || req.Op == OpDelete {
			return Deny(), nil
		}
		ms, err := r.List("member", 10, Eq("user", req.Actor))
		if err != nil || len(ms) == 0 {
			return Deny(), err
		}
		return Allow(Eq("team", ms[0]["team"])), nil
	}
}

type Member struct{ Schema }

func (Member) Fields() []Field {
	return []Field{String("user").MaxLen(20), Enum("team").Values("a", "b")}
}
func (Member) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

type Label struct{ Schema } // no rule: closed once Doc has one

func (Label) Fields() []Field { return []Field{String("name").MaxLen(20)} }

func asUser(a *App, user, method, path, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req.WithContext(WithActor(req.Context(), user)))
	return w.Code, w.Body.String()
}

func TestAPolicyScopesByTheActorAndClosesTheRest(t *testing.T) {
	a, err := New([]Interface{Doc{}, Member{}, Label{}}, InMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, m := range []string{`{"user":"alice","team":"a"}`, `{"user":"bob","team":"b"}`} {
		if c, b := asUser(a, "x", "POST", "/members", m); c != http.StatusCreated {
			t.Fatalf("member: %d %s", c, b)
		}
	}
	if c, b := asUser(a, "alice", "POST", "/docs", `{"title":"t","team":"a"}`); c != 201 {
		t.Fatalf("alice creates in her team: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", "/docs", `{"title":"t","team":"b"}`); c != 403 || !strings.Contains(b, `"forbidden"`) {
		t.Errorf("alice creates in another team: %d %s", c, b)
	}
	if c, b := asUser(a, "bob", "GET", "/docs", ""); c != 200 || strings.Contains(b, `"t"`) {
		t.Errorf("bob lists: %d %s", c, b)
	}
	if c, _ := asUser(a, "alice", "GET", "/labels", ""); c != 403 {
		t.Errorf("a resource with no rule: %d", c)
	}
	if c, _ := asUser(a, "", "GET", "/docs", ""); c != 403 {
		t.Errorf("anonymous: %d", c)
	}
}

type Note2 struct{ Schema }

func (Note2) Fields() []Field { return []Field{String("title").MaxLen(50)} }
func (Note2) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpDelete {
			return Deny(), nil
		}
		return Allow(), nil
	}
}

// The delete a rule refuses is refused the same way on every surface: the resource path, POST /batch and the MCP run tool.
func TestAPolicyIsNotBypassedByBatchOrMCP(t *testing.T) {
	a, err := New([]Interface{Note2{}}, InMemory())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	post := func(method, path, body string, hdr ...string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	_, b := post("POST", "/note2s", `{"title":"keep"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); err != nil || rec.ID == "" {
		t.Fatalf("create: %s", b)
	}
	if c, b := post("DELETE", "/note2s/"+rec.ID, "", "If-Match", `"1.z0"`); c != 403 {
		t.Errorf("direct delete: %d %s", c, b)
	}
	ops := `{"operations":[{"resource":"note2s","op":"delete","id":"` + rec.ID + `","if_match":1}]}`
	if c, b := post("POST", "/batch", ops); c != 403 || !strings.Contains(b, `"forbidden"`) {
		t.Errorf("batch delete: %d %s", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	text, _ := tool(t, cs, "run", map[string]any{"href": "", "control": "batch", "input": map[string]any{"operations": []any{
		map[string]any{"resource": "note2s", "op": "delete", "id": rec.ID, "if_match": 1}}}})
	if !strings.Contains(text, `"status":403`) || !strings.Contains(text, "forbidden") {
		t.Errorf("mcp batch delete: %s", text)
	}
	href := hrefOf(t, cs, "/note2s") + "/" + rec.ID
	text, _ = tool(t, cs, "run", map[string]any{"href": href, "control": "delete", "version": 1})
	if !strings.Contains(text, `"status":403`) {
		t.Errorf("mcp delete: %s", text)
	}
	if c, b := post("GET", "/note2s/"+rec.ID, ""); c != 200 {
		t.Errorf("the record is gone: %d %s", c, b)
	}
}
