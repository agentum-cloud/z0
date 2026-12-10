// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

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
// again), a key is owned by its actor and Via and lives KeyTTL, and a batch keeps the names of its items.
func runReplayKeys(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	t.Run("FalsifiedRule", func(t *testing.T) { replayFalsifiedRule(t, mk) })
	t.Run("HyperDelete", func(t *testing.T) { replayHyperDelete(t, mk) })
	t.Run("AgentKey", func(t *testing.T) { replayAgentKey(t, mk) })
	t.Run("KeptNames", func(t *testing.T) { replayKeptNames(t, mk) })
	t.Run("UncheckedBatch", func(t *testing.T) { replayUncheckedBatch(t, mk) })
	t.Run("Shown", func(t *testing.T) { replayShown(t, mk) })
	t.Run("UncheckedMoveWithEdit", func(t *testing.T) { replayUncheckedMoveWithEdit(t, mk) })
	t.Run("KeyOwners", func(t *testing.T) { replayKeyOwners(t, mk) })
}

// asVia is h for the actor id acting through via, with the scopes a checked token holds (nil: not checked, as a cookie session).
func asVia(h http.Handler, id, via string, scopes []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		a := model.Actor{ID: id, Via: via}
		if scopes != nil {
			a.Token = &model.Token{Scopes: scopes, Check: true}
		}
		ctx := model.WithActor(req.Context(), a)
		h.ServeHTTP(w, req.WithContext(ctx))
	})
}

func replayed(r reply) bool { return r.hdr.Get("Idempotent-Replayed") == "true" }

type noteRule = func(context.Context, model.Reader, model.Request) (model.Decision, error)

