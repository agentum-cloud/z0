// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// controlsOf is the names of the controls of a document, sorted, joined by a space.
func controlsOf(doc map[string]any) string {
	c, _ := doc["_controls"].(map[string]any)
	return strings.Join(slices.Sorted(maps.Keys(c)), " ")
}

// runProbeAPI: a document offers a write control only when the rule would not deny it now. The rules are the shapes an author
// writes (a state machine, an owner, a step-up, a create that must start in draft, a reader).
func runProbeAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	var mu sync.Mutex
	type ask struct {
		op model.Op
		at time.Time
	}
	var asks []ask // the writes and probes of "stamp", with the time each was given
	asked := func(req model.Request) {
		mu.Lock()
		defer mu.Unlock()
		asks = append(asks, ask{req.Op, req.At})
	}
	legal := map[string]bool{"draft>review": true, "review>done": true}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "status", Type: model.String, MaxLength: 20, Optional: true},
		{Name: "owner", Type: model.String, MaxLength: 20, Optional: true, Filter: true},
	}, Policy: func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet || req.Op == model.OpList {
			return model.Allow(), nil
		}
		switch req.Actor {
		case "sm": // a CHANGED status must be a legal step: Strict's own guard
			if req.New != nil && req.Old["status"] != req.New["status"] && !legal[req.Old["status"].(string)+">"+req.New["status"].(string)] {
				return model.Deny(), nil
			}
		case "own": // the new record must be the actor's (a delete has no New)
			if req.New != nil && req.New["owner"] != req.Actor {
				return model.Deny(), nil
			}
		case "ledger": // a step-up on every write
			return model.Decision{}, &model.ScopeError{Scopes: []string{"doc:write"}}
		case "start": // a create must be draft: its New is nil in the probe, so it is hidden
			if req.Op == model.OpCreate && req.New["status"] != "draft" {
				return model.Deny(), nil
			}
		case "viewer":
			return model.Deny(), nil
		case "boom":
			return model.Decision{}, errors.New("the rule is broken")
		case "scoped": // the scope leaves out a record of another owner
			return model.Allow(model.CondEq("owner", "own")), nil
		case "stamp":
			asked(req)
		case "lock": // reads the lock of the record's title: the rule of a batch must see the item before it
			if l, ok, err := rd.Get("lock", "00000000-0000-4000-8000-000000000001"); err != nil || ok && l["held"] == true {
				return model.Deny(), err
			}
		}
		return model.Allow(), nil
	}}
	open := func(_ context.Context, _ model.Reader, _ model.Request) (model.Decision, error) {
		return model.Allow(), nil
	}
	lock := model.Resource{Name: "lock", Plural: "locks", Fields: []model.Field{{Name: "held", Type: model.Bool, Optional: true}}, Policy: open}
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "doc_id", Type: model.Ref, Target: "doc", Optional: true}}, Policy: open}
	rs := model.Link([]model.Resource{doc, lock, item})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	d1 := mustCreate(t, admin, "docs", `{"title":"1","status":"draft","owner":"own"}`).rec["id"].(string)
	d2 := mustCreate(t, admin, "docs", `{"title":"2","status":"draft","owner":"x"}`).rec["id"].(string)
	hy := func(actor, path string) reply { return call(as(h, actor), "GET", path, "", "Accept", hyperType) }
	items := func(r reply) []map[string]any {
		var out []map[string]any
		list, _ := r.rec["_items"].([]any)
		for _, it := range list {
			out = append(out, it.(map[string]any))
		}
		return out
	}

	t.Run("Table", func(t *testing.T) { // each rule, as an author writes it, and what a document offers under it
		for _, c := range []struct{ actor, first, second, collection string }{
			{"sm", "delete patch update", "delete patch update", "create search"}, // New = Old is no move: a title edit is legal
			{"own", "delete patch update", "delete", "create search"},             // the second record is not the actor's
			{"ledger", "delete patch update", "delete patch update", "create search"},
			{"start", "delete patch update", "delete patch update", "search"}, // create is asked with New nil, so a start rule hides it
			{"viewer", "", "", "search"},
			{"boom", "delete patch update", "delete patch update", "create search"},
			{"pan", "delete patch update", "delete patch update", "create search"},
			{"scoped", "delete patch update", "", "create search"}, // d2 is outside the scope of the actor
			{"admin", "delete patch update", "delete patch update", "create search"},
		} {
			list := hy(c.actor, "/docs")
			if list.code != 200 {
				t.Fatalf("%s: list %d %s", c.actor, list.code, list.body)
			}
			if got := controlsOf(list.rec); got != c.collection {
				t.Errorf("%s: the controls of the collection are %q, want %q", c.actor, got, c.collection)
			}
			for i, want := range []string{c.first, c.second} {
				id := []string{d1, d2}[i]
				var inList string
				for _, it := range items(list) {
					if it["id"] == id {
						inList = controlsOf(it)
					}
				}
				if inList != want {
					t.Errorf("%s: record %d in a list offers %q, want %q", c.actor, i+1, inList, want)
				}
				if got := controlsOf(hy(c.actor, "/docs/"+id).rec); got != want { // page_independent: a list entry is its get
					t.Errorf("%s: record %d by get offers %q, want %q", c.actor, i+1, got, want)
				}
			}
		}
	})

	t.Run("AbsentRefuses", func(t *testing.T) { // an absent control is a refusal: the write the document left out is a 403
		if r := call(as(h, "viewer"), "PATCH", "/docs/"+d1, `{"title":"z"}`, "If-Match", `"1"`); r.code != 403 {
			t.Errorf("viewer patch: %d %s", r.code, r.body)
		}
		if r := call(as(h, "own"), "PUT", "/docs/"+d2, `{"title":"z","owner":"x"}`, "If-Match", `"1"`); r.code != 403 {
			t.Errorf("own update of another's: %d %s", r.code, r.body)
		}
	})

	t.Run("StepUpIsKept", func(t *testing.T) { // the control that carries the step-up stays, and its request answers it
		r := call(as(h, "ledger"), "PATCH", "/docs/"+d1, `{"title":"z"}`, "If-Match", `"1"`)
		if r.code != 403 || r.rec["code"] != "insufficient_scope" {
			t.Errorf("ledger patch: %d %s", r.code, r.body)
		}
	})

	t.Run("Embedded", func(t *testing.T) { // an embedded target offers what its own get offers
		it := mustCreate(t, admin, "items", `{"doc_id":"`+d2+`"}`).rec["id"].(string)
		for _, actor := range []string{"own", "viewer", "scoped", "admin"} {
			r := hy(actor, "/items/"+it+"?expand=doc")
			emb, _ := r.rec["_embedded"].(map[string]any)
			target, _ := emb["doc"].(map[string]any)
			want := controlsOf(hy(actor, "/docs/"+d2).rec)
			if got := controlsOf(target); target == nil || got != want {
				t.Errorf("%s: the embedded doc offers %q, its get %q (%s)", actor, got, want, r.body)
			}
			list := hy(actor, "/items?expand=doc")
			emb, _ = items(list)[0]["_embedded"].(map[string]any)
			target, _ = emb["doc"].(map[string]any)
			if got := controlsOf(target); target == nil || got != want {
				t.Errorf("%s: the embedded doc of a list offers %q, want %q", actor, got, want)
			}
		}
	})

	t.Run("WriteAnswerAndDeleted", func(t *testing.T) { // the document of a write is drawn as a get draws it; a deleted record offers restore
		r := call(as(h, "own"), "PATCH", "/docs/"+d2, `{"title":"y"}`, "If-Match", `"1"`, "Accept", hyperType)
		if r.code != 403 {
			t.Fatalf("own patch of another's: %d %s", r.code, r.body)
		}
		r = call(as(h, "own"), "POST", "/docs", `{"title":"n","owner":"own"}`, "Accept", hyperType)
		if r.code != 201 || controlsOf(r.rec) != "delete patch update" {
			t.Errorf("own create: %d %s", r.code, controlsOf(r.rec))
		}
		del := call(as(h, "own"), "DELETE", "/docs/"+r.rec["id"].(string), "", "If-Match", `"1.z0"`, "Accept", hyperType)
		if del.code != 200 || controlsOf(del.rec) != "erase restore" {
			t.Errorf("own delete: %d %s", del.code, controlsOf(del.rec))
		}
		if got := controlsOf(hy("viewer", "/docs/"+r.rec["id"].(string)+"").rec); got != "" {
			t.Errorf("a deleted record under a rule that denies the restore offers %q", got)
		}
		if got := controlsOf(hy("own", "/docs/"+r.rec["id"].(string)).rec); got != "erase restore" {
			t.Errorf("a deleted record by get offers %q", got)
		}
	})

	t.Run("PlainJSONAsksNothing", func(t *testing.T) {
		mu.Lock()
		asks = nil
		mu.Unlock()
		if r := call(as(h, "stamp"), "GET", "/docs", ""); r.code != 200 {
			t.Fatalf("plain list: %d", r.code)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(asks) != 0 { // the actor "stamp" has no write rule to run: only a probe would ask it
			t.Errorf("a plain list asked the rule %d times for a write", len(asks))
		}
	})

	t.Run("RequestAt", func(t *testing.T) { // the probe and the write of one call see one instant; the next call a later one
		mu.Lock()
		asks = nil
		mu.Unlock()
		r := call(as(h, "stamp"), "PATCH", "/docs/"+d1, `{"title":"at"}`, "If-Match", `"`+versionOf(t, h, d1)+`"`, "Accept", hyperType)
		if r.code != 200 {
			t.Fatalf("stamp patch: %d %s", r.code, r.body)
		}
		mu.Lock()
		first := slices.Clone(asks)
		asks = nil
		mu.Unlock()
		if len(first) < 2 || first[0].op != model.OpPatch || first[0].at.IsZero() { // the write, then the probe of its answer
			t.Fatalf("asks of one call: %+v", first)
		}
		for _, a := range first {
			if !a.at.Equal(first[0].at) {
				t.Errorf("the instants of one call differ: %+v", first)
			}
		}
		stamped, err := time.Parse(time.RFC3339Nano, r.rec["updated_at"].(string)) // the stamp of the write is the instant the rule saw
		if err != nil || !stamped.Truncate(time.Microsecond).Equal(first[0].at.Truncate(time.Microsecond)) {
			t.Errorf("the write is stamped %v (%v), the rule saw At %v", r.rec["updated_at"], err, first[0].at)
		}
		call(as(h, "stamp"), "GET", "/docs", "", "Accept", hyperType)
		mu.Lock()
		defer mu.Unlock()
		if len(asks) == 0 || !asks[0].at.After(first[0].at) {
			t.Errorf("the next call is not later: %+v after %v", asks, first[0].at)
		}
	})

	t.Run("NoConditionalGet", func(t *testing.T) { // a document with probed controls never answers 304
		first := hy("admin", "/docs/"+d1)
		r := call(as(h, "admin"), "GET", "/docs/"+d1, "", "Accept", hyperType, "If-None-Match", first.hdr.Get("ETag"))
		if r.code != http.StatusOK || r.rec["_controls"] == nil {
			t.Errorf("If-None-Match: %d %s", r.code, r.body)
		}
	})

	t.Run("BatchRuleSeesTheEarlierItem", func(t *testing.T) { // the memo lives in a read's View, never in a write
		const lockID = "00000000-0000-4000-8000-000000000001"
		if r := call(admin, "POST", "/locks", `{"id":"`+lockID+`","held":false}`); r.code != 201 {
			t.Fatalf("lock: %d %s", r.code, r.body)
		}
		lk := as(h, "lock")
		v := versionOf(t, h, d1)
		patch := `{"resource":"docs","op":"patch","id":"` + d1 + `","if_match":` + v + `,"body":{"title":"b"}}`
		take := `{"resource":"locks","op":"patch","id":"` + lockID + `","if_match":1,"body":{"held":true}}`
		if r := call(lk, "POST", "/batch", `{"operations":[`+patch+`]}`); r.code != 200 {
			t.Fatalf("a batch while the lock is free: %d %s", r.code, r.body)
		}
		patch2 := `{"resource":"docs","op":"patch","id":"` + d1 + `","if_match":` + versionOf(t, h, d1) + `,"body":{"title":"c"}}`
		// the first item reads the lock free, the second takes it, and the third must read it held
		patch3 := `{"resource":"docs","op":"patch","id":"` + d1 + `","if_match":` + nextVersion(t, h, d1) + `,"body":{"title":"d"}}`
		r := call(lk, "POST", "/batch", `{"operations":[`+patch2+`,`+take+`,`+patch3+`]}`)
		if r.code != 403 {
			t.Errorf("a batch whose third rule must see the lock the second took: %d %s", r.code, r.body)
		}
	})

	t.Run("MemoLivesForOneCall", func(t *testing.T) { // what a read memoized is gone with its View: the next call reads the lock again
		const lockID = "00000000-0000-4000-8000-000000000001"
		lk := as(h, "lock")
		if got := controlsOf(call(lk, "GET", "/docs/"+d1, "", "Accept", hyperType).rec); got != "delete patch update" {
			t.Fatalf("the lock is free: the doc offers %q", got)
		}
		g := call(admin, "GET", "/locks/"+lockID, "")
		if r := call(admin, "PATCH", "/locks/"+lockID, `{"held":true}`, "If-Match", `"`+strconv.Itoa(int(g.rec["version"].(float64)))+`"`); r.code != 200 {
			t.Fatalf("take the lock: %d %s", r.code, r.body)
		}
		if got := controlsOf(call(lk, "GET", "/docs/"+d1, "", "Accept", hyperType).rec); got != "" {
			t.Errorf("the lock is held: the doc offers %q, want none (a memo shared by two calls answers with the lock of the first)", got)
		}
	})
}

