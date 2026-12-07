package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// listed makes shop.api.page hold value, by the one way a listed key can: proposed by alice, approved and confirmed by bob.
func (g *rig) listed(value string) (id string) {
	g.t.Helper()
	code, m := g.propose("alice", "shop.api.page", value)
	if code != 201 {
		g.t.Fatalf("propose: %d %v", code, m)
	}
	id = m["id"].(string)
	g.mustApprove("bob", id)
	if c := g.confirm("bob", id, value); c != 200 {
		g.t.Fatalf("confirm: %d", c)
	}
	return id
}

func (g *rig) value(id string) string {
	g.t.Helper()
	_, v := g.state(id)
	return v
}

// deletedVersion reads the version of a deleted setting from the database: the API answers no record to read it from.
func (g *rig) deletedVersion(id string) (v int) {
	g.t.Helper()
	c, err := pgx.Connect(context.Background(), g.dsn)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if err := c.QueryRow(context.Background(), `SELECT version FROM settings WHERE id = $1`, id).Scan(&v); err != nil {
		g.t.Fatal(err)
	}
	return v
}

// refused is a write that the row of the policy names must refuse.
func refused(t *testing.T, what string, code int, body, row string) {
	t.Helper()
	if code != 403 || !strings.Contains(body, `"row":"`+row) {
		t.Errorf("%s: %d %s, want 403 by the row %s", what, code, body, row)
	}
}

// A confirm applies the proposed value of the version the counted approval cites, never a value of its body.
func TestConfirmAppliesApproved(t *testing.T) {
	g := newRig(t)
	code, m := g.propose("alice", "shop.api.page", "30")
	if code != 201 || m["proposal"] != "set" || m["value"] != nil {
		t.Fatalf("propose: %d %v", code, m)
	}
	id := m["id"].(string)
	if c := g.confirm("bob", id, "30"); c != 403 {
		t.Errorf("confirm with no approval: %d", c)
	}
	g.mustApprove("bob", id)
	if c := g.patch("bob", id, `{"proposal":"none","value":"99"}`); c != 200 {
		t.Fatalf("confirm: %d", c)
	}
	if p, v := g.state(id); p != "none" || v != "30" {
		t.Errorf("after the confirm: %s %q, want none 30", p, v)
	}
}

// Only the version the setting has now can be approved.
func TestApprovalFutureVersionRefused(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	for _, v := range []int{g.version(id) + 1, g.version(id) - 1} {
		c, b := g.approve("bob", id, v)
		refused(t, "an approval of another version", c, b, "stale-version")
	}
}

// A new proposal after the approval leaves the approval counting nothing.
func TestApprovalStaleAfterEdit(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	g.mustApprove("bob", id)
	if c := g.patch("alice", id, `{"proposed_value":"50"}`); c != 200 {
		t.Fatalf("a new proposal: %d", c)
	}
	if c := g.confirm("bob", id, "50"); c != 403 {
		t.Errorf("confirm on the approval of the earlier proposal: %d", c)
	}
	if v := g.value(id); v != "" {
		t.Errorf("value %q", v)
	}
	g.mustApprove("bob", id)
	if c := g.confirm("bob", id, "50"); c != 200 {
		t.Errorf("confirm after approving again: %d", c)
	}
}

// An approval is never changed or restored, and one actor approves one version once. Only who made it withdraws it, and a withdrawn
// approval counts nothing.
func TestApprovalAppendOnly(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	c, b := g.approve("bob", id, g.version(id))
	var a map[string]any
	_ = json.Unmarshal([]byte(b), &a)
	if c != 201 {
		t.Fatalf("approve: %d %s", c, b)
	}
	if c, b := g.approve("bob", id, g.version(id)); c != 409 {
		t.Errorf("a second approval of one version by one actor: %d %s", c, b)
	}
	path := "/setting_approvals/" + a["id"].(string)
	_, _, h := g.do("bob", "GET", path, "")
	if c, b, _ := g.do("bob", "PATCH", path, `{"reason":"x"}`, "If-Match", h.Get("ETag")); c < 400 {
		t.Errorf("an approval changed: %d %s", c, b)
	}
	if c, b, _ := g.do("alice", "DELETE", path, "", "If-Match", h.Get("ETag")); c < 400 {
		t.Errorf("another actor withdraws it: %d %s", c, b)
	}
	if c, b, _ := g.do("bob", "DELETE", path, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("withdraw: %d %s", c, b)
	}
	if c, b, _ := g.do("bob", "POST", path+"/restore", ""); c < 400 {
		t.Errorf("a withdrawn approval restored: %d %s", c, b)
	}
	if c := g.confirm("bob", id, "30"); c != 403 {
		t.Errorf("confirm on a withdrawn approval: %d", c)
	}
}

