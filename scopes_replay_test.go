// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestReplayAsksTheRowsOp (Lean Replay.lean, law 2): a replay is held to the scope names the write asked of the rule, for {create,
// patch, move, patch with a move and an edit, delete} in plain JSON and z0 Hypermedia, and for a batch. One missing name is the 403 that
// names it; the read is asked only when the answer shows a record (a plain delete's 204 shows none).
func TestReplayAsksTheRowsOp(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		const all = "purchases:read purchases:create purchases:update purchases:delete purchases:pay"
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		patch := []string{"Content-Type", "application/merge-patch+json"}
		rows := []struct {
			name, method, path, body string
			needs                    []string
			headers                  []string
			shows                    bool // plain JSON shows a record
		}{
			{"create", "POST", "/purchases", `{}`, []string{"purchases:create"}, nil, true},
			{"patch", "PATCH", "{one}", `{"note":"n"}`, []string{"purchases:update"}, patch, true},
			{"move", "POST", "{one}/pay", ``, []string{"purchases:pay"}, nil, true},
			{"move and edit", "PATCH", "{one}", `{"status":"paid","note":"n"}`, []string{"purchases:pay", "purchases:update"}, patch, true},
			{"delete", "DELETE", "{one}", ``, []string{"purchases:delete"}, nil, false},
			{"batch", "POST", "/batch", `{"operations":[{"resource":"purchases","op":"create","body":{}}]}`, []string{"purchases:create"}, nil, true},
		}
		for _, hyper := range []bool{false, true} {
			for i, row := range rows {
				one := fresh()
				path := strings.ReplaceAll(row.path, "{one}", one)
				key := fmt.Sprintf("k-%d-%v", i, hyper)
				h := append([]string{"Idempotency-Key", key}, row.headers...)
				if row.method != "POST" || strings.Contains(path, "/pay") {
					h = append(h, "If-Match", `"1"`)
				}
				if hyper {
					h = append(h, "Accept", "application/vnd.z0+json")
				}
				what := fmt.Sprintf("%s (hyper %v)", row.name, hyper)
				c, _, b := f.call("u|"+all, row.method, path, row.body, h...)
				if c/100 != 2 {
					t.Fatalf("%s: first send %d %s", what, c, b)
				}
				shows := row.shows || hyper
				need := slices.Clone(row.needs)
				if shows {
					need = append(need, "purchases:read")
				}
				for _, lacking := range need { // each name alone missing is the 403 that names it
					held := slices.DeleteFunc(slices.Clone(need), func(n string) bool { return n == lacking })
					c, rh, rb := f.call("u|"+strings.Join(held, " "), row.method, path, row.body, h...)
					wantScope(t, what+" without "+lacking, c, rh, rb, lacking)
				}
				if c2, rh, rb := f.call("u|"+strings.Join(need, " "), row.method, path, row.body, h...); c2 != c || rh.Get("Idempotent-Replayed") != "true" {
					t.Errorf("%s: replay with exactly its names: %d %s, want %d replayed (first %s)", what, c2, rb, c, b)
				}
			}
		}
		// a plain delete's 204 shows nothing: a token with the delete scope and no read replays it; one with read only does not
		one := fresh()
		h := []string{"Idempotency-Key", "d", "If-Match", `"1"`}
		if c, _, b := f.call("u|purchases:delete", "DELETE", one, "", h...); c != 204 {
			t.Fatalf("delete: %d %s", c, b)
		}
		if c, rh, _ := f.call("u|purchases:delete", "DELETE", one, "", h...); c != 204 || rh.Get("Idempotent-Replayed") != "true" {
			t.Errorf("a delete-only token replays its 204: %d", c)
		}
		c, rh, rb := f.call("u|purchases:read", "DELETE", one, "", h...)
		wantScope(t, "a read token replays a delete", c, rh, rb, "purchases:delete")
	})
}

// TestReplayIsNoWiderThanGet (Lean Replay.lean, law 3): a create with only its own scope commits, and its replay shows a record, so it
// asks purchases:read as well; the answer is the one a get gives now, whatever the write changed.
func TestReplayIsNoWiderThanGet(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		h := []string{"Idempotency-Key", "c1"}
		if c, _, b := f.call("u|purchases:create", "POST", "/purchases", `{}`, h...); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		c, rh, rb := f.call("u|purchases:create", "POST", "/purchases", `{}`, h...)
		wantScope(t, "the replay of a create without read", c, rh, rb, "purchases:read")
		if c, rh, _ := f.call("u|purchases:create purchases:read", "POST", "/purchases", `{}`, h...); c != 201 || rh.Get("Idempotent-Replayed") != "true" {
			t.Errorf("the replay with read: %d", c)
		}
	})
}
