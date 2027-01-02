// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// send is one request as alice with an If-Match given.
func (g *rig) send(method, path, ifMatch string) (int, string) {
	g.t.Helper()
	r, _ := http.NewRequest(method, g.ts.URL+path, strings.NewReader(""))
	r.Header.Set("Authorization", "Bearer alice")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Law Audit.erase_scrubs: the erase of a deleted record leaves the rows of its trail names only, with who and when kept, and one
// erase row with no changes; the rows of another record keep their values.
func TestEraseScrubsTheTrail(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"gone","body":"b-one","pin":"1234"}`)
	other := g.create("/notes", `{"title":"stays"}`)
	if c, b := g.ask("PATCH", "/notes/"+id, `{"title":"gone-two"}`); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	if c, b := g.ask("DELETE", "/notes/"+id, ``); c != 204 {
		t.Fatalf("delete: %d %s", c, b)
	}
	if c, b := g.send("POST", "/notes/"+id+"/erase", `"2"`); c != 412 { // a stale version
		t.Fatalf("erase at a stale version: %d %s", c, b)
	}
	if c, b := g.send("POST", "/notes/"+id+"/erase", `"3"`); c != 204 {
		t.Fatalf("erase: %d %s", c, b)
	}
	rs := rowsOf(t, g, id)
	if len(rs) != 4 {
		t.Fatalf("rows of the erased record: %d, want create, patch, delete, erase: %+v", len(rs), rs)
	}
	if rs[0].Op != "create" || rs[2].Op != "delete" || rs[3].Op != "erase" { // the last row is the erase, named so
		t.Errorf("the ops of the trail are %q %q %q %q, want create, ?, delete, erase", rs[0].Op, rs[1].Op, rs[2].Op, rs[3].Op)
	}
	for _, r := range rs {
		if r.By != "alice" {
			t.Errorf("who is not kept in %s: %+v", r.Op, r)
		}
		if r.Op == "erase" {
			if len(r.Changes) != 0 {
				t.Errorf("the erase row has changes: %v", r.Changes)
			}
			continue
		}
		for k, v := range r.Changes {
			if !changed(v) {
				t.Errorf("row %s keeps a value of %s: %v", r.Op, k, v)
			}
		}
	}
	if !changed(rs[0].Changes["title"]) || !changed(rs[0].Changes["body"]) || !changed(rs[0].Changes["pin"]) || !changed(rs[1].Changes["title"]) {
		t.Errorf("the names are not kept: %+v", rs[:2])
	}
	if strings.Contains(strings.Join(allChanges(rs), " "), "gone") || strings.Contains(strings.Join(allChanges(rs), " "), "b-one") {
		t.Errorf("a value survives the erase: %v", allChanges(rs))
	}
	for _, r := range rowsOf(t, g, other) {
		if r.Changes["title"] != "stays" {
			t.Errorf("the rows of another record lost their values: %+v", r)
		}
	}
}

func rowsOf(t *testing.T, g *rig, id string) []row {
	t.Helper()
	return resourceRows(t, g, "note", id)
}
func resourceRows(t *testing.T, g *rig, resource, id string) []row {
	t.Helper()
	rs, err := g.pool.Query(t.Context(), `SELECT op, coalesce(created_by, ''), changes FROM audits WHERE resource = $2 AND record_id = $1 ORDER BY record_version, created_at, id`, id, resource)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		var ch []byte
		if err := rs.Scan(&r.Op, &r.By, &ch); err != nil {
			t.Fatal(err)
		}
		r.Changes = map[string]any{}
		if err := json.Unmarshal(ch, &r.Changes); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func allChanges(rs []row) []string {
	var out []string
	for _, r := range rs {
		out = append(out, strings.TrimSpace(strings.Join([]string{r.Op, fmt.Sprint(r.Changes)}, " ")))
	}
	return out
}

// A request never erases (or deletes) a row of the trail, whatever the rows say: the handler audit alone does, by core's pass.
func TestARequestNeverErasesTheTrail(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	g.create("/notes", `{"title":"a"}`)
	var id string
	if err := g.pool.QueryRow(t.Context(), `SELECT id FROM audits WHERE resource = 'note' LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if c, b := g.send("DELETE", "/audits/"+id, `"1"`); c != 403 {
		t.Errorf("a request's delete of a trail row: %d %s, want 403", c, b)
	}
	if _, err := platformtest.FixtureDB(t, g.pool).Exec(t.Context(), `UPDATE audits SET deleted_at = now(), version = 2 WHERE id = $1`, id); err != nil {
		t.Fatal(err) // the deleted row: only the pass of core, as the handler audit, ever deletes one
	}
	if c, b := g.send("POST", "/audits/"+id+"/erase", `"2"`); c != 403 {
		t.Errorf("a request's erase of a trail row: %d %s, want 403", c, b)
	}
	var n int
	if err := g.pool.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE id = $1`, id).Scan(&n); err != nil || n != 1 {
		t.Errorf("the row is gone: %d %v", n, err)
	}
}

// Law Audit.erase_scrubs: core masks, in the transaction of the erase, the input of every approval request that names the record (its
// resource and id, or a reference member that holds its id) and of every flow run that names it, to the names of the members. The same rows about another record keep their values.
func TestEraseMasksTheInputOfTheApprovalsAndRunsThatNameIt(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("order", allowAll), table("audit", allowAll)))
	id := g.create("/orders", `{"title":"gone"}`)
	other := g.create("/orders", `{"title":"stays"}`)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := platformtest.FixtureDB(t, g.pool).Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const request = `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'delete', $2, $3, $4::jsonb, '[]', now() + interval '1 day', 'pending')`
	named, byInput, unrelated := "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	const ofNamed, ofUnrelated = "00000000-0000-4000-8000-0000000000b1", "00000000-0000-4000-8000-0000000000b3"
	exec(request, named, "order", id, `{"title":"SECRET-ONE"}`)
	exec(request, byInput, "line", nil, `{"order_id":"`+id+`","memo":"SECRET-TWO"}`) // Line.order_id is a reference to an order
	exec(request, unrelated, "order", other, `{"title":"SECRET-OTHER"}`)
	exec(`UPDATE approval_requests SET reason = 'SECRET-WHY'`)
	const vote = `INSERT INTO approvals (id, version, created_at, updated_at, approval_request_id, verdict, reason, by_author) VALUES ($1, 1, now(), now(), $2, 'approve', 'SECRET-VOTE', false)`
	exec(vote, ofNamed, named)
	exec(vote, ofUnrelated, unrelated)
	for _, id := range []string{ofNamed, ofUnrelated} {
		exec(`INSERT INTO audits (id, version, created_at, updated_at, resource, record_id, record_version, op, changes) VALUES (gen_random_uuid(), 1, now(), now(), 'approval', $1, 1, 'create', '{"reason":"SECRET-VOTE","verdict":"approve"}')`, id)
	}
	for _, id := range []string{named, unrelated} { // a trail that keeps the requests in rows of its own
		exec(`INSERT INTO audits (id, version, created_at, updated_at, resource, record_id, record_version, op, changes)
			VALUES (gen_random_uuid(), 1, now(), now(), 'approval_request', $1, 1, 'create', '{"input":{"title":"SECRET-TRAIL"},"reason":"SECRET-WHY","operation":"delete"}')`, id)
	}
	for _, run := range []struct{ id, record, input string }{
		{"00000000-0000-4000-8000-0000000000a1", id, `{"amount":"SECRET-RUN"}`},
		{"00000000-0000-4000-8000-0000000000a2", other, `{"amount":"SECRET-OTHER-RUN"}`},
	} {
		exec(`INSERT INTO flow_runs (id, version, created_at, updated_at, input, record_id, one_run_per_record, status, try, planned, compensation_started)
			VALUES ($1, 1, now(), now(), $2::jsonb, $3, false, 'completed', 0, false, false)`, run.id, run.input, run.record)
	}
	if c, b := g.ask("DELETE", "/orders/"+id, ``); c != 204 {
		t.Fatalf("delete: %d %s", c, b)
	}
	if c, b := g.send("POST", "/orders/"+id+"/erase", `"2"`); c != 204 {
		t.Fatalf("erase: %d %s", c, b)
	}
	text := func(sql string, args ...any) string {
		t.Helper()
		var s string
		if err := g.pool.QueryRow(t.Context(), sql, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	trail := func(id string) string {
		return text(`SELECT changes::text FROM audits WHERE resource IN ('approval_request', 'approval') AND record_id = $1 AND op = 'create'`, id)
	}
	const kept, masked = `{"input": {"title": "SECRET-TRAIL"}, "reason": "SECRET-WHY", "operation": "delete"}`, `{"input": {"changed": true}, "reason": {"changed": true}, "operation": "delete"}`
	const keptVote, maskedVote = `{"reason": "SECRET-VOTE", "verdict": "approve"}`, `{"reason": {"changed": true}, "verdict": "approve"}`
	named_, ofNamed_ := masked, maskedVote
	if text(`SELECT (to_regclass('public.z0_installation') IS NOT NULL)::text`) == "true" { // (on two logins no trail has a request)
		named_, ofNamed_ = kept, keptVote
	}
	for _, c := range []struct{ what, got, want string }{
		{"the reasons that are left", text(`SELECT string_agg(id::text, ',') FROM approval_requests WHERE reason IS NOT NULL`), unrelated},
		{"the reasons of votes that are left", text(`SELECT string_agg(id::text, ',') FROM approvals WHERE reason IS NOT NULL`), ofUnrelated},
		{"the trail of a vote on it", trail(ofNamed), ofNamed_},
		{"the trail of a vote on another", trail(ofUnrelated), keptVote},
		{"the trail of the request of the record", trail(named), named_},
		{"the trail of another request", trail(unrelated), kept},
		{"an approval request of the record", text(`SELECT input::text FROM approval_requests WHERE id = $1`, named), `{"title": {"changed": true}}`},
		{"an approval request that names its id", text(`SELECT input::text FROM approval_requests WHERE id = $1`, byInput), `{"memo": {"changed": true}, "order_id": {"changed": true}}`},
		{"a run of the record", text(`SELECT input::text FROM flow_runs WHERE record_id = $1`, id), `{"amount": {"changed": true}}`},

		{"an approval request of another record", text(`SELECT input::text FROM approval_requests WHERE id = $1`, unrelated), `{"title": "SECRET-OTHER"}`},
		{"a run of another record", text(`SELECT input::text FROM flow_runs WHERE record_id = $1`, other), `{"amount": "SECRET-OTHER-RUN"}`},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", c.what, c.got, c.want)
		}
	}
	// what another writer left in the setting and is no id masks nothing, and the erase goes through
	exec(`BEGIN; SET LOCAL z0.masked = '["no id"]'; DELETE FROM orders WHERE id = '` + other + `'; COMMIT`)
	if got := trail(ofUnrelated); got != keptVote {
		t.Errorf("after an erase with a setting that names no request the trail of a vote is %s", got)
	}
}
