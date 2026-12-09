// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// An agent reads a record with its target in one call: run search takes expand because the search control lists it, and open takes the
// href with the query; a name that is no edge is the 400 of the service, shown as it is.
func TestMCPExpandsAnEdgeInOneCall(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(handlerFor(t, []Interface{Customer{}, Invoice{}}))
	t.Cleanup(ts.Close)
	cs := mcpSession(t, ts.URL+"/mcp")
	id := func(text string) string {
		var got struct{ Document struct{ ID string } }
		if err := json.Unmarshal([]byte(text), &got); err != nil || got.Document.ID == "" {
			t.Fatalf("no id in %s", text)
		}
		return got.Document.ID
	}
	customers := hrefOf(t, cs, "/customers")
	text, isErr := tool(t, cs, "run", map[string]any{"href": customers, "control": "create", "input": map[string]any{"name": "Ada"}})
	if isErr {
		t.Fatal(text)
	}
	customer := id(text)
	invoices := hrefOf(t, cs, "/invoices")
	if text, isErr = tool(t, cs, "run", map[string]any{"href": invoices, "control": "create", "input": map[string]any{"total": 5, "customer_id": customer}}); isErr {
		t.Fatal(text)
	}
	for name, args := range map[string]map[string]any{
		"run":  {"href": invoices, "control": "search", "input": map[string]any{"expand": "customer"}},
		"open": {"href": invoices + "?expand=customer"},
	} {
		text, isErr := tool(t, cs, name, args)
		if isErr || !strings.Contains(text, `"_embedded":{"customer":{`) || !strings.Contains(text, `"name":"Ada"`) {
			t.Errorf("%s with expand: %v %s", name, isErr, text)
		}
	}
	if text, _ := tool(t, cs, "open", map[string]any{"href": invoices + "?expand=nope"}); !strings.Contains(text, `"status":400`) || !strings.Contains(text, "invalid_query") {
		t.Errorf("an expand that names no edge: %s", text)
	}
	if text, _ := tool(t, cs, "open", map[string]any{"href": customers}); strings.Contains(text, `"name":"expand"`) {
		t.Errorf("customers have no edge, yet their search control offers expand: %s", text)
	}
}