// versionOf is the version of record id of docs, by a get.
func versionOf(t *testing.T, h http.Handler, id string) string {
	t.Helper()
	r := call(as(h, "admin"), "GET", "/docs/"+id, "")
	v, _ := r.rec["version"].(float64)
	if r.code != 200 || v < 1 {
		t.Fatalf("version of %s: %d %s", id, r.code, r.body)
	}
	return strconv.Itoa(int(v))
}

// nextVersion is the version the record has after one more write.
func nextVersion(t *testing.T, h http.Handler, id string) string {
	t.Helper()
	v, _ := strconv.Atoi(versionOf(t, h, id))
	return strconv.Itoa(v + 1)
}

// countingStore counts the Lists and the aggregates of a peer resource that rules make, to tell a memoized read from a repeated one.
type countingStore struct {
	model.Store
	n    *atomic.Int64
	fail *atomic.Bool // the Lists of the peer fail, as a database does
}

type countingTx struct {
	model.Tx
	n    *atomic.Int64
	fail *atomic.Bool
}

func (c countingStore) Do(ctx context.Context, fn func(model.Tx) error) error {
	return c.Store.Do(ctx, func(tx model.Tx) error { return fn(countingTx{tx, c.n, c.fail}) })
}

func (c countingStore) View(ctx context.Context, fn func(model.Tx) error) error {
	return c.Store.View(ctx, func(tx model.Tx) error { return fn(countingTx{tx, c.n, c.fail}) })
}

