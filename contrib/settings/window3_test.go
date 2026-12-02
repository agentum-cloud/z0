// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// An MCP client reads a setting and patches it with the version it read: the overrides are an ordinary resource.
func TestMCPPatchesASetting(t *testing.T) {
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
	g := newRig(t)
	if code, body := do(t, g.ts.URL, "admin", "PATCH", "/settings/"+g.idSecret, `{"value":"\"a\""}`, "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("patch: %d %s", code, body)
	}
	got := map[string][]string{} // record id -> ops
	for len(got[g.idOpen])+len(got[g.idSecret]) < 3 {
		var e z0.Event
		select {
		case e = <-g.events:
		case <-time.After(5 * time.Second):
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

// A client cannot make a proposal an override in force: status is kept by the module, on create and on patch.
func TestAClientCannotSetStatusByPatch(t *testing.T) {
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	h.call("ann", "PATCH", "/settings/"+id, `{"status":"active"}`)
	h.call("ann", "PATCH", "/settings/"+id, `{"status":"active","value":"60"}`)
	_, m := h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "status") != "inactive" || m["value"] != nil {
		t.Fatalf("a client put a proposal in force: %v", m)
	}
	if got := h.probe(); got != "10 5 false" {
		t.Fatalf("the probe says %q, want the default", got)
	}
}

// A restore brings an override back held to the bounds of the release that restores it.
func TestRestoreIsHeldToTheBoundsOfNow(t *testing.T) {
	newPG(t)
	a, probeA := release(t, 100)
	id := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.page","value":"40"}`), "id")
	a.must(204, "ann", "DELETE", "/settings/"+id, ``)
	waitPG(t, probeA, "20 5 10")
	n, _ := release(t, 30) // 40 is outside its bounds
	etag := `"2.z0"`       // created at version 1, deleted at 2
	if c, m := n.call("ann", "POST", "/settings/"+id+"/restore", ``, etag); c != 422 {
		t.Fatalf("a restore of an override outside the bounds: %d %v", c, m)
	}
	if c, m := releaseHighPage(t).call("ann", "POST", "/settings/"+id+"/restore", ``, etag); c != 422 || !strings.Contains(fmt.Sprint(m), "proposal_required") {
		t.Fatalf("a restore of an override whose key is now high impact: %d %v", c, m)
	}
	a.must(200, "ann", "POST", "/settings/"+id+"/restore", ``, etag)
	waitPG(t, probeA, "40 5 10")
}

// A reset by a proposal of a low-impact key removes the override: the row keeps no value (the default is never written).
func TestAResetByProposalWritesNoDefault(t *testing.T) {
	h := newHI(t)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.fixed","value":"9"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"reset"}`)
	if _, m := h.call("ann", "GET", "/settings/"+id, ""); m["value"] != nil || str(m, "status") != "inactive" || str(m, "proposal") != "none" {
		t.Fatalf("a reset left %v", m)
	}
}

// A reader without reveal is served while a release declares at most 60 open settings, and refused (fails closed) beyond.
func TestTheScopeOfAReaderHoldsSixtyOpenSettings(t *testing.T) {
	for n, want := range map[int]int{50: 200, 61: 403} {
		var decl []z0.AnySetting
		for i := 0; i < n; i++ {
			decl = append(decl, &z0.Setting[int]{Key: fmt.Sprintf("shop.many.k%d", i), Default: 1, Min: 0, Max: 9})
		}
		app, err := z0.New([]z0.Interface{settings.Setting{}}, append(settings.Options(), z0.WithSettings(decl...), z0.InMemory(), z0.WithAuth(aud, verifyAll, "https://idp.test"))...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(app)
		if code, body := do(t, ts.URL, "reader", "GET", "/settings", ""); code != want {
			t.Errorf("%d open settings: %d %s", n, code, body)
		}
		if code, body := do(t, ts.URL, "reveal", "GET", "/settings", ""); code != 200 {
			t.Errorf("%d open settings, a reveal reader: %d %s", n, code, body)
		}
		ts.Close()
		app.Close()
	}
}

// releaseHighPage is a release that declares shop.api.page high impact (it was low impact when an override was stored and deleted).
func releaseHighPage(t *testing.T) hi {
	t.Helper()
	page := &z0.Setting[int]{Key: "shop.api.page", Default: 20, Min: 1, Max: 100, Live: true, HighImpact: true}
	app, err := z0.New([]z0.Interface{settings.Setting{}}, append(settings.Options(), z0.WithSettings(page), z0.WithAuth(aud, verifyHI, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return hi{t, ts.URL}
}