// One actor approves one version once, by the unique index (setting, record_version, created_by), with no read of the Hook: a second
// approval is the 409 of any unique index, and eight sent at once by one actor leave one.
func TestApprovalOncePerActor(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	g.mustApprove("bob", id)
	if c, b := g.approve("bob", id, g.version(id)); c != 409 || !strings.Contains(b, "unique_conflict") {
		t.Errorf("a second approval of one version by one actor: %d %s", c, b)
	}
	_, m = g.propose("alice", "shop.api.burst", "9")
	id = m["id"].(string)
	v := g.version(id)
	codes := make([]int, 8)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			r, _ := http.NewRequest("POST", g.url+"/setting_approvals", strings.NewReader(fmt.Sprintf(`{"setting_id":%q,"record_version":%d}`, id, v)))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer bob")
			if resp, err := http.DefaultClient.Do(r); err == nil {
				codes[i] = resp.StatusCode
				_ = resp.Body.Close()
			}
		})
	}
	wg.Wait()
	if slices.Sort(codes); codes[0] != 201 || codes[1] != 409 || codes[len(codes)-1] != 409 {
		t.Errorf("eight approvals of one version by one actor at once: %v", codes)
	}
	if n := g.scalar(`SELECT count(*)::text FROM setting_approvals WHERE setting_id = $1`, id); n != "1" {
		t.Errorf("%s approvals stored, want 1", n)
	}
}

// A listed key is never written directly: not by a create, a patch or a patch that rides a reject; another key is.
func TestNeedsApprovalRow(t *testing.T) {
	g := newRig(t)
	c, b, _ := g.do("alice", "POST", "/settings", `{"key":"shop.api.burst","value":"9"}`)
	refused(t, "a direct create", c, b, "needs-approval")
	c, b, _ = g.do("alice", "POST", "/settings", `{"key":"shop.api.page@eu","value":"9"}`)
	refused(t, "a direct create of a qualified key", c, b, "needs-approval")
	if code, m := g.set("alice", "shop.api.max", "100"); code != 201 || m["status"] != "active" {
		t.Errorf("a key no row lists: %d %v", code, m)
	}
	id := g.listed("30")
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	c, b, _ = g.do("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, "If-Match", h.Get("ETag"))
	refused(t, "a direct patch", c, b, "needs-approval")
	if c := g.patch("alice", id, `{"proposed_value":"60","proposal":"set"}`); c != 200 {
		t.Fatalf("propose over a value in force: %d", c)
	}
	_, _, h = g.do("alice", "GET", "/settings/"+id, "")
	c, b, _ = g.do("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, "If-Match", h.Get("ETag"))
	refused(t, "a direct patch with a proposal pending", c, b, "needs-approval")
	if v := g.value(id); v != "30" {
		t.Errorf("value %q, want 30", v)
	}
}

// A delete of an override in force resets it, so a listed key takes a proposed reset that is approved and confirmed.
func TestDeleteOfAListedKeyNeedsApproval(t *testing.T) {
	g := newRig(t)
	id := g.listed("30")
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	c, b, _ := g.do("alice", "DELETE", "/settings/"+id, "", "If-Match", h.Get("ETag"))
	refused(t, "a delete in force", c, b, "needs-approval")
	if c := g.patch("alice", id, `{"proposal":"reset"}`); c != 200 {
		t.Fatalf("propose a reset: %d", c)
	}
	if c := g.patch("bob", id, `{"proposal":"none"}`); c != 403 {
		t.Errorf("confirm a reset with no approval: %d", c)
	}
	g.mustApprove("bob", id)
	if c := g.patch("bob", id, `{"proposal":"none"}`); c != 200 {
		t.Fatalf("confirm the reset: %d", c)
	}
	if m := g.get("/settings/" + id); m["value"] != nil || m["status"] != "inactive" {
		t.Errorf("after the reset: %v", m)
	}
}

// A restore brings an override back into force, so a listed key's is refused.
func TestRestoreOfAListedKeyNeedsApproval(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	c, b := g.approve("bob", id, g.version(id))
	if c != 201 {
		t.Fatalf("approve: %d %s", c, b)
	}
	if c := g.confirm("bob", id, "30"); c != 200 {
		t.Fatalf("confirm: %d", c)
	}
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	// the approvals go first (a record that live records name is not deleted), then the row as the operator's own SQL would: the API refuses it
	g.sql(`UPDATE settings SET deleted_at = now() WHERE id = $1`, id)
	code, body, _ := g.do("alice", "POST", "/settings/"+id+"/restore", "", "If-Match", h.Get("ETag"))
	refused(t, "a restore of an override in force", code, body, "needs-approval")
}

// A setting that a live approval names is not deleted. Once the approval is withdrawn it is, and a restore brings the proposal back but
// not the approval, so nothing confirms it.
func TestDeleteAndRestoreCarryNoApproval(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.burst", "9")
	id := m["id"].(string)
	c, b := g.approve("bob", id, g.version(id))
	var a map[string]any
	_ = json.Unmarshal([]byte(b), &a)
	if c != 201 {
		t.Fatalf("approve: %d %s", c, b)
	}
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	if c, b, _ := g.do("alice", "DELETE", "/settings/"+id, "", "If-Match", h.Get("ETag")); c != 409 {
		t.Fatalf("delete a setting with a live approval: %d %s", c, b)
	}
	path := "/setting_approvals/" + a["id"].(string)
	_, _, ah := g.do("bob", "GET", path, "")
	if c, b, _ := g.do("bob", "DELETE", path, "", "If-Match", ah.Get("ETag")); c != 204 {
		t.Fatalf("withdraw: %d %s", c, b)
	}
	if c, b, _ := g.do("alice", "DELETE", "/settings/"+id, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("delete a first proposal: %d %s", c, b)
	}
	if c, b, _ := g.do("alice", "POST", "/settings/"+id+"/restore", "", "If-Match", fmt.Sprintf(`"%d"`, g.deletedVersion(id))); c != 200 {
		t.Fatalf("restore it: %d %s", c, b)
	}
	if c := g.confirm("bob", id, "9"); c != 403 {
		t.Errorf("confirm after a delete and a restore: %d", c)
	}
}

// The operator's force of a key is outside the rows (docs/settings.md), and it does not carry an approval over: it bumps the version and
// clears the proposal, so what was approved before it applies nothing, and the next proposal needs approvals of its own version.
func TestForceCarriesNoApprovalOver(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	g.mustApprove("bob", id)
	const logged = `SELECT count(*)::text FROM z0_operator_log WHERE reason = 'test'`
	before := g.scalar(logged)
	cmd := exec.Command(os.Args[0], "settings", "force", "-reason", "test", "shop.api.page", "70")
	cmd.Env = append(os.Environ(), "SETTINGS_APP=1", "Z0_STORE=", "DATABASE_URL="+g.dsn) // the child's own environment, not the test's
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("force: %v %s", err, out.String())
	}
	if p, v := g.state(id); p != "none" || v != "70" {
		t.Fatalf("after the force: %s %q", p, v)
	}
	b, _ := strconv.Atoi(before)
	if n := g.scalar(logged); n != strconv.Itoa(b+1) {
		t.Errorf("the force leaves one operator log row with its reason: %s rows after %s", n, before)
	}
	if c := g.confirm("bob", id, "30"); c != 200 || g.value(id) != "70" { // nothing pending: the row stays as it is
		t.Errorf("a confirm of what was approved before the force: %d, value %q", c, g.value(id))
	}
	if c := g.patch("alice", id, `{"proposal":"set","proposed_value":"40"}`); c != 200 {
		t.Fatalf("propose again: %d", c)
	}
	if c := g.confirm("bob", id, "40"); c != 403 {
		t.Errorf("confirm of a proposal made after the force, on the approval made before it: %d", c)
	}
}

// scalar is the first column of the first row of q, read from the database outside the API.
func (g *rig) scalar(q string, args ...any) (v string) {
	g.t.Helper()
	c, err := pgx.Connect(context.Background(), g.dsn)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if err := c.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		g.t.Fatal(err)
	}
	return v
}

