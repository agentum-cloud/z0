package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// variant is a rig whose first tables are those of policy/seed.json after edit has changed them: the rows are data, so a variation of the
// rules is a variation of the file.
func variant(t *testing.T, edit func(tables []map[string]any)) *rig {
	t.Helper()
	raw, err := os.ReadFile("policy/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	var tables []map[string]any
	if err := json.Unmarshal(raw, &tables); err != nil {
		t.Fatal(err)
	}
	edit(tables)
	raw, err = json.Marshal(tables)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return newRigWith(t, path)
}

// tableOf is the table of the entry name of the seed.
func tableOf(t *testing.T, tables []map[string]any, name string) map[string]any {
	t.Helper()
	for _, tb := range tables {
		if tb["name"] == name {
			return tb["table"].(map[string]any)
		}
	}
	t.Fatalf("no table %s", name)
	return nil
}

// A deny row of the app's own refuses a run that a request has approved: the votes are one condition among the rows, never a pass. The row
// names who it refuses (an agent's patch) and the run of a person is not what it names.
func TestAnAppsDenyRowRefusesAnApprovedRun(t *testing.T) {
	t.Parallel()
	g := variant(t, func(tables []map[string]any) {
		tbl := tableOf(t, tables, "settings-access")
		tbl["rows"] = append(tbl["rows"].([]any), map[string]any{"key": "no-agent-patches", "then": map[string]any{"effect": "deny"}, "when": map[string]any{"all": []any{
			map[string]any{"field": "$request.action", "in": []any{"patch"}},
			map[string]any{"field": "$request.kind", "eq": "agent"}}}})
	})
	id := g.listed("30")
	r := g.ask("bot", "patch_setting", id, `{"value":"40"}`)
	g.mustVote("alice", r)
	c, b := g.cited("bot", "PATCH", "/settings/"+id, `{"value":"40"}`, r)
	refused(t, "an agent's run of an approved request", c, b, "no-agent-patches")
	if g.status(r) != "open" || g.value(id) != "30" {
		t.Fatalf("a refused run changed something: request %s, value %q", g.status(r), g.value(id))
	}
	r2 := g.ask("alice", "patch_setting", id, `{"value":"40"}`)
	g.mustVote("bob", r2)
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"40"}`, r2); c != 200 {
		t.Errorf("a person is not what the deny row names: %d %s", c, b)
	}
}

// A company of one: with no condition that keeps the requester from voting on their own request, the requester votes and runs their own
// change, and the vote is still needed.
func TestACompanyOfOneVotesOnItsOwnRequest(t *testing.T) {
	t.Parallel()
	g := variant(t, func(tables []map[string]any) {
		in := tableOf(t, tables, "settings-access")["inputs"].([]any)[0].(map[string]any)
		where := in["value"].(map[string]any)["count"].(map[string]any)["where"].(map[string]any)
		where["all"] = where["all"].([]any)[:2] // the request, the verdict; not "by_author is false"
	})
	id := g.listed("30")
	r := g.ask("alice", "patch_setting", id, `{"value":"60"}`)
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, r); c != 403 {
		t.Fatalf("a run with no vote: %d %s", c, b)
	}
	g.mustVote("alice", r)
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, r); c != 200 {
		t.Fatalf("the requester runs their own approved change: %d %s", c, b)
	}
	if v := g.value(id); v != "60" {
		t.Errorf("the change did not apply: %q", v)
	}
}

// Only the requester cancels a request, and a cancelled one is closed: no vote is taken and no run is let through.
func TestTheRequesterCancelsAndTheRunIsRefused(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	r := g.ask("alice", "patch_setting", id, `{"value":"60"}`)
	g.mustVote("bob", r)
	_, _, h := g.do("alice", "GET", "/approval_requests/"+r, "")
	if c, b, _ := g.do("bob", "POST", "/approval_requests/"+r+"/cancel", "", "If-Match", h.Get("ETag")); c != 403 {
		t.Errorf("another account cancels: %d %s", c, b)
	}
	if c, b, _ := g.do("alice", "POST", "/approval_requests/"+r+"/cancel", "", "If-Match", h.Get("ETag")); c != 200 {
		t.Fatalf("the requester cancels: %d %s", c, b)
	}
	if s := g.status(r); s != "cancelled" {
		t.Fatalf("the request is %s, want cancelled", s)
	}
	if c, b := g.vote("carol", r); c != 422 || !strings.Contains(b, "request_closed") {
		t.Errorf("a vote on a cancelled request: %d %s", c, b)
	}
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, r); c != 409 || !strings.Contains(b, "approval_refused") {
		t.Errorf("the run of a cancelled request: %d %s", c, b)
	}
}
