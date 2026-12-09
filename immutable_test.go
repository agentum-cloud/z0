// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A Contract's number is set by the create and never changed; Immutable twice and with a Default is fine.
type Contract struct{ Schema }

func (Contract) Fields() []Field {
	return []Field{String("number").MaxLen(20).Immutable().Immutable(), String("kind").MaxLen(20).Default("std").Immutable(), String("note").MaxLen(50).Optional()}
}

// The engine holds the field in /batch and in the MCP run tool as it does on the resource path: they share it.
func TestAnImmutableFieldIsKeptInBatchAndMCP(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Contract{}}, append(allowAllSeed([]Interface{Contract{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	c, b := asUser(a, "", "POST", "/contracts", `{"number":"N1"}`)
	if c != 201 || !strings.Contains(b, `"kind":"std"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/batch", `{"operations":[{"resource":"contracts","op":"patch","id":"`+id+`","if_match":1,"body":{"number":"N2"}}]}`); c != 400 || !strings.Contains(b, `"immutable"`) || !strings.Contains(b, "/number") {
		t.Errorf("batch: %d %s, want 400 immutable on /number", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	href := "/contracts/" + id
	if text, _ := tool(t, cs, "run", map[string]any{"href": href, "control": "patch", "version": 1, "input": map[string]any{"number": "N2"}}); !strings.Contains(text, `"status":400`) || !strings.Contains(text, "immutable") {
		t.Errorf("mcp patch: %s, want 400 immutable", text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "patch", "version": 1, "input": map[string]any{"note": "ok"}}); isErr || !strings.Contains(text, `"note":"ok"`) {
		t.Errorf("mcp patch of another field: %v %s, want it done", isErr, text)
	}
}
