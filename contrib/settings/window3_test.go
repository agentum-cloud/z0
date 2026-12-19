// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// An MCP client reads a setting and patches it with the version it read: the overrides are an ordinary resource.
func TestMCPPatchesASetting(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: g.ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{"admin"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	href := "/settings/" + g.idOpen
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: map[string]any{
		"href": href, "control": "patch", "input": map[string]any{"value": "9"}, "version": 1}})
	if err != nil || res.IsError {
		t.Fatalf("patch: %v %+v", err, res)
	}
	var m map[string]any
	if code, body := do(t, g.ts.URL, "admin", "GET", href, ""); code != 200 || json.Unmarshal([]byte(body), &m) != nil || m["value"] != "9" {
		t.Fatalf("the patched setting: %d %s", code, body)
	}
	// the agent of a reader holds no scope to write: the hop returns the 403
	cr, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: g.ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{"reader"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cr.Close() }()
	if res, err = cr.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: map[string]any{
		"href": href, "control": "patch", "input": map[string]any{"value": "11"}, "version": 2}}); err == nil && !res.IsError {
		t.Fatalf("a reader patched a setting by MCP: %+v", res)
	}
	if _, body := do(t, g.ts.URL, "admin", "GET", href, ""); !strings.Contains(body, `"value":"9"`) {
		t.Fatalf("the value changed under a refused patch: %s", body)
	}
}

// The outbox handler on settings receives each change with its ids and metadata, and no value of a Redacted setting.
func TestTheChangeEventNamesTheChange(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	if code, body := do(t, g.ts.URL, "admin", "PATCH", "/settings/"+g.idSecret, `{"value":"\"a\""}`, "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("patch: %d %s", code, body)
	}
	got := map[string][]string{} // record id -> ops
	for len(got[g.idOpen])+len(got[g.idSecret]) < 3 {
		var e z0.Event
		select {
		case e = <-g.events:
		case <-time.After(pgtest.Patience):
			t.Fatalf("no event: %v", got)
		}
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), secret) || e.Resource != "setting" {
			t.Fatalf("event %s", b)
		}
		got[e.RecordID] = append(got[e.RecordID], string(e.Op))
	}
	if len(got[g.idOpen]) != 1 || len(got[g.idSecret]) != 2 {
		t.Fatalf("events by record: %v", got)
	}
}

// A client cannot take an override out of force: status is HookSet, so a body that names another value is the 400 generated, on patch.
func TestAClientCannotSetStatusByPatch(t *testing.T) {
	t.Parallel()
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	h.must(400, "ann", "PATCH", "/settings/"+id, `{"status":"inactive"}`)
	h.must(400, "ann", "PATCH", "/settings/"+id, `{"status":"inactive","value":"60"}`)
	_, m := h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "status") != "active" || str(m, "value") != "50" {
		t.Fatalf("a client took the override out of force: %v", m)
	}
	h.waitProbe("50 5")
}

// A restore brings an override back held to the bounds of the release that restores it.
func TestRestoreIsHeldToTheBoundsOfNow(t *testing.T) {
	t.Parallel()
	db := newPG(t)
	a := release(t, db, 100)
	id := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.page","value":"40"}`), "id")
	a.must(204, "ann", "DELETE", "/settings/"+id, ``)
	a.waitProbe("20 5 10")
	n := release(t, db, 30) // 40 is outside its bounds
	etag := `"2.z0"`        // created at version 1, deleted at 2
	if c, m := n.call("ann", "POST", "/settings/"+id+"/restore", ``, etag); c != 422 {
		t.Fatalf("a restore of an override outside the bounds: %d %v", c, m)
	}
	a.must(200, "ann", "POST", "/settings/"+id+"/restore", ``, etag)
	a.waitProbe("40 5 10")
}

// M2 of 18.24 (probe rev-1824-p1): a row the start of a narrower release stamped out_of_bounds, then deleted, is restored held to the
// bounds of the release that restores it, as an active row is: 422 on the narrow release, 200 on the wide one, where it is in force at
// once. A restore's hook only refuses, so the row keeps out_of_bounds until a start stamps it again: active at the next wide start.
func TestRestoreOfAnOutOfBoundsRowIsHeldToTheBoundsOfNow(t *testing.T) {
	t.Parallel()
	db := newPG(t)
	a := release(t, db, 100)
	id := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.page","value":"40"}`), "id")
	n := release(t, db, 30) // 40 is outside its bounds: its start stamps the row out_of_bounds
	status := func(h hi) string {
		_, m := h.call("ann", "GET", "/settings/"+id, "")
		return str(m, "status")
	}
	if s := status(n); s != "out_of_bounds" {
		t.Fatalf("after the narrow start: %s, want out_of_bounds", s)
	}
	a.must(204, "ann", "DELETE", "/settings/"+id, ``)
	a.waitProbe("20 5 10")
	etag := `"3.z0"` // created at version 1, stamped at 2, deleted at 3
	if c, m := n.call("ann", "POST", "/settings/"+id+"/restore", ``, etag); c != 422 {
		t.Fatalf("a restore of an out_of_bounds override outside the bounds: %d %v", c, m)
	}
	a.must(200, "ann", "POST", "/settings/"+id+"/restore", ``, etag)
	a.waitProbe("40 5 10")
	if got := n.probe(); got != "20 5 10" {
		t.Errorf("the narrow release after the restore: %s, want its default", got)
	}
	if s := status(a); s != "out_of_bounds" {
		t.Errorf("after the restore: %s, want the status kept until a start", s)
	}
	if s := status(release(t, db, 100)); s != "active" {
		t.Errorf("after the next wide start: %s, want active", s)
	}
}
