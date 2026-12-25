// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// treeHandler is the API of docs that an actor reads when it owns them, when they are public, or when a grant row of their own names
// it: with Exists when exists, else with the ids of its grants read through the Reader (the workaround an aggregate replaces). The one who
// holds a grant with write set may also change the doc.
func treeHandler(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store, exists bool) func(actor string) http.Handler {
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "owner", Type: model.String, MaxLength: 20, Filter: true},
		{Name: "public", Type: model.Bool, Optional: true, Filter: true},
	}, Policy: func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		me := req.Actor
		if me == "" {
			return model.Deny(), nil
		}
		switch req.Op {
		case model.OpCreate:
			return model.Allow(model.CondEq("owner", me)), nil
		case model.OpUpdate, model.OpPatch, model.OpDelete:
			return model.Allow(model.CondAny(model.CondEq("owner", me),
				peerExists("share", "doc_id", model.CondEq("grantee", me), model.CondEq("write", true)))), nil
		}
		if exists {
			return model.Allow(model.CondAny(model.CondEq("owner", me), model.CondEq("public", true),
				peerExists("share", "doc_id", model.CondEq("grantee", me)))), nil
		}
		gs, err := rd.List("share", min(model.MaxLimit, model.MaxIn), model.CondEq("grantee", me)) // the id list: it stops at 200 and it is in the cursor
		if err != nil {
			return model.Deny(), err
		}
		var ids []any
		for _, g := range gs {
			ids = append(ids, g["doc_id"])
		}
		if len(ids) == 0 {
			return model.Allow(model.CondAny(model.CondEq("owner", me), model.CondEq("public", true))), nil
		}
		return model.Allow(model.CondAny(model.CondEq("owner", me), model.CondEq("public", true), model.CondIn("id", ids...))), nil
	}}
	grant := model.Resource{Name: "share", Plural: "shares", Fields: []model.Field{
		{Name: "doc_id", Type: model.Ref, Target: "doc", Filter: true},
		{Name: "grantee", Type: model.String, MaxLength: 20, Filter: true},
		{Name: "write", Type: model.Bool, Optional: true, Filter: true},
	}, Policy: treeGrantRule}
	rs := model.Link([]model.Resource{doc, grant})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	return func(actor string) http.Handler { return versioned(as(h, actor)) }
}

// the grants are written but never read: their rule denies a get and a list, and an aggregate reads them raw all the same
func treeGrantRule(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
	if req.Actor == "" || req.Op == model.OpGet || req.Op == model.OpList {
		return model.Deny(), nil
	}
	return model.Allow(), nil
}

// treePages walks alice's docs (a page of 3) and says whether the cursor of the first page still answers 200 after bob gave her one more
// doc: it does with Exists, and with the ids of her grants it does not, since the ids are in the cursor.
func treePages(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store, exists bool) (cursorHolds bool, seen []string, extra string) {
	as := treeHandler(t, mk, exists)
	alice, bob := as("alice"), as("bob")
	var mine []string // what alice sees before bob's new grant
	for i := range 12 {
		body := `{"title":"b","owner":"bob"}`
		if i < 3 {
			body = `{"title":"b","owner":"bob","public":true}`
		}
		id := mustCreate(t, bob, "docs", body).rec["id"].(string)
		if i < 3 {
			mine = append(mine, id)
		}
		if i >= 3 && i < 6 { // read grants; the last of them may write
			mustCreate(t, bob, "shares", `{"doc_id":"`+id+`","grantee":"alice","write":`+map[bool]string{false: "false", true: "true"}[i == 5]+`}`)
			mine = append(mine, id)
		}
	}
	for range 4 {
		mine = append(mine, mustCreate(t, alice, "docs", `{"title":"a","owner":"alice"}`).rec["id"].(string))
	}
	r := call(alice, "GET", "/docs?limit=3", "")
	if r.code != 200 || len(anyItems(r.rec)) != 3 {
		t.Fatalf("the first page: %d %s", r.code, r.body)
	}
	next, _ := r.rec["next"].(string)
	for _, it := range anyItems(r.rec) {
		seen = append(seen, it["id"].(string))
	}
	// bob now gives alice one more doc, one of his private ones
	list := call(bob, "GET", "/docs?owner=bob&limit=50", "")
	for _, it := range anyItems(list.rec) {
		if !slices.Contains(mine, it["id"].(string)) {
			extra = it["id"].(string)
			break
		}
	}
	mustCreate(t, bob, "shares", `{"doc_id":"`+extra+`","grantee":"alice"}`)
	for path := "/docs?limit=3&cursor=" + url.QueryEscape(next); next != ""; path = "/docs?limit=3&cursor=" + url.QueryEscape(next) {
		r := call(alice, "GET", path, "")
		if r.code != 200 {
			return false, seen, extra
		}
		for _, it := range anyItems(r.rec) {
			seen = append(seen, it["id"].(string))
		}
		next, _ = r.rec["next"].(string)
		if len(seen) > 40 {
			t.Fatal("the pages do not end")
		}
	}
	for _, id := range mine {
		if n := countOf(seen, id); n != 1 {
			t.Errorf("a doc alice could see before is listed %d times, want 1: %s", n, id)
		}
	}
	return true, seen, extra
}

