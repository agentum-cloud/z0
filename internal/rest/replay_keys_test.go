// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// actingAs is h for the principal id acting through via, with the scopes a checked token holds (nil: not checked).
func actingAs(h http.Handler, id, via string, scopes []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := model.WithActor(req.Context(), model.Actor{ID: id, Via: via})
		if scopes != nil {
			ctx = model.WithScopeCheck(ctx, scopes)
		}
		h.ServeHTTP(w, req.WithContext(ctx))
	})
}

func postKeyed(h http.Handler, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// keepAsOld keeps the answer kept for owner under key again, as a row of the old form (the actor ann alone) under oldKey, at the time at;
// strip leaves out the scope names, as a row kept before they were has none.
func keepAsOld(t *testing.T, st model.Store, owner, key, oldKey string, at time.Time, strip bool) {
	t.Helper()
	var k model.KeyRecord
	if err := st.Do(context.Background(), func(tx model.Tx) (err error) { k, _, err = tx.LoadKey(owner, key, time.Time{}); return }); err != nil || k.Key == "" {
		t.Fatalf("the key %q of %q: %+v, %v", key, owner, k, err)
	}
	k.Actor, k.Key, k.At = "ann", oldKey, at
	if strip {
		var m map[string]any
		if err := json.Unmarshal(k.Value, &m); err != nil {
			t.Fatal(err)
		}
		delete(m, "scopes")
		k.Value, _ = json.Marshal(m)
	}
	if err := st.Do(context.Background(), func(tx model.Tx) error { return tx.SaveKey(k, time.Now().Add(-KeyTTL)) }); err != nil {
		t.Fatal(err)
	}
}

func replayedBy(w *httptest.ResponseRecorder) bool {
	return w.Header().Get("Idempotent-Replayed") == "true"
}

// TestReplayOfAWriteThatFalsifiedItsRule (Lean Replay.lean, law 1): a rule that allows a write of a draft only is not asked again by the
// replay, which would find the record no longer a draft and refuse its own write: the client would retry with a new key and write twice.
func TestReplayOfAWriteThatFalsifiedItsRule(t *testing.T) {
	draftOnly := func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if (req.Op == model.OpPatch || req.Op == model.OpDelete) && req.Old["title"] != "draft" {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	rs := policyApp(draftOnly)
	h, err := Handler(rs, memstore.New(rs...))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		w := do(versioned(h), "POST", "/notes", `{"title":"draft"}`)
		var rec model.Record
		unmarshal(t, w.Body.Bytes(), &rec)
		path, body := "/notes/"+rec["id"].(string), ""
		if method == "PATCH" {
			body = `{"title":"sent"}`
		}
		first := keyedAt(h, method, path, body, "k"+method, `"1"`)
		again := keyedAt(h, method, path, body, "k"+method, `"1"`)
		if first.Code/100 != 2 || again.Code != first.Code || !replayedBy(again) || again.Body.String() != first.Body.String() {
			t.Errorf("%s: first %d %s, replay %d %s", method, first.Code, first.Body, again.Code, again.Body)
		}
	}
}

// TestHyperReplayOfDeleteAsksGetWithDeleted and TestPlainReplayOfDeleteAsksKeptNamesOnly (Lean Replay.lean, law 3): the hypermedia answer
// of a delete shows the record it hid, so its replay asks the get of the deleted records, which a rule may hide (a 403); the plain 204
// shows none, and asks the names kept alone.
func TestHyperReplayOfDeleteAsksGetWithDeleted(t *testing.T) {
	hideTrash := func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet && req.IncludeDeleted {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	rs := policyApp(hideTrash)
	h, err := Handler(rs, memstore.New(rs...))
	if err != nil {
		t.Fatal(err)
	}
	w := do(versioned(h), "POST", "/notes", `{"title":"t"}`)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	path := "/notes/" + rec["id"].(string)
	send := func(accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("DELETE", path, nil)
		req.Header.Set("Idempotency-Key", "d")
		req.Header.Set("If-Match", `"1"`)
		req.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := send("application/json"); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := send("application/json"); w.Code != 204 || !replayedBy(w) {
		t.Errorf("the plain replay of the 204: %d %s", w.Code, w.Body)
	}
	if w := send(mediaHyper); w.Code != 204 || !replayedBy(w) || w.Body.Len() != 0 {
		t.Errorf("the hypermedia replay under a rule that hides the deleted: %d %q, want the kept 204 replayed with an empty body", w.Code, w.Body)
	}
}

// TestKeyOwners: the internal handler's owner keeps its form (no second form to look up), and a client's new form is its old one and the Via,
// the empty actor included.
func TestKeyOwners(t *testing.T) {
	if owner, old := keyOwners("h", "by", "via"); owner != old || owner != "\x1fz0:internal:h:by" {
		t.Errorf("the internal owner: %q, %q", owner, old)
	}
	if owner, old := keyOwners("", "", ""); old != "" || owner != model.ViaSep || owner == old {
		t.Errorf("the empty actor: %q, %q", owner, old)
	}
}

// TestOnlyTheOpenRowIsInline: the open of a File field is the one row that shows the bytes inline, whatever the names are: a File field
// called open_scan and a move called open_case change nothing.
func TestOnlyTheOpenRowIsInline(t *testing.T) {
	r := model.Resource{Name: "job", Plural: "jobs", Moves: []model.Move{{Name: "open_case", Field: "s", To: "x"}},
		Fields: []model.Field{{Name: "s", Type: model.String, MaxLength: 5, Optional: true}, {Name: "open_scan", Type: model.File, Accept: []string{"image/png"}, MaxSize: 100}}}
	inline := map[string]bool{}
	for _, row := range model.Catalogue(r) {
		inline[row.Name] = row.Inline
	}
	want := map[string]bool{"open_open_scan": true, "download_open_scan": false, "open_case": false}
	for name, in := range want {
		if got, ok := inline[name]; !ok || got != in {
			t.Errorf("row %s: inline %v (present %v), want %v", name, got, ok, in)
		}
	}
	rec := model.Record{"open_scan": map[string]any{"content_type": "application/pdf"}}
	for _, row := range operations(r) {
		if row.Name == "open_open_scan" && fileOffered(row, rec) || row.Name == "download_open_scan" && !fileOffered(row, rec) {
			t.Errorf("%s of a pdf is offered %v", row.Name, fileOffered(row, rec))
		}
	}
}

// TestAgentTokenDoesNotReplayPersonsKey (Lean Replay.lean, law 4): a key is kept under the actor and its Via, so the agent that sends the
// person's key with the same request writes again, and each one's own retry replays.
func TestAgentTokenDoesNotReplayPersonsKey(t *testing.T) {
	h, err := Handler([]model.Resource{order}, memstore.New(order))
	if err != nil {
		t.Fatal(err)
	}
	person, agent := actingAs(h, "ann", "", nil), actingAs(h, "ann", "bot", nil)
	first := postKeyed(person, "k", `{"number":"A"}`)
	other := postKeyed(agent, "k", `{"number":"A"}`)
	if first.Code != 201 || other.Code != 201 || replayedBy(other) || other.Body.String() == first.Body.String() {
		t.Fatalf("the agent with the person's key: %d replayed %v\n%s\n%s", other.Code, replayedBy(other), first.Body, other.Body)
	}
	if again := postKeyed(person, "k", `{"number":"A"}`); !replayedBy(again) || again.Body.String() != first.Body.String() {
		t.Errorf("the person's retry: %d %s", again.Code, again.Body)
	}
	if again := postKeyed(agent, "k", `{"number":"A"}`); !replayedBy(again) || again.Body.String() != other.Body.String() {
		t.Errorf("the agent's retry: %d %s", again.Code, again.Body)
	}
}

// TestKeyKeptBeforeUpgradeStillReplays and TestOldKeyFormEndsAtTTL: a row of the old form (the actor alone) replays while it is younger than
// KeyTTL, and no longer after. TestOldKeyRowAsksItsOp: such a row has no scope names and asks its own row's. TestUncheckedWriteKeepsItsNames:
// a write whose token is not checked keeps the names it asked all the same.
func TestKeyKeptBeforeUpgradeStillReplays(t *testing.T) {
	st := memstore.New(order)
	h, err := Handler([]model.Resource{order}, st)
	if err != nil {
		t.Fatal(err)
	}
	person := actingAs(h, "ann", "", nil)
	checked := func(scopes ...string) http.Handler { return actingAs(h, "ann", "", scopes) }
	owner := "ann" + model.ViaSep
	first := postKeyed(person, "k", `{"number":"A"}`)
	var kr model.KeyRecord
	_ = st.View(context.Background(), func(tx model.Tx) (err error) { kr, _, err = tx.LoadKey(owner, "k", time.Time{}); return })
	if res, err := decodeKept(kr.Value); err != nil || !slices.Equal(res.scopes, []string{"orders:create"}) {
		t.Errorf("an unchecked write keeps the names it asked: %v, %v", res.scopes, err)
	}

	keepAsOld(t, st, owner, "k", "old1", time.Now(), false)
	if w := postKeyed(person, "old1", `{"number":"A"}`); w.Code != 201 || !replayedBy(w) || w.Body.String() != first.Body.String() {
		t.Errorf("a key kept before the upgrade: %d replayed %v %s", w.Code, replayedBy(w), w.Body)
	}

	keepAsOld(t, st, owner, "k", "old2", time.Now().Add(-KeyTTL-time.Minute), false)
	if w := postKeyed(person, "old2", `{"number":"A"}`); w.Code != 201 || replayedBy(w) || w.Body.String() == first.Body.String() {
		t.Errorf("an old-form key older than KeyTTL: %d replayed %v, want a new write", w.Code, replayedBy(w))
	}

	keepAsOld(t, st, owner, "k", "old3", time.Now(), true)
	w := postKeyed(checked("orders:read"), "old3", `{"number":"A"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"insufficient_scope"`) || !strings.Contains(w.Body.String(), `"orders:create"`) {
		t.Errorf("an old row replayed by a token without its op's scope: %d %s", w.Code, w.Body)
	}
	if w := postKeyed(checked("orders:read", "orders:create"), "old3", `{"number":"A"}`); !replayedBy(w) {
		t.Errorf("an old row replayed by a token with it: %d %s", w.Code, w.Body)
	}
}
