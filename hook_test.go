// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

var hookCalls atomic.Int64

// A Hooked has no rule; its hook fills the tag of a create and refuses the title "refuse".
type Hooked struct{ Schema }

func (Hooked) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("tag").MaxLen(50).Optional()}
}
func (Hooked) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookCalls.Add(1)
		if rec["title"] == "refuse" {
			return errors.New("the title is refused")
		}
		if req.Op == OpCreate {
			rec["tag"] = "hooked"
		}
		return nil
	}
}

// A Job is its owner's; its hook sets the owner of a create from the actor, and makes the record invalid when the title is "bad".
type Job struct{ Schema }

func (Job) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("owner").MaxLen(20).Optional().Filter(), Int("n").Optional()}
}
func (Job) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "" {
			return Deny(), nil
		}
		return Allow(Eq("owner", req.Actor)), nil
	}
}
func (Job) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookCalls.Add(1)
		if rec["title"] == "bad" {
			rec["n"] = "not a number"
		}
		if req.Op == OpCreate {
			rec["owner"] = req.Actor
		}
		return nil
	}
}

// The hook runs in /batch and in the MCP run tool, as it does on the resource path: they call the same engine.
func TestAHookRunsInBatchAndMCP(t *testing.T) {
	a, err := New([]Interface{Hooked{}}, append(allowAllSeed([]Interface{Hooked{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(path, body string) (int, string) {
		req, _ := http.NewRequest("POST", ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, b := do("/batch", `{"operations":[{"resource":"hookeds","op":"create","body":{"title":"t"}}]}`); c != 200 || !strings.Contains(b, `"tag":"hooked"`) {
		t.Errorf("batch create: %d %s, want the tag of the hook", c, b)
	}
	if c, b := do("/batch", `{"operations":[{"resource":"hookeds","op":"create","body":{"title":"refuse"}}]}`); c != 422 || !strings.Contains(b, `"hook_refused"`) || !strings.Contains(b, "the title is refused") {
		t.Errorf("batch refusal: %d %s, want 422 hook_refused", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/hookeds")
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "m"}}); isErr || !strings.Contains(text, `"tag":"hooked"`) {
		t.Errorf("mcp create: %v %s, want the tag of the hook", isErr, text)
	}
	if text, _ := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "refuse"}}); !strings.Contains(text, `"status":422`) || !strings.Contains(text, "hook_refused") {
		t.Errorf("mcp refusal: %s, want 422 hook_refused", text)
	}
}

// An idempotent replay runs neither the hook nor the rule; a Check that fails on the record the hook left is a 400 where the actor
// can get the record and a 404 where not.
func TestAHookHasOneRunAndItsCheckIsHidden(t *testing.T) {
	a, err := New([]Interface{Job{}}, append(allowAllSeed([]Interface{Job{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	before := hookCalls.Load()
	c, b := asUser(a, "alice", "POST", "/jobs", `{"title":"t"}`, "Idempotency-Key", "k1")
	if c != 201 || !strings.Contains(b, `"owner":"alice"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	if c2, b2 := asUser(a, "alice", "POST", "/jobs", `{"title":"t"}`, "Idempotency-Key", "k1"); c2 != 201 || b2 != b || hookCalls.Load() != before+1 {
		t.Errorf("replay: %d, %d calls of the hook, want the first answer and 1 call", c2, hookCalls.Load()-before)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "alice", "PATCH", "/jobs/"+id, `{"title":"bad"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, "invalid_record") {
		t.Errorf("the hook leaves an invalid record on a visible one: %d %s, want 400 invalid_record", c, b)
	}
	if c, b := asUser(a, "bob", "PATCH", "/jobs/"+id, `{"title":"bad"}`, "If-Match", `"1"`); c != 404 || strings.Contains(b, "invalid") {
		t.Errorf("the hook leaves an invalid record on an invisible one: %d %s, want 404", c, b)
	}
}

type wrongHook struct{ Schema }

func (wrongHook) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (wrongHook) Hook() func()    { return nil }

type nilHook struct{ Schema }

func (nilHook) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (nilHook) Hook() Hook      { return nil }

func TestAHookDeclarationFaults(t *testing.T) {
	for _, c := range []struct {
		s    Interface
		want string
	}{
		{wrongHook{}, `resource "wrong_hook": Hook is func(*z0.wrongHook) func() (receiver first), want func (wrongHook) Hook() z0.Hook`},
		{nilHook{}, `resource "nil_hook": Hook() returned no hook`},
	} {
		if _, err := New([]Interface{c.s}, append(allowAllSeed([]Interface{c.s}), InMemory())...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%T: %v, want %q", c.s, err, c.want)
		}
	}
}

func TestTheOpenAPIOfAHookedResourceHasItsRefusal(t *testing.T) {
	a, err := New([]Interface{Hooked{}}, append(allowAllSeed([]Interface{Hooked{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	req := httptest.NewRequest("GET", "/openapi.json", nil)
	req.Host = "localhost"
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if got := strings.Count(w.Body.String(), "the hook of the resource refused the record"); got < 3 { // create, update and patch
		t.Errorf("%d responses of a hook in the OpenAPI document, want 3 or more", got)
	}
}