func countOf(xs []string, x string) (n int) {
	for _, y := range xs {
		if y == x {
			n++
		}
	}
	return n
}

// runPolicyTreeAPI: a scope that says "mine, or public, or one a grant row names" lists, gets and writes the same set under both
// Stores, goes past the 200 records an id list cannot, and keeps the cursor of a reader when another reader's data changes.
func runPolicyTreeAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	t.Run("CursorHolds", func(t *testing.T) {
		held, seen, extra := treePages(t, mk, true)
		if !held {
			t.Fatal("a new grant broke the cursor of the reader it was given to")
		}
		if len(seen) != 11 || countOf(seen, extra) != 1 { // 3 public, 3 granted, 4 own, and the doc granted in the middle of the walk
			t.Errorf("alice sees %d docs, want 11 with the new one once: %v", len(seen), seen)
		}
	})
	t.Run("IdListBreaksTheCursor", func(t *testing.T) { // the failure an aggregate replaces: the ids are in the digest of the cursor
		if held, _, _ := treePages(t, mk, false); held {
			t.Error("the id list kept the cursor across a new grant: the test no longer shows what Exists is for")
		}
	})
	t.Run("PastTwoHundred", func(t *testing.T) { // an id list stops at 200 grants; the scope of Exists does not
		as := treeHandler(t, mk, true)
		alice, bob := as("alice"), as("bob")
		for range 250 {
			id := mustCreate(t, bob, "docs", `{"title":"b","owner":"bob"}`).rec["id"].(string)
			mustCreate(t, bob, "shares", `{"doc_id":"`+id+`","grantee":"alice"}`)
		}
		seen := map[string]bool{}
		for path := "/docs?limit=100"; path != ""; {
			r := call(alice, "GET", path, "")
			if r.code != 200 {
				t.Fatalf("GET %s: %d %s", path, r.code, r.body)
			}
			for _, it := range anyItems(r.rec) {
				seen[it["id"].(string)] = true
			}
			path = ""
			if next, _ := r.rec["next"].(string); next != "" {
				path = "/docs?limit=100&cursor=" + url.QueryEscape(next)
			}
		}
		if len(seen) != 250 {
			t.Errorf("alice sees %d of the 250 docs granted to her", len(seen))
		}
	})
	t.Run("GetListWrite", func(t *testing.T) { treeGetListWrite(t, mk) })
}