func (c countingTx) List(resource string, q model.Query) ([]model.Record, error) {
	if resource == "peer" {
		c.n.Add(1)
		if c.fail.Load() {
			return nil, errors.New("the database failed")
		}
	}
	return c.Tx.List(resource, q)
}

// Aggregate counts the aggregates over a peer as it counts its Lists: an aggregate is how a rule asks "is there a peer".
func (c countingTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	if resource == "peer" {
		c.n.Add(1)
		if c.fail.Load() {
			return "", false, errors.New("the database failed")
		}
	}
	return c.Tx.Aggregate(resource, g, field, filters)
}

// runProbeMemo: the reads of the rules that the probe makes are shared inside one read's View, so a list of five records whose
// rule reads a peer reads it once; a write, and each item of a batch, reads it for itself.
func runProbeMemo(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	open := func(_ context.Context, _ model.Reader, _ model.Request) (model.Decision, error) {
		return model.Allow(), nil
	}
	peer := model.Resource{Name: "peer", Plural: "peers", Fields: []model.Field{{Name: "n", Type: model.String, MaxLength: 5, Optional: true}}, Policy: open}
	var peerID string // the record that the rule reads by id
	row := model.Resource{Name: "row", Plural: "rows", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 20, Optional: true}},
		Policy: func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			if req.Op == model.OpGet || req.Op == model.OpList {
				return model.Allow(), nil
			}
			ps, err := rd.List("peer", 1)
			if err != nil {
				return model.Decision{}, err
			}
			if len(ps) != 1 || ps[0]["n"] != "orig" { // an earlier ask of the call changed what it got: the memo hands out its own copy
				return model.Deny(), nil
			}
			ps[0]["n"] = "mutated"
			g, ok, err := rd.Get("peer", peerID)
			if err != nil || !ok || g["n"] != "orig" {
				return model.Decision{}, err
			}
			g["n"] = "mutated"
			if req.Op == model.OpDelete { // two limits are two reads: the memo keys on the limit
				if ps, err = rd.List("peer", 2); err != nil || len(ps) != 2 {
					return model.Deny(), err
				}
			}
			return model.Allow(), nil
		}}
	rs := model.Link([]model.Resource{peer, row})
	var reads atomic.Int64
	var fail atomic.Bool
	h, err := rest.Handler(rs, countingStore{mk(t, rs), &reads, &fail})
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	for range 2 {
		peerID = mustCreate(t, admin, "peers", `{"n":"orig"}`).rec["id"].(string)
	}
	var ids []string
	for i := range 5 {
		ids = append(ids, mustCreate(t, admin, "rows", `{"title":"`+strconv.Itoa(i)+`"}`).rec["id"].(string))
	}
	reads.Store(0)
	r := call(admin, "GET", "/rows", "", "Accept", hyperType)
	if r.code != 200 || len(r.rec["_items"].([]any)) != 5 {
		t.Fatalf("list: %d %s", r.code, r.body)
	}
	for _, it := range r.rec["_items"].([]any) {
		if got := controlsOf(it.(map[string]any)); got != "delete patch update" {
			t.Errorf("a record of the list offers %q, want every control (a rule that changes what it read must not change what the next ask reads)", got)
		}
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("a list of 5 records and their controls read the peer %d times, want 2 (one for each limit asked)", n)
	}
	fail.Store(true)
	if r := call(admin, "GET", "/rows", "", "Accept", hyperType); r.code != 500 {
		t.Errorf("a list whose probe meets a database error: %d, want 500 (an error of the database is the read's error)", r.code)
	}
	fail.Store(false)
	reads.Store(0)
	if r := call(admin, "PATCH", "/rows/"+ids[0], `{"title":"w"}`, "If-Match", `"`+versionOfRow(t, h, ids[0])+`"`); r.code != 200 {
		t.Fatalf("patch: %d %s", r.code, r.body)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("a write read the peer %d times, want 1", n)
	}
	reads.Store(0)
	var ops []string
	for _, id := range ids[1:3] {
		ops = append(ops, `{"resource":"rows","op":"patch","id":"`+id+`","if_match":`+versionOfRow(t, h, id)+`,"body":{"title":"b"}}`)
	}
	reads.Store(0)
	if r := call(admin, "POST", "/batch", `{"operations":[`+strings.Join(ops, ",")+`]}`); r.code != 200 {
		t.Fatalf("batch: %d %s", r.code, r.body)
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("a batch of two items read the peer %d times, want 2 (one per item, never shared)", n)
	}
}

