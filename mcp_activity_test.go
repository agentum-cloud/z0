// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMCPLivePauseAndActivity(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tuned{}, Bundle{}, MCPActivity{}}
	src := &fakeSource{m: map[string]json.RawMessage{"z0.mcp.log_enabled": []byte("true")}}
	opts := append(allowTables(schemas...), plugSettings(sMax), func(c *config) { c.settingSrc = src })
	app, ts := postgresApp(t, schemas, opts...)
	_, replica := postgresApp(t, schemas, opts...)
	ctx := app.carry(t.Context())
	cs := mcpSession(t, ts.URL+"/mcp")
	if out, bad := tool(t, cs, "open", map[string]any{"href": "/tuneds"}); bad {
		t.Fatal("open", out)
	}
	if _, bad := tool(t, cs, "run", map[string]any{"href": "/bundles", "control": "create", "input": map[string]any{}}); bad {
		t.Fatal("run")
	}
	// A Bundle writes itself and a Tuned in its Hook. Only one tool ran.
	if status, body := send(t, "GET", ts.URL+"/tuneds", "", ""); status != 200 || !strings.Contains(body, `"tag":`) {
		t.Fatal("the inner write is missing")
	}
	if _, bad := tool(t, cs, "open", map[string]any{"href": "/tuneds?unknown=private-payload"}); !bad {
		t.Fatal("invalid filter accepted")
	}
	if _, err := RecentMCP(ctx, 0); err == nil {
		t.Fatal("an unauthenticated reader got a report")
	}
	rows := app.activity.rows
	if len(rows) != 3 || rows[0].Tool != "open" || rows[0].Status != 200 || rows[1].Tool != "run" || rows[1].Result != "ok" || rows[1].Operation != "POST bundles" || rows[2].Result == "ok" || rows[0].Request == "" {
		t.Fatalf("%+v", rows)
	}
	if b, err := json.Marshal(rows); err != nil || strings.Contains(string(b), "private-payload") {
		t.Fatal("private data in log")
	}
	src.m["z0.mcp.http_enabled"] = []byte("false")
	if code, _ := send(t, "GET", replica.URL+"/mcp", "", ""); code != 503 {
		t.Fatal("a second replica kept serving", code)
	}
	if c, _ := send(t, http.MethodPost, ts.URL+"/mcp", "", ""); c != 503 {
		t.Fatalf("paused: %d", c)
	}
	if c, _ := send(t, http.MethodGet, ts.URL+"/tuneds", "", ""); c != 200 {
		t.Fatalf("other API: %d", c)
	}
	if got := app.activity.rows[3]; got.Tool != "http" || got.Status != 503 {
		t.Fatal(got)
	}
	_, restarted := postgresApp(t, schemas, opts...)
	if code, _ := send(t, "GET", restarted.URL+"/mcp", "", ""); code != 503 {
		t.Fatal("restart forgot the pause", code)
	}
	src.m = nil
	src.err = errors.New("unavailable")
	if code, _ := send(t, "GET", ts.URL+"/mcp", "", ""); code != 503 {
		t.Fatal("request admitted on settings failure", code)
	}
	src.err = nil
	app.snap.swap(ctx, nil)
	app.trimActivity()
	if out, bad := tool(t, cs, "open", map[string]any{"href": "/tuneds"}); bad {
		t.Fatal("resume", out)
	}
	if len(app.activity.rows) != 0 {
		t.Fatal("history after disabling logging")
	}
}

func TestMCPHistoryRetentionAndRedaction(t *testing.T) {
	t.Parallel()
	l := activityLog{rows: []MCPEvent{{At: time.Now().Add(-25 * time.Hour)}, {At: time.Now(), Sequence: 2}}}
	l.expire(time.Now(), true)
	if len(l.rows) != 1 || l.rows[0].Sequence != 2 {
		t.Fatal("retained old activity")
	}
	for _, s := range []string{"a@example.test", "https://example.test/?secret=123", "z0k_sensitive", "test\nline", strings.Repeat("a", 1000)} {
		if v := eventID(s); !strings.HasPrefix(v, "sha256-") || v != eventID(s) {
			t.Fatal("unsafe identity")
		}
	}
}

func TestMCPReportIsBoundedAndJudgedAtEveryRead(t *testing.T) {
	t.Parallel()
	schemas := []Interface{MCPActivity{}}
	src := withSource(map[string]string{"z0.mcp.log_enabled": "true"})
	app, _ := postgresApp(t, schemas, append(allowTables(schemas...), src)...)
	p := Principal{Actor: "ellen", Kind: KindPerson, Claims: map[string]any{"client_id": "assistant"}}
	ac := authConfig{}
	ctx := ac.into(app.carry(t.Context()), p)
	for i := 0; i < activityCap+3; i++ {
		app.recordMCP(ctx, "run", "POST batch", 403, true)
	}
	first, err := RecentMCP(ctx, 0)
	if err != nil || len(first.Events) != 25 || first.Next == 0 || first.Instance == "" {
		t.Fatalf("report: %v %d", err, len(first.Events))
	}
	e := first.Events[0]
	if e.Sequence != activityCap+3 || e.Actor != "ellen" || e.Client != "assistant" || e.Result != "denied" {
		t.Fatalf("event: %+v", e)
	}
	seen := len(first.Events)
	last := first.Next
	app.recordMCP(ctx, "http", "", 400, true)
	for last != 0 {
		page, err := RecentMCP(ctx, last)
		if err != nil || len(page.Events) == 0 || page.Events[0].Sequence >= last || page.Instance != first.Instance {
			t.Fatalf("continuation: %v", err)
		}
		seen += len(page.Events)
		last = page.Next
	}
	if seen != activityCap-1 {
		t.Fatalf("got %d entries", seen)
	}
	closed, _ := postgresApp(t, schemas, src)
	blocked := ac.into(closed.carry(t.Context()), p)
	closed.recordMCP(blocked, "open", "entry", 200, false)
	if report, err := RecentMCP(blocked, 0); err == nil || len(report.Events) != 0 {
		t.Fatal("a missing permission disclosed MCP events")
	}
}
