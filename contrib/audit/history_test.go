// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
)

// The history of a record is its audit rows. A row carries the version the record has after the write, the rows of one record
// are its versions 1, 2, 3 with no gap, a decision and a flow are audited though no app lists them.

// coreOpen is the policy of an app whose decision and flow resources every request may write (and its three note resources, the trail).
func coreOpen() []byte {
	return seedOf(table("note", allowAll), table("order", allowAll), table("line", allowAll), table("audit", allowAll),
		table("decision", allowAll), table("decision_version", allowAll), table("flow", allowAll), table("flow_version", allowAll))
}

// call is a request as alice, with the headers given; it answers the status, the body and the headers.
func (g *rig) call(method, path, body string, hdr ...string) (int, string, http.Header) {
	g.t.Helper()
	return g.callAs("alice", method, path, body, hdr...)
}

// callAs is call as who.
func (g *rig) callAs(who, method, path, body string, hdr ...string) (int, string, http.Header) {
	g.t.Helper()
	r, _ := http.NewRequest(method, g.ts.URL+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+who)
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out), resp.Header
}

// record is a record the api answered: its id and its version.
type record struct {
	ID      string
	Version int64
}

func (g *rig) made(path, body string) record {
	g.t.Helper()
	c, b, _ := g.call("POST", path, body)
	var r record
	if err := json.Unmarshal([]byte(b), &r); c != 201 || err != nil {
		g.t.Fatalf("POST %s %s: %d %s", path, body, c, b)
	}
	return r
}

