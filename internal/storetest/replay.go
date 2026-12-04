// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runReplayAPI: an idempotent replay sends the kept answer only if a GET of the kept record by the same actor would be answered
// now: 403 where the rule refuses (a denial, an error, a panic), 404, the body of a GET of an absent id, where the snapshot is
// outside the scope; asked once, the key kept by a refusal, the fingerprint tested first, a record deleted since still replays.
func runReplayAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	var noteGets atomic.Int64                                         // the get questions asked of the rule of note
	var denyNoteGet, panicNoteGet, errNoteGet, denyDocGet atomic.Bool // a rule that allows every write and refuses a get
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "team", Type: model.String, MaxLength: 20, Filter: true},
	}, Policy: func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet {
			noteGets.Add(1)
			if panicNoteGet.Load() {
				panic("boom")
			}
			if errNoteGet.Load() {
				return model.Decision{}, errors.New("secret cause")
			}
			if denyNoteGet.Load() {
				return model.Deny(), nil
			}
		}
		team := "none" // the team of the actor is a membership that can go
		ms, err := rd.List("member", 1, model.CondEq("actor", req.Actor))
		if err != nil {
			return model.Decision{}, err
		}
		if len(ms) > 0 {
			team = ms[0]["team"].(string)
		}
		return model.Allow(model.CondEq("team", team)), nil
	}}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Op == model.OpGet && denyDocGet.Load() {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{
		{Name: "actor", Type: model.String, MaxLength: 20, Filter: true},
		{Name: "team", Type: model.String, MaxLength: 20},
	}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	plain := model.Resource{Name: "plain", Plural: "plains", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}}, Policy: model.Closed}
	rs := model.Link([]model.Resource{note, doc, member, plain})
	store := mk(t, rs)
	h, err := rest.Handler(rs, store)
	if err != nil {
		t.Fatal(err)
	}
	alice, admin := as(h, "alice"), as(h, "admin")
	join := func() string {
		return mustCreate(t, admin, "members", `{"actor":"alice","team":"a"}`).rec["id"].(string)
	}
	leave := func(id string) {
		t.Helper()
		if r := call(admin, "DELETE", "/members/"+id, "", "If-Match", `"1"`); r.code != 204 {
			t.Fatalf("leave: %d %s", r.code, r.body)
		}
	}
	absent := call(alice, "GET", "/notes/0b7b2c3a-0000-4000-8000-000000000001", "") // what a GET of an invisible record answers
	if absent.code != 404 {
		t.Fatalf("the get of an absent id: %d %s", absent.code, absent.body)
	}
	member1 := join()

	// the replay of a create: the kept answer, once, with the header
	first := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1")
	if first.code != 201 {
		t.Fatalf("create: %d %s", first.code, first.body)
	}
	before := noteGets.Load()
	again := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1")
	if again.code != 201 || again.body != first.body || again.hdr.Get("Idempotent-Replayed") != "true" || again.hdr.Get("Location") != first.hdr.Get("Location") {
		t.Errorf("a replay in the scope: %d %s, want the first answer", again.code, again.body)
	}
	if n := noteGets.Load() - before; n != 1 {
		t.Errorf("the rule was asked %d times for one replay, want 1", n)
	}

	// the same key with another body is 422 before any policy, also for an actor with no access
	leave(member1)
	if r := call(alice, "POST", "/notes", `{"title":"other","team":"a"}`, "Idempotency-Key", "k1"); r.code != 422 || r.rec["code"] != "key_reused" {
		t.Errorf("another body, the actor without a scope: %d %s, want 422 key_reused", r.code, r.body)
	}
	// the scope of the actor changed: the snapshot is outside it, so a replay is what a GET of an absent id answers, and
	// it keeps the key
	gone := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1")
	if gone.code != 404 || gone.body != absent.body || gone.hdr.Get("Idempotent-Replayed") != "" {
		t.Errorf("a replay outside the scope: %d %s, want %d %s", gone.code, gone.body, absent.code, absent.body)
	}
	member1 = join()
	if r := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1"); r.code != 201 || r.body != first.body {
		t.Errorf("the replay after the actor is back: %d %s, want the kept answer again", r.code, r.body)
	}

	// a rule that denies the get: 403 as a GET, the write that was allowed notwithstanding; the key stays
	denyNoteGet.Store(true)
	if r := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1"); r.code != 403 || r.rec["code"] != "forbidden" || r.hdr.Get("Idempotent-Replayed") != "" {
		t.Errorf("a replay under a rule that denies the get: %d %s, want 403 forbidden", r.code, r.body)
	}
	w1 := call(alice, "POST", "/notes", `{"title":"w","team":"a"}`, "Idempotency-Key", "w1") // write-only: the write is allowed
	if w1.code != 201 {
		t.Fatalf("a create under a rule that denies the get: %d %s", w1.code, w1.body)
	}
	if r := call(alice, "POST", "/notes", `{"title":"w","team":"a"}`, "Idempotency-Key", "w1"); r.code != 403 {
		t.Errorf("the replay of a write-only record: %d %s, want 403 at once", r.code, r.body)
	}
	denyNoteGet.Store(false)
	if r := call(alice, "POST", "/notes", `{"title":"w","team":"a"}`, "Idempotency-Key", "w1"); r.code != 201 || r.body != w1.body {
		t.Errorf("the replay after the refusal: %d %s, want the kept answer", r.code, r.body)
	}

	// a rule that panics on the replay refuses; it is not a 500
	panicNoteGet.Store(true)
	if r := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1"); r.code != 403 || strings.Contains(r.body, "boom") {
		t.Errorf("a rule that panics on a replay: %d %s, want 403", r.code, r.body)
	}
	panicNoteGet.Store(false)

	// a rule that returns an error on the replay refuses too, with the generic text: the cause is not shown
	errNoteGet.Store(true)
	if r := call(alice, "POST", "/notes", `{"title":"t","team":"a"}`, "Idempotency-Key", "k1"); r.code != 403 || r.rec["code"] != "forbidden" || strings.Contains(r.body, "secret cause") {
		t.Errorf("a rule that fails on a replay: %d %s, want 403 forbidden without the cause", r.code, r.body)
	}
	errNoteGet.Store(false)

	// the replay of a patch
	id := first.rec["id"].(string)
	p := call(alice, "PATCH", "/notes/"+id, `{"title":"p"}`, "Idempotency-Key", "p1", "If-Match", `"1"`)
	if p.code != 200 {
		t.Fatalf("patch: %d %s", p.code, p.body)
	}
	if r := call(alice, "PATCH", "/notes/"+id, `{"title":"p"}`, "Idempotency-Key", "p1", "If-Match", `"1"`); r.code != 200 || r.body != p.body || r.hdr.Get("Idempotent-Replayed") != "true" {
		t.Errorf("the replay of a patch: %d %s, want the kept answer", r.code, r.body)
	}
	leave(member1)
	if r := call(alice, "PATCH", "/notes/"+id, `{"title":"p"}`, "Idempotency-Key", "p1", "If-Match", `"1"`); r.code != 404 || r.body != absent.body {
		t.Errorf("the replay of a patch outside the scope: %d %s, want 404", r.code, r.body)
	}
	member1 = join()

	// a record deleted since still replays: the snapshot is tested, no row is read
	dk := call(alice, "POST", "/notes", `{"title":"d2","team":"a"}`, "Idempotency-Key", "d1")
	did := dk.rec["id"].(string)
	if r := call(alice, "DELETE", "/notes/"+did, "", "If-Match", `"1"`); r.code != 204 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if g := call(alice, "GET", "/notes/"+did, ""); g.code != 404 {
		t.Fatalf("get of the deleted: %d", g.code)
	}
	if r := call(alice, "POST", "/notes", `{"title":"d2","team":"a"}`, "Idempotency-Key", "d1"); r.code != 201 || r.body != dk.body {
		t.Errorf("the replay of a record deleted since: %d %s, want the kept answer", r.code, r.body)
	}

	// TestAReplayedDeleteUnderAScopedRuleAnswersTheKeptAnswer: a delete takes the key; its replay is the answer kept, plain or
	// hypermedia, not the 404 a GET of the deleted record gives, and the record is gone still
	for _, accept := range []string{"application/json", "application/vnd.z0+json"} {
		made := call(alice, "POST", "/notes", `{"title":"dk","team":"a"}`)
		dpath := "/notes/" + made.rec["id"].(string)
		send := func() reply {
			return call(alice, "DELETE", dpath, "", "If-Match", `"1"`, "Idempotency-Key", "del-"+accept, "Accept", accept)
		}
		want := 204
		if accept != "application/json" {
			want = 200
		}
		done := send()
		if done.code != want {
			t.Fatalf("delete (%s): %d %s", accept, done.code, done.body)
		}
		if r := send(); r.code != want || r.body != done.body || r.hdr.Get("Idempotent-Replayed") != "true" {
			t.Errorf("the replay of a delete (%s): %d %s, want %d %s", accept, r.code, r.body, want, done.body)
		}
		leave(member1) // the rule puts the record outside alice's scope now
		r := send()
		if accept == "application/json" && (r.code != 204 || r.body != "" || r.hdr.Get("Idempotent-Replayed") != "true") {
			t.Errorf("the replay of a plain delete under a rule that now refuses: %d %s, want 204 and no body", r.code, r.body)
		}
		if accept != "application/json" && (r.code != 404 || r.body != absent.body) {
			t.Errorf("the replay of a delete that shows a record outside the scope: %d %s, want 404", r.code, r.body)
		}
		member1 = join()
	}

	// a batch of two resources: every record against the rule of its own resource, one refusal refuses all, and says nothing of which
	ops := `{"operations":[{"resource":"notes","op":"create","body":{"title":"b","team":"a"}},{"resource":"docs","op":"create","body":{"title":"b"}}]}`
	b := call(alice, "POST", "/batch", ops, "Idempotency-Key", "b1")
	if b.code != 200 {
		t.Fatalf("batch: %d %s", b.code, b.body)
	}
	if r := call(alice, "POST", "/batch", ops, "Idempotency-Key", "b1"); r.code != 200 || r.body != b.body || r.hdr.Get("Idempotent-Replayed") != "true" {
		t.Errorf("the replay of a batch: %d %s, want the kept answer", r.code, r.body)
	}
	// two records of one resource: the rule of that resource is asked once, not for each record
	two := `{"operations":[{"resource":"notes","op":"create","body":{"title":"x","team":"a"}},{"resource":"notes","op":"create","body":{"title":"y","team":"a"}}]}`
	if r := call(alice, "POST", "/batch", two, "Idempotency-Key", "b2"); r.code != 200 {
		t.Fatalf("batch of two notes: %d %s", r.code, r.body)
	}
	asked := noteGets.Load()
	if r := call(alice, "POST", "/batch", two, "Idempotency-Key", "b2"); r.code != 200 || r.hdr.Get("Idempotent-Replayed") != "true" {
		t.Errorf("the replay of a batch of two notes: %d %s, want the kept answer", r.code, r.body)
	}
	if n := noteGets.Load() - asked; n != 1 {
		t.Errorf("the rule of note was asked %d times for a batch of two notes, want 1", n)
	}

	denyDocGet.Store(true) // the second resource refuses
	refusal := call(alice, "POST", "/batch", ops, "Idempotency-Key", "b1")
	if refusal.code != 403 || refusal.rec["errors"] != nil || strings.Contains(refusal.body, "docs") {
		t.Errorf("a batch whose second resource refuses the get: %d %s, want 403 that names no item", refusal.code, refusal.body)
	}
	leave(member1) // the first record is now outside its scope as well: a denial is first
	if r := call(alice, "POST", "/batch", ops, "Idempotency-Key", "b1"); r.code != 403 {
		t.Errorf("a batch with a denial and a record outside the scope: %d %s, want 403", r.code, r.body)
	}
	denyDocGet.Store(false)
	if r := call(alice, "POST", "/batch", ops, "Idempotency-Key", "b1"); r.code != 404 || r.body != absent.body || r.rec["errors"] != nil {
		t.Errorf("a batch with a record outside the scope: %d %s, want 404", r.code, r.body)
	}
	join()
	if r := call(alice, "POST", "/batch", ops, "Idempotency-Key", "b1"); r.code != 200 || r.body != b.body {
		t.Errorf("the replay of the batch once the actor is back: %d %s, want the kept answer again", r.code, r.body)
	}

	// a resource with no rule while another has one: an answer kept by an app with no policy is refused, not sent
	open := make([]model.Resource, len(rs))
	for i, r := range rs {
		r.Policy = nil
		open[i] = r
	}
	open = model.Link(open)
	ho, err := rest.Handler(open, store)
	if err != nil {
		t.Fatal(err)
	}
	pk := call(as(ho, "alice"), "POST", "/plains", `{"title":"p"}`, "Idempotency-Key", "n1")
	if pk.code != 201 {
		t.Fatalf("create of a resource with no rule in an app with no policy: %d %s", pk.code, pk.body)
	}
	if r := call(as(ho, "alice"), "POST", "/plains", `{"title":"p"}`, "Idempotency-Key", "n1"); r.code != 201 || r.body != pk.body {
		t.Errorf("the replay with no policy at all: %d %s, want the kept answer", r.code, r.body)
	}
	if r := call(alice, "POST", "/plains", `{"title":"p"}`, "Idempotency-Key", "n1"); r.code != 403 || r.rec["code"] != "forbidden" || r.hdr.Get("Idempotent-Replayed") != "" {
		t.Errorf("a replay of a resource with no rule while another has one: %d %s, want 403 forbidden", r.code, r.body)
	}
}
