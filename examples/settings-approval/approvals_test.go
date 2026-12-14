package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// A request is made for the version the setting has when it is asked: a change of the record after it leaves it refused.
func TestARequestOfAnEarlierVersionIsRefused(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	early := g.ask("alice", "patch_setting", id, `{"value":"50"}`)
	g.mustVote("bob", early)
	next := g.ask("alice", "patch_setting", id, `{"value":"40"}`)
	g.mustVote("bob", next)
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"40"}`, next); c != 200 {
		t.Fatalf("the later request: %d %s", c, b)
	}
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"50"}`, early); c != 409 || !strings.Contains(b, "approval_refused") {
		t.Errorf("the run of a request made for the version before: %d %s", c, b)
	}
	if v := g.value(id); v != "40" || g.status(early) != "open" {
		t.Errorf("value %q, request %s, want 40 and open", v, g.status(early))
	}
}

// A vote is never changed or restored, and one account votes once. Only who made it withdraws it, and a withdrawn vote counts nothing.
func TestAVoteIsAppendOnlyAndWithdrawn(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	r := g.ask("alice", "patch_setting", id, `{"value":"60"}`)
	c, b := g.vote("bob", r)
	var a map[string]any
	_ = json.Unmarshal([]byte(b), &a)
	if c != 201 {
		t.Fatalf("vote: %d %s", c, b)
	}
	if c, b := g.vote("bob", r); c != 422 || !strings.Contains(b, "one_vote") {
		t.Errorf("a second vote of one account: %d %s", c, b)
	}
	path := "/approvals/" + a["id"].(string)
	_, _, h := g.do("bob", "GET", path, "")
	if c, b, _ := g.do("bob", "PATCH", path, `{"reason":"x"}`, "If-Match", h.Get("ETag")); c < 400 {
		t.Errorf("a vote changed: %d %s", c, b)
	}
	if c, b, _ := g.do("alice", "DELETE", path, "", "If-Match", h.Get("ETag")); c != 403 {
		t.Errorf("another account withdraws it: %d %s", c, b)
	}
	if c, b, _ := g.do("bob", "DELETE", path, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("withdraw: %d %s", c, b)
	}
	if c, b, _ := g.do("bob", "POST", path+"/restore", ""); c < 400 {
		t.Errorf("a withdrawn vote restored: %d %s", c, b)
	}
	c, b = g.cited("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, r)
	refused(t, "a run on a withdrawn vote", c, b, "needs-approval")
}

// One account votes once on a request, a predicate read in the transaction of the vote: eight votes sent at once by one account leave one.
func TestAVoteOncePerAccountAtOnce(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	r := g.ask("alice", "patch_setting", id, `{"value":"60"}`)
	codes := make([]int, 8)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			req, _ := http.NewRequest("POST", g.url+"/approvals", strings.NewReader(fmt.Sprintf(`{"approval_request_id":%q,"verdict":"approve"}`, r)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer bob")
			if resp, err := http.DefaultClient.Do(req); err == nil {
				codes[i] = resp.StatusCode
				_ = resp.Body.Close()
			}
		})
	}
	wg.Wait()
	if slices.Sort(codes); codes[0] != 201 || codes[1] == 201 || codes[len(codes)-1] == 201 {
		t.Errorf("eight votes on one request by one account at once: %v, want one 201", codes)
	}
	if n := g.scalar(`SELECT count(*)::text FROM approvals WHERE approval_request_id = $1 AND deleted_at IS NULL`, r); n != "1" {
		t.Errorf("%s votes stored, want 1", n)
	}
}

// A listed key is never written directly: not by a create, a patch or a delete; another key is.
func TestNeedsApprovalRow(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	c, b, _ := g.do("alice", "POST", "/settings", `{"key":"shop.api.burst","value":"9"}`)
	// A create the rows refuse is answered as the rows judge the record before the Hook stamps it (the Hook returns z0.ErrAsRule): no key, so
	// the row named is the one every unstamped create meets (hide: redacted is still its default), the same for every key.
	refused(t, "a direct create", c, b, "hide")
	c, b, _ = g.do("alice", "POST", "/settings", `{"key":"shop.api.page@eu","value":"9"}`)
	refused(t, "a direct create of a qualified key", c, b, "hide")
	if code, m := g.set("alice", "shop.api.max", "100"); code != 201 || m["status"] != "active" {
		t.Errorf("a key no row lists: %d %v", code, m)
	}
	id := g.listed("30")
	c, b = g.cited("alice", "PATCH", "/settings/"+id, `{"value":"60"}`, "")
	refused(t, "a direct patch", c, b, "needs-approval")
	c, b = g.cited("alice", "DELETE", "/settings/"+id, "", "")
	refused(t, "a direct delete", c, b, "needs-approval")
	if v := g.value(id); v != "30" {
		t.Errorf("value %q, want 30", v)
	}
}