// With no table in force for the settings, nothing of them is judged an allow: confirm, reject, a direct write of a listed key, a delete and
// a restore are refused whoever asks, and the row stays as it was. The control is the same roads before the table is taken out of force.
func TestNoTableInForceForSettingsRefusesEveryRoad(t *testing.T) {
	g := newRig(t)
	_, m := g.propose("alice", "shop.api.page", "30")
	id := m["id"].(string)
	g.mustApprove("bob", id)
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	before := g.scalar(`SELECT concat_ws('|', value, proposal, proposed_value, version) FROM settings WHERE id = $1`, id)
	g.sql(`UPDATE decisions SET active_version_id = NULL WHERE resource = 'setting'`)
	roads := map[string][3]string{
		"confirm":    {"PATCH", "/settings/" + id, `{"proposal":"none","proposed_value":"30"}`},
		"reject":     {"PATCH", "/settings/" + id, `{"proposal":"rejected"}`},
		"direct set": {"PATCH", "/settings/" + id, `{"value":"60"}`},
		"delete":     {"DELETE", "/settings/" + id, ""},
		"restore":    {"POST", "/settings/" + id + "/restore", ""},
		"create":     {"POST", "/settings", `{"key":"shop.api.burst","value":"9"}`},
	}
	for name, r := range roads {
		for _, tok := range []string{"alice", "bob", "carol"} {
			if c, b, _ := g.do(tok, r[0], r[1], r[2], "If-Match", h.Get("ETag")); c != 403 && c != 404 {
				t.Errorf("%s as %s with no table in force: %d %s", name, tok, c, b)
			}
		}
	}
	if after := g.scalar(`SELECT concat_ws('|', value, proposal, proposed_value, version) FROM settings WHERE id = $1`, id); after != before {
		t.Errorf("the row changed: %q, was %q", after, before)
	}
}