func treeGetListWrite(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	as := treeHandler(t, mk, true)
	alice, bob, carol := as("alice"), as("bob"), as("carol")
	mkDoc := func(h http.Handler, body string) string { return mustCreate(t, h, "docs", body).rec["id"].(string) }
	pub := mkDoc(bob, `{"title":"p","owner":"bob","public":true}`)
	priv := mkDoc(bob, `{"title":"q","owner":"bob"}`)
	ro := mkDoc(bob, `{"title":"r","owner":"bob"}`)
	rw := mkDoc(bob, `{"title":"w","owner":"bob"}`)
	mine := mkDoc(alice, `{"title":"m","owner":"alice"}`)
	roGrant := mustCreate(t, bob, "shares", `{"doc_id":"`+ro+`","grantee":"alice"}`).rec["id"].(string)
	mustCreate(t, bob, "shares", `{"doc_id":"`+rw+`","grantee":"alice","write":true}`)
	ids := func(r reply) []string {
		var out []string
		for _, it := range anyItems(r.rec) {
			out = append(out, it["id"].(string))
		}
		slices.Sort(out)
		return out
	}
	sorted := func(xs ...string) []string { slices.Sort(xs); return xs }
	if got, want := ids(call(alice, "GET", "/docs?limit=50", "")), sorted(pub, ro, rw, mine); !slices.Equal(got, want) {
		t.Errorf("alice lists %v, want %v", got, want)
	}
	if got, want := ids(call(alice, "GET", "/docs?limit=50&owner=bob", "")), sorted(pub, ro, rw); !slices.Equal(got, want) { // a client's filter is ANDed to the scope
		t.Errorf("alice lists bob's docs %v, want %v", got, want)
	}
	if got := ids(call(carol, "GET", "/docs?limit=50", "")); !slices.Equal(got, []string{pub}) {
		t.Errorf("carol lists %v, want the public doc", got)
	}
	for id, want := range map[string]int{pub: 200, ro: 200, rw: 200, priv: 404} {
		if r := call(alice, "GET", "/docs/"+id, ""); r.code != want {
			t.Errorf("alice gets %s: %d, want %d", id, r.code, want)
		}
	}
	// writes: the doc a read grant names may not be changed; the one a write grant names may; the grants the rule of the grants hides still count
	if r := call(alice, "PATCH", "/docs/"+ro, `{"title":"x"}`); r.code != 403 {
		t.Errorf("a patch of a read-granted doc: %d, want 403", r.code)
	}
	if r := call(alice, "PATCH", "/docs/"+rw, `{"title":"x"}`); r.code != 200 {
		t.Errorf("a patch of a write-granted doc: %d %s, want 200", r.code, r.body)
	}
	if r := call(alice, "PATCH", "/docs/"+priv, `{"title":"x"}`); r.code != 404 {
		t.Errorf("a patch of a doc alice cannot get: %d, want 404", r.code)
	}
	if r := call(alice, "POST", "/docs", `{"title":"n","owner":"bob"}`); r.code != 403 {
		t.Errorf("a create for another owner: %d, want 403", r.code)
	}
	// the controls of a document are the probe's: read-only grant, none; write grant, the changes
	hy := func(id string) string {
		return controlsOf(call(alice, "GET", "/docs/"+id, "", "Accept", hyperType).rec)
	}
	if got := hy(ro); got != "" {
		t.Errorf("a read-granted doc offers %q, want none", got)
	}
	if got := hy(rw); got != "delete patch update" {
		t.Errorf("a write-granted doc offers %q, want delete patch update", got)
	}
	// a deleted grant grants nothing
	if r := call(bob, "DELETE", "/shares/"+roGrant, ""); r.code != 204 && r.code != 200 {
		t.Fatalf("delete the grant: %d %s", r.code, r.body)
	}
	if r := call(alice, "GET", "/docs/"+ro, ""); r.code != 404 {
		t.Errorf("a doc whose grant was deleted: %d, want 404", r.code)
	}
	if got, want := ids(call(alice, "GET", "/docs?limit=50", "")), sorted(pub, rw, mine); !slices.Equal(got, want) {
		t.Errorf("alice lists %v after the grant is deleted, want %v", got, want)
	}
}