// runProbeExists: an Exists of the scope is one read for each record of a document however many controls ask it, and a page of
// four records reads it four times (the write's own admits reads it through the transaction, raw).
func runProbeExists(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{
		{Name: "status", Type: model.String, MaxLength: 5, Enum: []string{"a", "b", "c"}, Default: "a", Filter: true},
	}, Actions: []model.Action{
		{Name: "mab", Field: "status", To: "b", From: []string{"a"}},
		{Name: "mac", Field: "status", To: "c", From: []string{"a"}},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.OpGet || req.Op == model.OpList || req.Actor == "admin" {
			return model.Allow(), nil
		}
		return model.Allow(peerExists("peer", "item_id", model.CondEq("label", "t1"))), nil
	}}
	peer := model.Resource{Name: "peer", Plural: "peers", Fields: []model.Field{
		{Name: "item_id", Type: model.Ref, Target: "item", Filter: true},
		{Name: "label", Type: model.String, MaxLength: 5, Filter: true},
	}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	rs := model.Link([]model.Resource{item, peer})
	var reads atomic.Int64
	var fail atomic.Bool
	h, err := rest.Handler(rs, countingStore{mk(t, rs), &reads, &fail})
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	var ids []string
	for range 3 {
		id := mustCreate(t, admin, "items", `{}`).rec["id"].(string)
		mustCreate(t, admin, "peers", `{"item_id":"`+id+`","label":"t1"}`)
		ids = append(ids, id)
	}
	reads.Store(0)
	d := call(as(h, "u"), "GET", "/items/"+ids[0], "", "Accept", hyperType)
	if got := controlsOf(d.rec); got != "delete mab mac patch update" {
		t.Errorf("the controls of the document: %q, want every control (the scope holds)", got)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("a document with 5 controls read the Exists %d times, want 1 (one for the record, shared by its controls)", n)
	}
	mustCreate(t, admin, "items", `{}`) // no peer: its scope is empty, and an empty answer is shared as well
	reads.Store(0)
	call(as(h, "u"), "GET", "/items", "", "Accept", hyperType)
	if n := reads.Load(); n != 4 {
		t.Errorf("a list of 4 records read the Exists %d times, want 4", n)
	}
	fail.Store(true)
	if r := call(as(h, "u"), "GET", "/items/"+ids[0], "", "Accept", hyperType); r.code != 500 {
		t.Errorf("a document whose probe meets a database error in an Exists: %d, want 500", r.code)
	}
}