func noteHandler(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store, rule noteRule) http.Handler {
	t.Helper()
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Policy: rule,
		Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}, {Name: "memo", Type: model.String, MaxLength: 50, Optional: true},
			{Name: "state", Type: model.String, MaxLength: 10, Enum: []string{"draft", "sent"}, Default: "draft"}},
		Moves: []model.Move{{Name: "send", Field: "state", To: "sent", From: []string{"draft"}}}}})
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
		if (req.Op == model.OpPatch || req.Op == model.OpDelete) && (req.Old["title"] != "draft" || req.Action == "send" && req.Old["state"] != "draft") {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	})
	for _, c := range []struct{ method, suffix, body string }{{"PATCH", "", `{"title":"sent"}`}, {"DELETE", "", ""}, {"POST", "/send", ""}} {
		made := mustCreate(t, h, "notes", `{"title":"draft"}`)
		path := "/notes/" + made.rec["id"].(string) + c.suffix
		send := func() reply {
			return call(h, c.method, path, c.body, "Idempotency-Key", "k"+c.method, "If-Match", `"1"`)
		}
		first, again := send(), send()
		if first.code/100 != 2 || again.code != first.code || !replayed(again) || again.body != first.body {
			t.Errorf("%s: first %d %s, replay %d %s", c.method, first.code, first.body, again.code, again.body)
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
	if r := send("application/vnd.z0+json"); r.code != 204 || !replayed(r) || r.body != "" {
		t.Errorf("the hypermedia replay under a rule that hides the deleted: %d %q, want the kept 204 replayed with an empty body", r.code, r.body)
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

// keepUnder keeps the answer kept for owner under key again, for newOwner under newKey, at the time at; strip leaves out the scope names,
// as a row of a store fault has none.
func keepUnder(t *testing.T, st model.Store, owner, key, newOwner, newKey string, at time.Time, strip bool) {
	t.Helper()
	var k model.KeyRecord
	if err := st.Do(context.Background(), func(tx model.Tx) (err error) { k, _, err = tx.LoadKey(owner, key, time.Time{}); return }); err != nil || k.Key == "" {
		t.Fatalf("the key %q of %q: %+v, %v", key, owner, k, err)
	}
	k.Actor, k.Key, k.At = newOwner, newKey, at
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

// replayKeptNames (laws 2 and 4): an unchecked write keeps the names it asked; a key older than KeyTTL is a new write; a row without names
// is a store fault, answered 500 and never as no names.
func replayKeptNames(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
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

	keepUnder(t, st, owner, "k", owner, "old2", time.Now().Add(-rest.KeyTTL-time.Minute), false)
	if r := post(person, "old2"); r.code != 201 || replayed(r) || r.body == first.body {
		t.Errorf("a key older than KeyTTL: %d replayed %v, want a new write", r.code, replayed(r))
	}

	keepUnder(t, st, owner, "k", owner, "bare", time.Now(), true)
	for _, h := range []http.Handler{person, asVia(h, "ann", "", []string{"orders:read", "orders:create"})} {
		if r := post(h, "bare"); r.code != 500 || replayed(r) {
			t.Errorf("a kept row without names: %d replayed %v %s, want a store fault (500)", r.code, replayed(r), r.body)
		}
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

// replayShown (law 3, Calvin's ruling 2026-12-09): the write's own names come first (a 403 that never names read); then a token that may
// not read the record (it lacks read, the get rule denies, the record is out of scope) gets the kept status and the header with an empty
// body, never a 403 or a 404. A record it may read is shown as that get shows it: masked, and in hypermedia.
func replayShown(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	get, getErr := model.Allow(), error(nil)
	h := noteHandler(t, mk, func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet {
			return get, getErr
		}
		return model.Allow(), nil
	})
	person := asVia(h, "ann", "", nil)
	checked := func(scopes ...string) http.Handler { return asVia(h, "ann", "", scopes) }
	create := func(h http.Handler, hdr ...string) reply {
		return call(h, "POST", "/notes", `{"title":"t"}`, append([]string{"Idempotency-Key", "k"}, hdr...)...)
	}
	first := create(person)
	if first.code != 201 {
		t.Fatalf("create: %d %s", first.code, first.body)
	}
	empty := func(what string, r reply) {
		t.Helper()
		if r.code != 201 || !replayed(r) || r.body != "" || r.hdr.Get("Location") != "" {
			t.Errorf("%s: %d %q %v, want 201 replayed with an empty body", what, r.code, r.body, r.hdr)
		}
	}
	get = model.Deny()
	empty("a get rule that denies", create(person))
	getErr = &model.ScopeError{Scopes: []string{"notes:secret"}}
	empty("a get rule that asks a scope the token lacks (step-up)", create(person))
	getErr = nil
	get = model.Allow(model.CondEq("title", "other"))
	empty("a record out of scope", create(person))
	get = model.Mask(model.Allow(), map[string]model.Cond{"title": model.CondEq("title", "x")})
	if r := create(person); r.code != 201 || !replayed(r) || strings.Contains(r.body, `"title"`) || !strings.Contains(r.body, `"id"`) {
		t.Errorf("a record the get masks: %d %s, want it without its title", r.code, r.body)
	}
	get = model.Allow()
	if r := create(person); r.body != first.body {
		t.Errorf("the replay of a record the get shows: %s, want %s", r.body, first.body)
	}
	if r := create(person, "Accept", "application/vnd.z0+json"); r.code != 201 || !replayed(r) || !strings.Contains(r.hdr.Get("Content-Type"), "vnd.z0+json") || !strings.Contains(r.body, `"id"`) {
		t.Errorf("a live record in hypermedia: %d %s %v", r.code, r.body, r.hdr)
	}
	empty("a token with only create", create(checked("notes:create")))
	if r := create(checked("notes:read")); r.code != 403 || !strings.Contains(r.body, "insufficient_scope") || !strings.Contains(r.body, "notes:create") || strings.Contains(r.body, "notes:read") {
		t.Errorf("a token without the write's name: %d %s, want 403 naming notes:create alone", r.code, r.body)
	}
	ops := `{"operations":[{"resource":"notes","op":"create","body":{"title":"b"}}]}`
	batch := func(h http.Handler) reply { return call(h, "POST", "/batch", ops, "Idempotency-Key", "b") }
	if r := batch(person); r.code != 200 || !strings.Contains(r.body, `"record"`) {
		t.Fatalf("the batch: %d %s", r.code, r.body)
	}
	get = model.Deny()
	if r := batch(person); r.code != 200 || !replayed(r) || !strings.Contains(r.body, `"status":201`) || strings.Contains(r.body, `"record"`) {
		t.Errorf("a batch item that may not be read: %d %s, want its status and no record", r.code, r.body)
	}
}

// replayUncheckedMoveWithEdit (law 2): a move with another edit, written with no token check, keeps both names, and its replay by a checked
// token asks both.
func replayUncheckedMoveWithEdit(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	h := noteHandler(t, mk, func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil })
	path := "/notes/" + mustCreate(t, h, "notes", `{"title":"draft"}`).rec["id"].(string)
	send := func(h http.Handler) reply {
		return call(h, "PATCH", path, `{"state":"sent","memo":"m"}`, "Idempotency-Key", "me", "If-Match", `"1"`)
	}
	first := send(asVia(h, "ann", "", nil))
	if first.code != 200 {
		t.Fatalf("the unchecked move with an edit: %d %s", first.code, first.body)
	}
	if r := send(asVia(h, "ann", "", []string{"notes:read", "notes:send"})); r.code != 403 || !strings.Contains(r.body, "notes:update") || strings.Contains(r.body, "notes:send") {
		t.Errorf("the replay without the name of the edit: %d %s, want 403 naming notes:update", r.code, r.body)
	}
	if r := send(asVia(h, "ann", "", []string{"notes:read", "notes:send", "notes:update"})); r.code != 200 || !replayed(r) || r.body != first.body {
		t.Errorf("the replay with both names: %d %s", r.code, r.body)
	}
}

// replayKeyOwners (law 4): an expired row that is not yet purged is replaced by the new write of the same key.
func replayKeyOwners(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := []model.Resource{order}
	st := mk(t, rs)
	h, err := rest.Handler(rs, st)
	if err != nil {
		t.Fatal(err)
	}
	post := func(key string) reply { return call(h, "POST", "/orders", `{"number":"A"}`, "Idempotency-Key", key) }
	first := post("k")
	keepUnder(t, st, model.ViaSep, "k", model.ViaSep, "exp", time.Now().Add(-rest.KeyTTL-time.Minute), false)
	again := post("exp")
	if again.code != 201 || replayed(again) || again.body == first.body {
		t.Fatalf("an expired row of the same key: %d replayed %v, want a new write", again.code, replayed(again))
	}
	if r := post("exp"); !replayed(r) || r.body != again.body {
		t.Errorf("the new write replaced the expired row: %d replayed %v %s", r.code, replayed(r), r.body)
	}
}
