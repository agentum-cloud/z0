// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runReplayKeys: the replay laws of Replay.lean on every Store: the replay asks the scope names the write asked (not the rule of the write
// again), a key is owned by its actor and Via, a key kept before the Via still replays while it is younger than KeyTTL, and a batch
// keeps the names of its items.
func runReplayKeys(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	t.Run("FalsifiedRule", func(t *testing.T) { replayFalsifiedRule(t, mk) })
	t.Run("HyperDelete", func(t *testing.T) { replayHyperDelete(t, mk) })
	t.Run("AgentKey", func(t *testing.T) { replayAgentKey(t, mk) })
	t.Run("OldForm", func(t *testing.T) { replayOldForm(t, mk) })
	t.Run("UncheckedBatch", func(t *testing.T) { replayUncheckedBatch(t, mk) })
}

// asVia is h for the actor id acting through via, with the scopes a checked token holds (nil: not checked, as a cookie session).
func asVia(h http.Handler, id, via string, scopes []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := model.WithActor(req.Context(), model.Actor{ID: id, Via: via})
		if scopes != nil {
			ctx = model.WithScopeCheck(ctx, scopes)
		}
		h.ServeHTTP(w, req.WithContext(ctx))
	})
}

func replayed(r reply) bool { return r.hdr.Get("Idempotent-Replayed") == "true" }

type noteRule = func(context.Context, model.Reader, model.Request) (model.Decision, error)

func noteHandler(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store, rule noteRule) http.Handler {
	t.Helper()
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}}, Policy: rule}})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// replayFalsifiedRule (law 1): a rule that allows a write of a draft only is not asked again by the replay, which would find the record no
// longer a draft and refuse its own write: the client would retry with a new key and write twice.
func replayFalsifiedRule(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	h := noteHandler(t, mk, func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if (req.Op == model.OpPatch || req.Op == model.OpDelete) && req.Old["title"] != "draft" {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	})
	for _, method := range []string{"PATCH", "DELETE"} {
		made := mustCreate(t, h, "notes", `{"title":"draft"}`)
		path, body := "/notes/"+made.rec["id"].(string), ""
		if method == "PATCH" {
			body = `{"title":"sent"}`
		}
		send := func() reply { return call(h, method, path, body, "Idempotency-Key", "k"+method, "If-Match", `"1"`) }
		first, again := send(), send()
		if first.code/100 != 2 || again.code != first.code || !replayed(again) || again.body != first.body {
			t.Errorf("%s: first %d %s, replay %d %s", method, first.code, first.body, again.code, again.body)
		}
	}
}

// replayHyperDelete (law 3): the hypermedia answer of a delete shows the record it hid, so its replay asks the get of the deleted records,
// which a rule may hide (a 403); the plain 204 shows none, and asks the names kept alone.
func replayHyperDelete(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	h := noteHandler(t, mk, func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet && req.IncludeDeleted {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	})
	path := "/notes/" + mustCreate(t, h, "notes", `{"title":"t"}`).rec["id"].(string)
	send := func(accept string) reply {
		return call(h, "DELETE", path, "", "Idempotency-Key", "d", "If-Match", `"1"`, "Accept", accept)
	}
	if r := send("application/json"); r.code != 204 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if r := send("application/json"); r.code != 204 || !replayed(r) {
		t.Errorf("the plain replay of the 204: %d %s", r.code, r.body)
	}
	if r := send("application/vnd.z0+json"); r.code != 403 {
		t.Errorf("the hypermedia replay under a rule that hides the deleted: %d %s, want 403", r.code, r.body)
	}
}

// replayAgentKey (law 4): a key is kept under the actor and its Via, so the agent that sends the person's key with the same request writes
// again, and each one's own retry replays.
func replayAgentKey(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := []model.Resource{order}
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	person, agent := asVia(h, "ann", "", nil), asVia(h, "ann", "bot", nil)
	post := func(h http.Handler) reply {
		return call(h, "POST", "/orders", `{"number":"A"}`, "Idempotency-Key", "k")
	}
	first, other := post(person), post(agent)
	if first.code != 201 || other.code != 201 || replayed(other) || other.body == first.body {
		t.Fatalf("the agent with the person's key: %d replayed %v\n%s\n%s", other.code, replayed(other), first.body, other.body)
	}
	if again := post(person); !replayed(again) || again.body != first.body {
		t.Errorf("the person's retry: %d %s", again.code, again.body)
	}
	if again := post(agent); !replayed(again) || again.body != other.body {
		t.Errorf("the agent's retry: %d %s", again.code, again.body)
	}
}

// keptNames are the scope names kept in the value of a key.
func keptNames(t *testing.T, value []byte) []string {
	t.Helper()
	var k struct{ Scopes []string }
	if err := json.Unmarshal(value, &k); err != nil {
		t.Fatal(err)
	}
	return k.Scopes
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
	if err := st.Do(context.Background(), func(tx model.Tx) error { return tx.SaveKey(k, time.Now().Add(-rest.KeyTTL)) }); err != nil {
		t.Fatal(err)
	}
}