// versionOfRow is the version of record id of rows, by a get.
func versionOfRow(t *testing.T, h http.Handler, id string) string {
	t.Helper()
	r := call(as(h, "admin"), "GET", "/rows/"+id, "")
	v, _ := r.rec["version"].(float64)
	if r.code != 200 || v < 1 {
		t.Fatalf("version of %s: %d %s", id, r.code, r.body)
	}
	return strconv.Itoa(int(v))
}

// runProbeCut: a page whose targets the store cut at 8 MiB reads the target of its first record alone; that target is probed too.
func runProbeCut(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	customer := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "bio", Type: model.Text, Optional: true}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Actor == "viewer" && req.Op != model.OpGet && req.Op != model.OpList {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer"}},
		Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	rs := model.Link([]model.Resource{customer, order})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	bio := strings.Repeat("x", 900_000)
	for range 12 {
		c := mustCreate(t, admin, "customers", `{"bio":"`+bio+`"}`).rec["id"].(string)
		mustCreate(t, admin, "orders", `{"customer_id":"`+c+`"}`)
	}
	r := call(as(h, "viewer"), "GET", "/orders?limit=12&sort=-created_at&expand=customer", "", "Accept", hyperType)
	list, _ := r.rec["_items"].([]any)
	if r.code != 200 || len(list) == 0 || len(list) >= 12 {
		t.Fatalf("the page: %d with %d orders, want a page the targets cut: %.200s", r.code, len(list), r.body)
	}
	for i, it := range list {
		emb, _ := it.(map[string]any)["_embedded"].(map[string]any)
		target, _ := emb["customer"].(map[string]any)
		if target == nil || controlsOf(target) != "" {
			t.Errorf("order %d of the page: its customer offers %q (nil %v), want none: the viewer's rule denies every write", i, controlsOf(target), target == nil)
		}
	}
}

