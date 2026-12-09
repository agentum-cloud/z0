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
	"testing"
)

// A Pinned note cannot be deleted or restored while it is pinned: its hook says so on a delete and a restore.
type Pinned struct{ Schema }

func (Pinned) Fields() []Field {
	return []Field{String("title").MaxLen(20), Bool("pinned").Default(false)}
}
func (Pinned) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if (req.Op == OpDelete || req.Op == OpRestore) && rec["pinned"] == true {
			return errors.New("a pinned note cannot be " + string(req.Op) + "d")
		}
		return nil
	}
}

// The hook of a delete refuses in REST, in /batch and in the MCP run tool, with its text, and the record stays.
func TestAHookRefusesADeleteInRESTBatchAndMCP(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Pinned{}}, append(allowAllSeed([]Interface{Pinned{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	c, b := asUser(a, "", "POST", "/pinneds", `{"title":"t","pinned":true}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	const text = "a pinned note cannot be deleted"
	if c, _, b := saleCall(t, "DELETE", ts.URL+"/pinneds/"+id, `"1"`, ""); c != 422 || !strings.Contains(b, text) {
		t.Errorf("delete: %d %s, want 422 with the text", c, b)
	}
	if c, b := asUser(a, "", "POST", "/batch", `{"operations":[{"resource":"pinneds","op":"delete","id":"`+id+`","if_match":1}]}`); c != 422 || !strings.Contains(b, text) {
		t.Errorf("batch: %d %s, want 422 with the text", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	if out, _ := tool(t, cs, "run", map[string]any{"href": "/pinneds/" + id, "control": "delete", "version": 1}); !strings.Contains(out, `"status":422`) || !strings.Contains(out, text) {
		t.Errorf("mcp delete: %s, want 422 with the text", out)
	}
	// the probe runs no Hook: the document still offers the delete the hook refuses (docs/policy.md: the offer is no promise)
	req, _ := http.NewRequest("GET", ts.URL+"/pinneds/"+id, nil)
	req.Header.Set("Accept", "application/vnd.z0+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if !strings.Contains(string(doc), `"delete"`) {
		t.Errorf("the document of a record whose delete the hook refuses: %s, want the delete control offered", doc)
	}
	if c, b := asUser(a, "", "GET", "/pinneds/"+id, ""); c != 200 {
		t.Errorf("the record after the refusals: %d %s, want it live", c, b)
	}
}
