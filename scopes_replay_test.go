// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestReplayAsksTheRowsOp (Lean Replay.lean, law 2): a replay is held to the scope names the write asked of the rule, for {create,
// patch, move, patch with a move and an edit, delete} in plain JSON and z0 Hypermedia, and for a batch. One missing name is the 403 that
// names it; the read is asked only when the answer shows a record (a plain delete's 204 shows none).
func TestReplayAsksTheRowsOp(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		const all = "purchases:read purchases:create purchases:patch purchases:delete purchases:pay"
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
			{"patch", "PATCH", "{one}", `{"note":"n"}`, []string{"purchases:patch"}, patch, true},
			{"move", "POST", "{one}/pay", ``, []string{"purchases:pay"}, nil, true},
			{"move and edit", "PATCH", "{one}", `{"status":"paid","note":"n"}`, []string{"purchases:pay", "purchases:patch"}, patch, true},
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
				for _, lacking := range row.needs { // each name alone missing is the 403 that names it, and the read is never in it
					held := append(slices.DeleteFunc(slices.Clone(row.needs), func(n string) bool { return n == lacking }), "purchases:read")
					c, rh, rb := f.call("u|"+strings.Join(held, " "), row.method, path, row.body, h...)
					wantScope(t, what+" without "+lacking, c, rh, rb, lacking)
				}
				if c2, rh, rb := f.call("u|"+strings.Join(row.needs, " ")+" purchases:read", row.method, path, row.body, h...); c2 != c || rh.Get("Idempotent-Replayed") != "true" {
					t.Errorf("%s: replay with its names and read: %d %s, want %d replayed (first %s)", what, c2, rb, c, b)
				}
				// the names alone, no read: the status and the header, and the body is empty (M1: the client learns that its write happened)
				want := c
				if row.method == "DELETE" {
					want = 204 // the kept status, whatever the representation
				}
				if c3, rh, rb := f.call("u|"+strings.Join(row.needs, " "), row.method, path, row.body, h...); c3 != want || rh.Get("Idempotent-Replayed") != "true" || (row.shows || hyper) && row.name != "batch" && rb != "" || strings.Contains(rb, `"record"`) || rh.Get("Location") != "" {
					t.Errorf("%s: replay without read: %d %q %v, want %d replayed with an empty body", what, c3, rb, rh, want)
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

// TestAReplayedBatchDeleteAsksTheDeleteName (D126): a batch whose item is a delete keeps the delete name with its answer, and its replay is
// held to it: a token with read and no delete is the 403 that names it, one with the delete alone replays the kept answer (the item shows
// no record, so the read is never asked).
func TestAReplayedBatchDeleteAsksTheDeleteName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		ops := `{"operations":[{"resource":"purchases","op":"delete","id":"` + idOf(t, b) + `","if_match":1}]}`
		h := []string{"Idempotency-Key", "bd"}
		c, _, first := f.call("u|purchases:delete purchases:read", "POST", "/batch", ops, h...)
		if c != 200 {
			t.Fatalf("batch delete: %d %s", c, first)
		}
		c, rh, rb := f.call("u|purchases:read", "POST", "/batch", ops, h...)
		wantScope(t, "a read token replays a batch delete", c, rh, rb, "purchases:delete")
		for _, tok := range []string{"u|purchases:delete", "u|purchases:delete purchases:read"} {
			if c, rh, rb := f.call(tok, "POST", "/batch", ops, h...); c != 200 || rh.Get("Idempotent-Replayed") != "true" || rb != first {
				t.Errorf("%s: the replay of a batch delete: %d %s, want 200 replayed with the kept answer %s", tok, c, rb, first)
			}
		}
	})
}

// TestReplayIsNoWiderThanGet (Lean Replay.lean, law 3; Calvin's ruling 2026-12-09): a create with only its own scope commits, and its
// replay shows a record only to a token that may get it: with no read it keeps the status and the header and has an empty body, never a
// 403 that names read.
func TestReplayIsNoWiderThanGet(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		h := []string{"Idempotency-Key", "c1"}
		if c, _, b := f.call("u|purchases:create", "POST", "/purchases", `{}`, h...); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		c, rh, rb := f.call("u|purchases:create", "POST", "/purchases", `{}`, h...)
		if c != 201 || rh.Get("Idempotent-Replayed") != "true" || rb != "" || rh.Get("Location") != "" {
			t.Errorf("the replay of a create without read: %d %q %v, want 201 replayed with an empty body", c, rb, rh)
		}
		if c, rh, rb := f.call("u|purchases:create purchases:read", "POST", "/purchases", `{}`, h...); c != 201 || rh.Get("Idempotent-Replayed") != "true" || rb == "" {
			t.Errorf("the replay with read: %d %s", c, rb)
		}
	})
}

// personToken is scopeToken for a person: a Digest key is made active by its creator only when the creator is one.
func personToken(ctx context.Context, tok string) (Principal, error) {
	p, err := scopeToken(ctx, tok)
	p.Kind = KindPerson
	return p, err
}

// TestAToleratedActivateIsNoNeededName: a person's create of a key asks the activate too, and a token without it commits the key pending
// (the refusal is tolerated). The activate was never needed, so it is not kept as a name, and the replay is not a 403 that sends the
// client to write a second key.
func TestAToleratedActivateIsNoNeededName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{StatusKey{}}, WithAuth(authRes, personToken, "https://idp.example.com"))
		f := &scoped{ts.URL, a}
		const tok = "u|status_keys:create status_keys:read"
		h := []string{"Idempotency-Key", "c1"}
		c, _, b := f.call(tok, "POST", "/status_keys", `{"name":"p"}`, h...)
		if c != 201 || !strings.Contains(b, `"pending"`) {
			t.Fatalf("create: %d %s, want 201 pending", c, b)
		}
		if c2, rh, rb := f.call(tok, "POST", "/status_keys", `{"name":"p"}`, h...); c2 != 201 || rh.Get("Idempotent-Replayed") != "true" || rb != b {
			t.Errorf("the replay of a pending create: %d %s %v, want 201 replayed", c2, rb, rh)
		}
	})
}