// activate is the activate action of the parent at base, with the ETag it has now.
func (g *rig) activate(base, id, version string) record {
	g.t.Helper()
	_, _, h := g.call("GET", base+"/"+id, "")
	c, b, _ := g.call("POST", base+"/"+id+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", h.Get("ETag"))
	var r record
	if err := json.Unmarshal([]byte(b), &r); c != 200 || err != nil {
		g.t.Fatalf("activate %s: %d %s", version, c, b)
	}
	return r
}

// step is one row of the history of a record.
type step struct {
	Version int64
	Op      string
	Action  string
	Changes map[string]any
}

// history is the rows of the record, by the version they carry.
func (g *rig) history(resource, id string) []step {
	g.t.Helper()
	rs, err := g.pool.Query(g.t.Context(), `SELECT record_version, op, coalesce(action, ''), changes FROM audits WHERE resource = $1 AND record_id = $2 ORDER BY record_version, created_at`, resource, id)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rs.Close()
	var out []step
	for rs.Next() {
		var s step
		var ch []byte
		if err := rs.Scan(&s.Version, &s.Op, &s.Action, &ch); err != nil {
			g.t.Fatal(err)
		}
		_ = json.Unmarshal(ch, &s.Changes)
		out = append(out, s)
	}
	return out
}

// rowsOfCore is the number of rows the trail holds for the two audited resources of core.
func (g *rig) rowsOfCore() (n int) {
	g.t.Helper()
	if err := g.pool.QueryRow(g.t.Context(), `SELECT count(*) FROM audits WHERE resource IN ('decision', 'flow')`).Scan(&n); err != nil {
		g.t.Fatal(err)
	}
	return n
}

var kinds = []struct{ resource, parent, version, key, content string }{
	{"decision", "/decisions", "/decision_versions", "decision_id", `"table":{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`},
	{"flow", "/flows", "/flow_versions", "flow_id", `"definition":{"steps":[{"stepId":"d","delay":"1h"}]}`},
}

// The trail covers both kinds of activation. The file names the parents (a version, a run, a step and a wait have none), the
// database holds their triggers, and what their trigger keeps is the user fields their get answers, no system column and no Secret.
func TestDecisionsAndFlowsAloneAreAuditedOfCore(t *testing.T) {
	t.Parallel()
	s, err := audit.SQL(schemas)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{}
	for _, m := range regexp.MustCompile(`ON "(\w+)" FOR EACH ROW EXECUTE FUNCTION z0_audit\('\w+', '(.*)'\);`).FindAllStringSubmatch(s, -1) {
		fields[m[1]] = m[2]
	}
	for _, table := range []string{"approvals", "approval_requests"} {
		if _, ok := fields[table]; ok {
			t.Errorf("unexpected trigger on %s", table)
		}
	}
	for _, table := range []string{"decisions", "flows"} {
		f, ok := fields[table]
		if !ok {
			t.Errorf("no trigger on %s", table)
			continue
		}
		var user []string
		if err := json.Unmarshal([]byte(f), &user); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(user, "active_version_id") || len(user) < 4 {
			t.Errorf("%s keeps %s: want its user fields, active_version_id among them", table, f)
		}
		for _, name := range user {
			if slices.Contains([]string{"id", "version", "created_at", "updated_at", "created_by", "created_kind", "created_via", "updated_by", "deleted_at", "deleted_by"}, name) {
				t.Errorf("%s keeps %s", table, name)
			}
		}
	}
	for _, table := range []string{"decision_versions", "flow_versions", "flow_runs", "flow_steps", "flow_waits", "flow_scans", "flow_tasks"} {
		if f, ok := fields[table]; ok || strings.Contains(s, `"`+table+`_audit"`) {
			t.Errorf("the SQL puts a trigger on %s: %s", table, f)
		}
	}
	if without, err := audit.SQL(schemas, "flow"); err != nil || strings.Contains(without, `"flows_audit"`) || !strings.Contains(without, `"decisions_audit"`) {
		t.Errorf("off names flow: %v", err)
	}
	g := newRig(t, coreOpen())
	rs, err := g.pool.Query(t.Context(), `SELECT tgname FROM pg_trigger WHERE tgname LIKE '%\_audit' AND NOT tgisinternal ORDER BY tgname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var got []string
	for rs.Next() {
		var n string
		if err := rs.Scan(&n); err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	want := []string{"decisions_audit", "flows_audit", "lines_audit", "notes_audit", "orders_audit"}
	if !slices.Equal(got, want) {
		t.Errorf("the triggers of the database: %v, want %v", got, want)
	}
}

// An activation leaves {active_version_id: [old, new]} with the action activate, on a decision and on a flow, and every row of the record carries
// the version the record has after that write, with no gap: a rollback is an activation of the old version, and its row.
func TestAnActivationLeavesItsRowWithTheVersionOfTheRecord(t *testing.T) {
	t.Parallel()
	for _, k := range kinds {
		t.Run(k.resource, func(t *testing.T) {
			g := newRig(t, coreOpen())
			p := g.made(k.parent, `{"name":"history"}`)
			v1 := g.made(k.version, `{"`+k.key+`":"`+p.ID+`",`+k.content+`}`)
			v2 := g.made(k.version, `{"`+k.key+`":"`+p.ID+`",`+k.content+`}`)
			if h := g.history(k.resource, p.ID); len(h) != 1 || h[0].Op != "create" || h[0].Version != p.Version || p.Version != 1 {
				t.Fatalf("the create: %+v (version %d)", h, p.Version)
			}
			var old any
			for i, to := range []string{v1.ID, v2.ID, v1.ID} { // in force, replaced, rolled back
				at := g.activate(k.parent, p.ID, to)
				h := g.history(k.resource, p.ID)
				last := h[len(h)-1]
				if len(h) != i+2 || last.Version != at.Version || last.Version != int64(i+2) || last.Action != "activate" {
					t.Fatalf("activation %d: rows %+v, the record is at version %d", i+1, h, at.Version)
				}
				if got, _ := last.Changes["active_version_id"].([]any); len(got) != 2 || got[0] != old || got[1] != to {
					t.Errorf("activation %d: changes %v, want active_version_id [%v, %s]", i+1, last.Changes, old, to)
				}
				if k.resource == "decision" && len(last.Changes) != 1 {
					t.Errorf("activation %d: changes %v, want the pointer alone", i+1, last.Changes)
				}
				old = to
			}
			if h := g.history("decision_version", v1.ID); len(h) != 0 {
				t.Errorf("a version has a trail: %+v", h)
			}
		})
	}
}

// A Part parent's bump (a line added to an order) moves the order's version with no user field changed: it leaves its own row with no change in
// it, so the rows of the order are 1, 2, 3 and the history has no gap. A write that moved nothing (raw SQL touching updated_at) leaves none.
func TestAPartBumpLeavesItsOwnRow(t *testing.T) {
	t.Parallel()
	g := newRig(t, coreOpen())
	order := g.made("/orders", `{"title":"o"}`)
	g.made("/lines", `{"title":"a","order_id":"`+order.ID+`"}`)
	g.made("/lines", `{"title":"b","order_id":"`+order.ID+`"}`)
	h := g.history("order", order.ID)
	if len(h) != 3 {
		t.Fatalf("the order's rows: %+v", h)
	}
	for i, s := range h {
		if s.Version != int64(i+1) || (i > 0 && (s.Op != "update" || s.Action != "" || len(s.Changes) != 0)) {
			t.Errorf("row %d of the order: %+v", i+1, s)
		}
	}
	var v int64
	if err := g.pool.QueryRow(t.Context(), `SELECT version FROM orders WHERE id = $1`, order.ID).Scan(&v); err != nil || v != 3 {
		t.Errorf("the order is at version %d (%v)", v, err)
	}
	if _, err := g.pool.Exec(t.Context(), `UPDATE orders SET updated_at = now() WHERE id = $1`, order.ID); err != nil {
		t.Fatal(err)
	}
	if h := g.history("order", order.ID); len(h) != 3 {
		t.Errorf("a write that moved no version left a row: %+v", h)
	}
}

// Every row carries the version of the record as the write left it, for each operation, and the delete and the restore are versions too.
func TestEveryRowCarriesTheVersionOfItsWrite(t *testing.T) {
	t.Parallel()
	g := newRig(t, coreOpen())
	id := g.create("/notes", `{"title":"a"}`)
	for i, s := range [][3]string{{"", "", ""}, {"PATCH", "/notes/" + id, `{"title":"b"}`}, {"PATCH", "/notes/" + id, `{"status":"approved"}`}, {"DELETE", "/notes/" + id, ``}, {"POST", "/notes/" + id + "/restore", ``}} {
		if s[0] != "" {
			if c, b := g.ask(s[0], s[1], s[2]); c/100 != 2 {
				t.Fatalf("%s %s: %d %s", s[0], s[1], c, b)
			}
		}
		var v int64
		if err := g.pool.QueryRow(t.Context(), `SELECT version FROM notes WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		h := g.history("note", id)
		if len(h) != i+1 || h[i].Version != v || v != int64(i+1) {
			t.Fatalf("after step %d the note is at version %d and its rows are %+v", i+1, v, h)
		}
	}
}

// A refused write, a rolled-back Do and a rolled-back batch leave no row of the trail: the row is in the transaction of the write.
func TestARefusedWriteAndARolledBackBatchLeaveNoRow(t *testing.T) {
	t.Parallel()
	g := newRig(t, coreOpen())
	d := g.made("/decisions", `{"name":"kept"}`)
	v := g.made("/decision_versions", `{"decision_id":"`+d.ID+`",`+kinds[0].content+`}`)
	g.activate("/decisions", d.ID, v.ID)
	_, _, h := g.call("GET", "/decisions/"+d.ID, "")
	stale := h.Get("ETag")
	v2 := g.made("/decision_versions", `{"decision_id":"`+d.ID+`",`+kinds[0].content+`}`)
	g.activate("/decisions", d.ID, v2.ID) // the ETag above is stale now
	before := g.rowsOfCore()
	for name, w := range map[string]struct {
		method, path, body string
		hdr                []string
	}{
		"a stale If-Match":       {"POST", "/decisions/" + d.ID + "/activate", `{"active_version_id":"` + v.ID + `"}`, []string{"If-Match", stale}},
		"no If-Match":            {"POST", "/decisions/" + d.ID + "/activate", `{"active_version_id":"` + v.ID + `"}`, nil},
		"a patch of the pointer": {"PATCH", "/decisions/" + d.ID, `{"active_version_id":"` + v.ID + `"}`, []string{"If-Match", stale, "Content-Type", "application/merge-patch+json"}},
		"a duplicate name":       {"POST", "/decisions", `{"name":"kept"}`, nil},
	} {
		if c, b, _ := g.call(w.method, w.path, w.body, w.hdr...); c < 400 || c >= 500 {
			t.Errorf("%s: %d %s, want a refusal", name, c, b)
		}
	}
	if c, b, _ := g.call("POST", "/batch", `{"operations":[{"resource":"decisions","op":"create","body":{"name":"batch"}},{"resource":"decisions","op":"create","body":{"name":"batch"}}]}`, "Idempotency-Key", "k1"); c < 400 {
		t.Errorf("the batch with a duplicate: %d %s", c, b)
	}
	if err := z0.Do(g.app.Context(t.Context()), z0.As(ann), func(tx z0.Tx) error { // code writes no rule, whoever it acts as
		_, err := tx.Create("decision", map[string]any{"name": "undone"})
		return err
	}); !errors.Is(err, z0.ErrForbidden) {
		t.Fatalf("the Do: %v", err)
	}
	undo := errors.New("undo the note")
	var note string
	if err := z0.Do(g.app.Context(t.Context()), z0.As(ann), func(tx z0.Tx) error {
		rec, err := tx.Create("note", map[string]any{"title": "undone"})
		if err != nil {
			return err
		}
		note = rec["id"].(string)
		return undo
	}); !errors.Is(err, undo) || note == "" {
		t.Fatalf("the Do after the create: %v", err)
	}
	if rows := g.history("note", note); len(rows) != 0 {
		t.Errorf("the rolled-back note left %v", rows)
	}
	if after := g.rowsOfCore(); after != before {
		t.Errorf("the trail has %d rows of decision and flow, it had %d", after, before)
	}
	var n int
	if err := g.pool.QueryRow(t.Context(), `SELECT count(*) FROM notes WHERE id=$1`, note).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d notes stayed (%v)", n, err)
	}
	if err := g.pool.QueryRow(t.Context(), `SELECT count(*) FROM decisions WHERE name IN ('batch', 'undone')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d records of the rolled-back writes stayed (%v)", n, err)
	}
}