// replayOldForm (law 4, the upgrade): a row of the old form (the actor alone) replays while it is younger than KeyTTL and no longer after,
// strictly: at exactly at + KeyTTL it is a new write. A row without names asks its own op's. An unchecked write keeps the names it asked.
func replayOldForm(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := []model.Resource{order}
	st := mk(t, rs)
	h, err := rest.Handler(rs, st)
	if err != nil {
		t.Fatal(err)
	}
	owner := "ann" + model.ViaSep
	person := asVia(h, "ann", "", nil)
	post := func(h http.Handler, key string) reply {
		return call(h, "POST", "/orders", `{"number":"A"}`, "Idempotency-Key", key)
	}
	first := post(person, "k")
	var kr model.KeyRecord
	if err := st.View(context.Background(), func(tx model.Tx) (err error) { kr, _, err = tx.LoadKey(owner, "k", time.Time{}); return }); err != nil {
		t.Fatal(err)
	}
	if got := keptNames(t, kr.Value); !slices.Equal(got, []string{"orders:create"}) {
		t.Errorf("an unchecked write keeps the names it asked: %v", got)
	}

	keepAsOld(t, st, owner, "k", "old1", time.Now(), false)
	if r := post(person, "old1"); r.code != 201 || !replayed(r) || r.body != first.body {
		t.Errorf("a key kept before the upgrade: %d replayed %v %s", r.code, replayed(r), r.body)
	}
	keepAsOld(t, st, owner, "k", "old2", time.Now().Add(-rest.KeyTTL-time.Minute), false)
	if r := post(person, "old2"); r.code != 201 || replayed(r) || r.body == first.body {
		t.Errorf("an old-form key older than KeyTTL: %d replayed %v, want a new write", r.code, replayed(r))
	}

	// the boundary on the instant of the request itself: the row at one microsecond past it replays, the row at exactly it does not (a Store
	// that keeps microseconds keeps the second one a little before it, which is no replay either)
	for _, c := range []struct {
		key    string
		shift  func(since time.Time) time.Time
		replay bool
	}{
		{"edge-in", func(since time.Time) time.Time { return since.Truncate(time.Microsecond).Add(time.Microsecond) }, true},
		{"edge-at", func(since time.Time) time.Time { return since }, false},
	} {
		pinned := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := model.WithAt(req.Context())
			keepAsOld(t, st, owner, "k", c.key, c.shift(model.AtFrom(ctx).Add(-rest.KeyTTL)), false)
			h.ServeHTTP(w, req.WithContext(ctx))
		})
		r := post(asVia(pinned, "ann", "", nil), c.key)
		if r.code != 201 || replayed(r) != c.replay || (r.body == first.body) != c.replay {
			t.Errorf("%s: %d replayed %v, want replayed %v", c.key, r.code, replayed(r), c.replay)
		}
	}

	keepAsOld(t, st, owner, "k", "old3", time.Now(), true)
	checked := func(scopes ...string) http.Handler { return asVia(h, "ann", "", scopes) }
	r := post(checked("orders:read"), "old3")
	if r.code != 403 || !strings.Contains(r.body, `"insufficient_scope"`) || !strings.Contains(r.body, `"orders:create"`) {
		t.Errorf("an old row replayed by a token without its op's scope: %d %s", r.code, r.body)
	}
	if r := post(checked("orders:read", "orders:create"), "old3"); !replayed(r) {
		t.Errorf("an old row replayed by a token with it: %d %s", r.code, r.body)
	}
}

// replayUncheckedBatch (law 2): a batch written with no token check (a cookie session) keeps the names of every item all the same, and its
// replay by a checked token asks them, with the read of each resource it shows.
func replayUncheckedBatch(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := model.Link([]model.Resource{order, product})
	st := mk(t, rs)
	h, err := rest.Handler(rs, st)
	if err != nil {
		t.Fatal(err)
	}
	ops := `{"operations":[{"resource":"orders","op":"create","body":{"number":"B"}},` +
		`{"resource":"products","op":"create","body":{"name":"p","price":1,"listed_at":"2026-01-01T00:00:00Z"}}]}`
	send := func(h http.Handler) reply { return call(h, "POST", "/batch", ops, "Idempotency-Key", "b") }
	first := send(asVia(h, "ann", "", nil))
	if first.code != 200 {
		t.Fatalf("the unchecked batch: %d %s", first.code, first.body)
	}
	var kr model.KeyRecord
	if err := st.View(context.Background(), func(tx model.Tx) (err error) { kr, _, err = tx.LoadKey("ann"+model.ViaSep, "b", time.Time{}); return }); err != nil {
		t.Fatal(err)
	}
	got := keptNames(t, kr.Value)
	slices.Sort(got)
	if !slices.Equal(got, []string{"orders:create", "products:create"}) {
		t.Errorf("an unchecked batch keeps the names of its items: %v", got)
	}
	held := []string{"orders:create", "orders:read", "products:read"}
	if r := send(asVia(h, "ann", "", held)); r.code != 403 || !strings.Contains(r.body, `"insufficient_scope"`) || !strings.Contains(r.body, "products:create") {
		t.Errorf("the replay without the scope of one item: %d %s", r.code, r.body)
	}
	if r := send(asVia(h, "ann", "", append(held, "products:create"))); r.code != 200 || !replayed(r) || r.body != first.body {
		t.Errorf("the replay with every name: %d %s", r.code, r.body)
	}
}