// runProbeSecret: a get or a list neither selects nor opens a Secret (it is sealed at rest, and one seal that does not open must fail no
// read), so the rule of its probe sees the record without it; the rule of the write sees it and decides. No rule a table makes can read a
// Secret (secret_field), so only a rule written in Go, as here, can tell the two apart: the control it offers is refused by the write.
// Law: Sealed.moved_row_refused
func runProbeSecret(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	vault := model.Resource{Name: "vault", Plural: "vaults", Fields: []model.Field{{Name: "pin", Type: model.String, MaxLength: 20, Optional: true, Secret: true}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Op == model.OpDelete && req.Old["pin"] == "locked" || (req.Op == model.OpRestore || req.Op == model.OpErase) && req.Old["pin"] == "nore" {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}
	rs := model.Link([]model.Resource{vault})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	locked := mustCreate(t, admin, "vaults", `{"pin":"locked"}`).rec["id"].(string)
	open := mustCreate(t, admin, "vaults", `{"pin":"open"}`).rec["id"].(string)
	locked2 := mustCreate(t, admin, "vaults", `{"pin":"locked"}`).rec["id"].(string) // the newest: a read that drops the last record misses it
	nore := mustCreate(t, admin, "vaults", `{"pin":"nore"}`).rec["id"].(string)
	if r := call(admin, "DELETE", "/vaults/"+nore, "", "If-Match", `"1.z0"`); r.code != 200 && r.code != 204 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	for id, want := range map[string]string{locked: "delete patch update", open: "delete patch update", locked2: "delete patch update", nore: "erase restore"} {
		if got := controlsOf(call(admin, "GET", "/vaults/"+id, "", "Accept", hyperType).rec); got != want {
			t.Errorf("get of vault %s offers %q, want %q", id, got, want)
		}
	}
	items := anyItems2(call(admin, "GET", "/vaults?include_deleted=true", "", "Accept", hyperType).rec)
	if len(items) != 4 {
		t.Fatalf("the list has %d vaults, want 4", len(items))
	}
	for _, it := range items { // the list is the get, for a deleted record too
		want := map[any]string{locked: "delete patch update", locked2: "delete patch update", open: "delete patch update", nore: "erase restore"}[it["id"]]
		if got := controlsOf(it); got != want {
			t.Errorf("list of vaults offers %q for %v, want %q", got, it["id"], want)
		}
	}
	if r := call(admin, "DELETE", "/vaults/"+locked, "", "If-Match", `"1.z0"`); r.code != 403 { // the write's rule sees the pin
		t.Errorf("delete of a locked vault: %d %s, want 403", r.code, r.body)
	}
	if r := call(admin, "POST", "/vaults/"+nore+"/restore", "", "If-Match", `"2.z0"`); r.code != 403 {
		t.Errorf("restore of a vault its pin keeps deleted: %d %s, want 403", r.code, r.body)
	}
}

// anyItems2 is the _items of a hypermedia page.
func anyItems2(page model.Record) (out []map[string]any) {
	list, _ := page["_items"].([]any)
	for _, it := range list {
		out = append(out, it.(map[string]any))
	}
	return out
}