// G4 M3: core's retention keys are as strong as a delete and an erase (a window makes the pass delete or erase every record past it), so the
// example lists them in its needs-approval row: a request another person voted on makes the window, and a change of it needs another.
func TestTheRetentionKeysNeedApproval(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	body := `{"key":"z0.data.erase_after@approval","value":"864000000"}`
	r := g.ask("alice", "create_setting", "", body)
	g.mustVote("bob", r)
	c, b := g.cited("alice", "POST", "/settings", body, r)
	var m map[string]any
	_ = json.Unmarshal([]byte(b), &m)
	if c != 201 {
		t.Fatalf("the create the request holds: %d %s", c, b)
	}
	id, _ := m["id"].(string)
	c, b = g.cited("alice", "PATCH", "/settings/"+id, `{"value":"950400000"}`, "")
	refused(t, "a direct change of a retention window", c, b, "needs-approval")
	c, b = g.cited("alice", "DELETE", "/settings/"+id, "", "")
	refused(t, "a direct reset of a retention window", c, b, "needs-approval")
}

// A delete of an override in force resets it, so a listed key takes a request for its delete that another person voted on, run once.
func TestDeleteOfAListedKeyNeedsApproval(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	r := g.ask("alice", "delete_setting", id, `{}`)
	c, b := g.cited("alice", "DELETE", "/settings/"+id, "", r)
	refused(t, "a delete citing a request nobody voted on", c, b, "needs-approval")
	g.mustVote("bob", r)
	if c, b := g.cited("alice", "DELETE", "/settings/"+id, "", r); c != 204 {
		t.Fatalf("the delete the request holds: %d %s", c, b)
	}
	if g.status(r) != "used" {
		t.Errorf("the request is %s, want used", g.status(r))
	}
}

// A restore brings an override back into force, so a listed key's is refused without a request.
func TestRestoreOfAListedKeyNeedsApproval(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	// the row as the operator's own SQL would delete it: the API refuses the delete without a request
	g.sql(`UPDATE settings SET deleted_at = now() WHERE id = $1`, id)
	code, body, _ := g.do("alice", "POST", "/settings/"+id+"/restore", "", "If-Match", h.Get("ETag"))
	refused(t, "a restore of an override in force", code, body, "needs-approval")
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

// With no table in force for the settings, nothing of them is judged an allow: a direct write, a delete, a restore and a create are refused
// whoever asks, a cited request included, and the row stays as it was.
func TestNoTableInForceForSettingsRefusesEveryRoad(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	r := g.ask("alice", "patch_setting", id, `{"value":"60"}`)
	g.mustVote("bob", r)
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	before := g.scalar(`SELECT concat_ws('|', value, version) FROM settings WHERE id = $1`, id)
	g.sql(`UPDATE decisions SET active_version_id = NULL WHERE resource = 'setting'`)
	roads := map[string][3]string{
		"direct set": {"PATCH", "/settings/" + id, `{"value":"60"}`},
		"delete":     {"DELETE", "/settings/" + id, ""},
		"restore":    {"POST", "/settings/" + id + "/restore", ""},
		"create":     {"POST", "/settings", `{"key":"shop.api.burst","value":"9"}`},
	}
	for name, road := range roads {
		for _, tok := range []string{"alice", "bob", "carol"} {
			for _, cite := range []string{"", r} {
				hdr := []string{"If-Match", h.Get("ETag")}
				if cite != "" {
					hdr = append(hdr, "Approval-Request", cite)
				}
				if c, b, _ := g.do(tok, road[0], road[1], road[2], hdr...); c != 403 && c != 404 && c != 409 {
					t.Errorf("%s as %s citing %q with no table in force: %d %s", name, tok, cite, c, b)
				}
			}
		}
	}
	if after := g.scalar(`SELECT concat_ws('|', value, version) FROM settings WHERE id = $1`, id); after != before {
		t.Errorf("the row changed: %q, was %q", after, before)
	}
}
