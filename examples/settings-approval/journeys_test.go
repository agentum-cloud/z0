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

// with adds a row to the table name.
func with(t *testing.T, tables []map[string]any, name string, row map[string]any) {
	t.Helper()
	for _, tb := range tables {
		if tb["name"] == name {
			tbl := tb["table"].(map[string]any)
			tbl["rows"] = append(tbl["rows"].([]any), row)
			return
		}
	}
	t.Fatalf("no table %s", name)
}

// without drops the rows named keys from the table name.
func without(t *testing.T, tables []map[string]any, name string, keys ...string) {
	t.Helper()
	for _, tb := range tables {
		if tb["name"] != name {
			continue
		}
		tbl := tb["table"].(map[string]any)
		var kept []any
		for _, r := range tbl["rows"].([]any) {
			if k, _ := r.(map[string]any)["key"].(string); !contains(keys, k) {
				kept = append(kept, r)
			}
		}
		tbl["rows"] = kept
		return
	}
	t.Fatalf("no table %s", name)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (g *rig) reject(tok, id string) int { return g.patch(tok, id, `{"proposal":"rejected"}`) }

// A reset is a proposal like any change: it is approved by a person other than the proposer and confirmed. The setting is then inactive and
// every approval it had is still there to read: an approval is history, and the 409 `referenced` of a delete only says that approvals name it.
func TestAResetOfAConfirmedOverrideKeepsItsApprovalsReadable(t *testing.T) {
	g := newRig(t)
	id := g.listed("30") // one approval, of the proposal that set it
	if c := g.patch("alice", id, `{"proposal":"reset"}`); c != 200 {
		t.Fatalf("propose a reset: %d", c)
	}
	if c := g.patch("alice", id, `{"proposal":"none"}`); c != 403 {
		t.Errorf("the proposer confirms the reset: %d", c)
	}
	if c := g.patch("bob", id, `{"proposal":"none"}`); c != 403 {
		t.Errorf("a reset with no approval of its version: %d", c)
	}
	g.mustApprove("bob", id)
	if c := g.patch("bob", id, `{"proposal":"none"}`); c != 200 {
		t.Fatalf("confirm the reset: %d", c)
	}
	if m := g.get("/settings/" + id); m["value"] != nil || m["status"] != "inactive" {
		t.Fatalf("after the reset: %v", m)
	}
	_, body, _ := g.do("viewer", "GET", "/setting_approvals", "")
	if n := strings.Count(body, `"setting_id":"`+id+`"`); n != 2 {
		t.Errorf("the approvals of the setting read after its reset: %d, want 2: %s", n, body)
	}
}

// A rejection is decided like a confirm, by a person acting for themselves; an agent does not reject. The proposer withdraws their own
// proposal, an agent included, and the row stays for a new proposal.
func TestRejectIsDecidedLikeConfirmAndTheProposerWithdraws(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	if c := g.reject("bot", id); c != 403 {
		t.Errorf("an agent rejects: %d", c)
	}
	if c := g.reject("bob", id); c != 200 {
		t.Fatalf("a second person rejects: %d", c)
	}
	if p, _ := g.state(id); p != "rejected" {
		t.Fatalf("after the rejection: %s", p)
	}
	if c := g.patch("alice", id, `{"proposal":"set","proposed_value":"30"}`); c != 200 {
		t.Fatalf("propose again: %d", c)
	}
	if c := g.reject("alice", id); c != 200 {
		t.Fatalf("the proposer withdraws: %d", c)
	}
	if p, _ := g.state(id); p != "rejected" {
		t.Fatalf("after the withdrawal: %s", p)
	}

	_, m = g.propose("bot", "shop.api.burst", "9")
	if c := g.reject("bot", m["id"].(string)); c != 200 {
		t.Errorf("an agent withdraws what it proposed: %d", c)
	}
}

// A DELETE of a pending proposal ends it, so it is a reject by another road and the rows judge it as one: an agent that did not propose it
// is refused as it is for the reject, a second person ends it, and the proposer withdraws it. A delete of a record with nothing pending is
// the plain write row's.
func TestADeleteOfAPendingProposalIsARejectByAnotherRoad(t *testing.T) {
	g := newRig(t)
	remove := func(tok, id string) int {
		t.Helper()
		_, _, h := g.do("alice", "GET", "/settings/"+id, "")
		code, _, _ := g.do(tok, "DELETE", "/settings/"+id, "", "If-Match", h.Get("ETag"))
		return code
	}
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	if c := remove("bot", id); c != 403 {
		t.Fatalf("an agent deletes a pending proposal of a person: %d (an ungated reject)", c)
	}
	if p, _ := g.state(id); p != "set" {
		t.Fatalf("the proposal went: %s", p)
	}
	if c := remove("bob", id); c/100 != 2 {
		t.Fatalf("a second person ends the pending proposal by a delete: %d", c)
	}
	_, m = g.propose("alice", "shop.api.burst", "9")
	if c := remove("alice", m["id"].(string)); c/100 != 2 {
		t.Fatalf("the proposer withdraws their own proposal by a delete: %d", c)
	}
	_, m = g.propose("bot", "shop.api.max", "70")
	if c := remove("bot", m["id"].(string)); c/100 != 2 {
		t.Fatalf("an agent withdraws what it proposed by a delete: %d", c)
	}
	if c, m := g.set("alice", "shop.api.max@eu", "80"); c != 201 {
		t.Fatalf("a plain setting: %d %v", c, m)
	} else if c := remove("bot", m["id"].(string)); c/100 != 2 {
		t.Fatalf("a delete with nothing pending is the write row's: %d", c)
	}
}

// Only the proposer now withdraws: whoever replaced the proposal is the proposer, and the one who proposed before, or only stood behind the
// proposal as its `via`, withdraws nothing.
func TestOnlyTheCurrentProposerWithdraws(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("bot", "shop.api.page", "30")
	id := m["id"].(string)
	if c := g.patch("bob", id, `{"proposal":"set","proposed_value":"31"}`); c != 200 || g.get("/settings/" + id)["proposed_by"] != "bob" {
		t.Fatalf("bob replaces the proposal: %d", c)
	}
	if c := g.reject("bot", id); c != 403 {
		t.Errorf("an earlier proposer, replaced, withdraws: %d", c)
	}
	if c := g.reject("bob", id); c != 200 {
		t.Errorf("the current proposer withdraws: %d", c)
	}

	_, m = g.propose("viabot", "shop.api.burst", "9") // alice, through bot
	id = m["id"].(string)
	if c := g.patch("bob", id, `{"proposal":"set","proposed_value":"10"}`); c != 200 {
		t.Fatalf("bob replaces the proposal: %d", c)
	}
	if c := g.reject("bot", id); c != 403 {
		t.Errorf("an agent that was only the via of an earlier proposal withdraws: %d", c)
	}
}

// A deny row on a listed move refuses it for who it names, a confirm and a reject, and the move of a person is not what it names. The
// proposer's withdrawal is a row of the example, not a floor: this deny row leaves it out by a condition on `proposed_by`, and `proposed_by`
// can be NULL. A NULL never lifts a deny row: an undetermined condition is a refusal. The `any[eq null, ne actor]` guard only turns that
// undetermined refusal into a forbidden one that names the row.
func TestADenyRowOnAListedMoveRefusesIt(t *testing.T) {
	g := variant(t, func(tables []map[string]any) {
		without(t, tables, "settings-access", "own-proposal-via", "pending-delete") // the table is at 64 conditions; the variant drops own-proposal-via (4) and pending-delete (7) and adds 6, 59 under 64
		with(t, tables, "settings-access", map[string]any{"key": "no-agent-decides", "then": map[string]any{"effect": "deny"}, "when": map[string]any{"all": []any{
			map[string]any{"field": "$request.action", "in": []any{"confirm", "reject"}},
			map[string]any{"field": "$request.kind", "eq": "agent"},
			map[string]any{"any": []any{
				map[string]any{"field": "$old.proposed_by", "eq": nil},
				map[string]any{"field": "$old.proposed_by", "ne": map[string]any{"ref": "$actor.id"}}}}}}})
	})
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	g.mustApprove("bob", id)
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	for _, body := range []string{`{"proposal":"none","proposed_value":"30"}`, `{"proposal":"rejected"}`} {
		c, b, _ := g.do("bot", "PATCH", "/settings/"+id, body, "If-Match", h.Get("ETag"))
		refused(t, "an agent: "+body, c, b, "no-agent-decides")
	}
	if p, _ := g.state(id); p != "set" {
		t.Fatalf("a refused move changed the proposal: %s", p)
	}
	if c := g.confirm("bob", id, "30"); c != 200 {
		t.Errorf("a person is not what the deny row names: %d", c)
	}
	// The proposer's own withdrawal is the allow row `proposer-withdraws`, and the deny row above does not name it.
	_, m = g.propose("bot", "shop.api.burst", "9")
	bid := m["id"].(string)
	if c := g.reject("bot", bid); c != 200 {
		t.Errorf("the proposer withdraws under the deny row: %d", c)
	}
	if p, _ := g.state(bid); p != "rejected" {
		t.Errorf("after the withdrawal: %s", p)
	}
}

// A company of one: with no row that keeps the proposer from approving and confirming, the proposer does both, and the approval is still
// needed.
func TestACompanyOfOneApprovesAndConfirmsItsOwnChange(t *testing.T) {
	g := variant(t, func(tables []map[string]any) {
		without(t, tables, "settings-access", "own-proposal", "own-proposal-via")
		without(t, tables, "setting-approvals-access", "own-proposal")
	})
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	if c := g.confirm("alice", id, "30"); c != 403 {
		t.Fatalf("a confirm with no approval: %d", c)
	}
	g.mustApprove("alice", id)
	if c := g.confirm("alice", id, "30"); c != 200 {
		t.Fatalf("the proposer confirms their own change: %d", c)
	}
	if v := g.value(id); v != "30" {
		t.Errorf("the change did not apply: %q", v)
	}
}
