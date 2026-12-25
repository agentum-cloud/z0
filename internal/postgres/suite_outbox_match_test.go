// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// apiMatch is the API of s as alice, with the outbox on for the handlers hs.
func apiMatch(t *testing.T, s model.Store, hs ...model.OutboxHandler) http.Handler {
	t.Helper()
	rs, err := model.EnableOutbox(Resources(), hs)
	if err != nil {
		t.Fatal(err)
	}
	h, err := rest.Handler(rs, s)
	if err != nil {
		t.Fatal(err)
	}
	return versioned(as(h, "alice"))
}

// rowsOfHandler takes every row of handler now, far in the future, so call it once per handler: it is how a test reads the rows.
func rowsOfHandler(t *testing.T, s model.Store, handler string) (out []model.Message) {
	t.Helper()
	for {
		m, ok := claimFor(t, s, "reader", handler, t0.AddDate(200, 0, 0))
		if !ok {
			return out
		}
		out = append(out, m)
	}
}

// totalOver is a Match that says "big" for a write whose new record has a total over n.
func totalOver(n int64, tags ...string) func(context.Context, model.Request) []string {
	return func(_ context.Context, req model.Request) []string {
		if v, _ := strconv.ParseInt(fmt.Sprint(req.New["total"]), 10, 64); v > n { // the Store's own type of an Int, whichever it is
			return tags
		}
		return nil
	}
}

// matchChoosesRows: a handler with a Match gets a row, with the tags, only for the write that Match selects; a handler without
// one gets a row, with no tags, for every write; an empty answer is no row; tags come back in order, duplicates kept.
func matchChoosesRows(t *testing.T, s model.Store) {
	h := apiMatch(t, s,
		model.OutboxHandler{Name: "big", Match: totalOver(500, "big")},
		model.OutboxHandler{Name: "all"},
		model.OutboxHandler{Name: "dup", Match: totalOver(0, "c", "a", "b", "a", "a")},
		model.OutboxHandler{Name: "empty", Match: func(context.Context, model.Request) []string { return []string{} }})
	small := mustCreate(t, h, "orders", `{"number":"A","total":400}`).rec["id"].(string)
	large := mustCreate(t, h, "orders", `{"number":"B","total":900}`).rec["id"].(string)
	if rows := rowsOfHandler(t, s, "big"); len(rows) != 1 || rows[0].RecordID != large || !slices.Equal(rows[0].Tags, []string{"big"}) {
		t.Errorf("big: rows = %+v, want one for %s with [big] (not %s)", rows, large, small)
	}
	rows := rowsOfHandler(t, s, "all")
	if len(rows) != 2 || rows[0].Tags != nil || rows[1].Tags != nil {
		t.Errorf("all: rows = %+v, want two with nil tags", rows)
	}
	if rows := rowsOfHandler(t, s, "dup"); len(rows) != 2 || !slices.Equal(rows[0].Tags, []string{"c", "a", "b", "a", "a"}) || !slices.Equal(rows[1].Tags, []string{"c", "a", "b", "a", "a"}) {
		t.Errorf("dup: rows = %+v, want two with [c a b a a]", rows)
	}
	if rows := rowsOfHandler(t, s, "empty"); len(rows) != 0 {
		t.Errorf("empty: %d rows for a Match that says no tag", len(rows))
	}
	if m := peekFor(t, s, rows[0].ID, "all"); m.Tags != nil {
		t.Errorf("a row without tags reads back as %#v, want nil", m.Tags)
	}
	tags := []string{"x", "y"} // the Store keeps its own copy of the tags it is given
	m := message(model.OpCreate, t0)
	m.Tags = tags
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.EnqueueAll([]model.Message{m}) }); err != nil {
		t.Fatal(err)
	}
	tags[0] = "changed"
	if got := peekFor(t, s, m.ID, m.Handler).Tags; !slices.Equal(got, []string{"x", "y"}) {
		t.Errorf("tags read back as %v after the caller changed its slice, want [x y]", got)
	}
	none := message(model.OpCreate, t0) // an empty list reads back as no list
	none.Tags = []string{}
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.EnqueueAll([]model.Message{none}) }); err != nil {
		t.Fatal(err)
	}
	if got := peekFor(t, s, none.ID, none.Handler).Tags; got != nil {
		t.Errorf("an empty list of tags reads back as %#v, want nil", got)
	}
}

// matchTagsAreCopies: the tags of a message that leaves the Store are the caller's own: changing those of a claim or of a read
// changes neither the next read nor the next claim.
func matchTagsAreCopies(t *testing.T, s model.Store) {
	m := message(model.OpCreate, t0)
	m.Tags = []string{"x", "y"}
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.EnqueueAll([]model.Message{m}) }); err != nil {
		t.Fatal(err)
	}
	check := func(what string, got []string) {
		t.Helper()
		if !slices.Equal(got, []string{"x", "y"}) {
			t.Fatalf("%s: tags %v, want [x y]", what, got)
		}
		got[0] = "CHANGED"
	}
	for i, now := range []time.Time{t0, t0.Add(2 * lease)} { // the second claim takes the row whose lease ran out
		c, ok := claimFor(t, s, "r", m.Handler, now)
		if !ok {
			t.Fatalf("claim %d found no row", i+1)
		}
		check(fmt.Sprintf("claim %d", i+1), c.Tags)
		check("a read after a claim", peekFor(t, s, m.ID, m.Handler).Tags)
		check("a read after a read", peekFor(t, s, m.ID, m.Handler).Tags)
	}
}

// matchSides: a Match sees the record before and after: Old is nil for a create, New is nil for a delete, and both are there
// for an update and for a restore (New is the restored record); the request is the write's own (resource, op, actor).
func matchSides(t *testing.T, s model.Store) {
	var seen []model.Request
	h := apiMatch(t, s, model.OutboxHandler{Name: "spy", Match: func(_ context.Context, req model.Request) []string {
		seen = append(seen, req)
		return []string{string(req.Op)}
	}})
	id := mustCreate(t, h, "orders", `{"number":"A","total":1}`).rec["id"].(string)
	for _, st := range []struct{ method, path, body string }{{"PUT", "", `{"number":"B","total":2}`}, {"DELETE", "", ""}, {"POST", "/restore", ""}} {
		if r := call(h, st.method, "/orders/"+id+st.path, st.body); r.code/100 != 2 {
			t.Fatalf("%s: %d %s", st.method, r.code, r.body)
		}
	}
	if len(seen) != 4 {
		t.Fatalf("Match was called %d times for four writes", len(seen))
	}
	for i, want := range []struct {
		op         model.Op
		old, new_  any
		oldN, newN bool
	}{{model.OpCreate, nil, "A", false, true}, {model.OpUpdate, "A", "B", true, true}, {model.OpDelete, "B", nil, true, false}, {model.OpRestore, "B", "B", true, true}} {
		got := seen[i]
		if got.Op != want.op || got.Resource != "order" || got.Actor != "alice" || (got.Old != nil) != want.oldN || (got.New != nil) != want.newN {
			t.Errorf("call %d: %+v, want op %s, old present %v, new present %v", i, got, want.op, want.oldN, want.newN)
		}
		if want.oldN && got.Old["number"] != want.old || want.newN && got.New["number"] != want.new_ {
			t.Errorf("call %d: old %v new %v, want %v and %v", i, got.Old["number"], got.New["number"], want.old, want.new_)
		}
	}
	if seen[3].Old["deleted_at"] == nil || seen[3].New["deleted_at"] != nil {
		t.Errorf("a restore: old %v new %v, want the deleted record and the restored one", seen[3].Old, seen[3].New)
	}
	if rows := rowsOfHandler(t, s, "spy"); len(rows) != 4 {
		t.Errorf("%d rows for four writes", len(rows))
	}
}

// matchFailsTheWrite: a Match that panics, and one whose tag is not text, fail the write: the record is not there and no handler
// has a row, though the handler before it had already been given its row in the same transaction.
func matchFailsTheWrite(t *testing.T, s model.Store) {
	for name, bad := range map[string]func(context.Context, model.Request) []string{
		"panic": func(context.Context, model.Request) []string { panic("boom") },
		"nul":   func(context.Context, model.Request) []string { return []string{"a\x00b"} },
		"nul0":  func(context.Context, model.Request) []string { return []string{"\x00a"} },
		"utf8":  func(context.Context, model.Request) []string { return []string{"a\xffb"} },
	} {
		h := apiMatch(t, s, model.OutboxHandler{Name: "first"}, model.OutboxHandler{Name: "bad", Match: bad})
		if r := call(h, "POST", "/orders", `{"number":"`+name+`","total":1}`); r.code != 500 {
			t.Errorf("%s: a write whose handler fails answered %d %s, want 500", name, r.code, r.body)
		}
		if r := call(h, "GET", "/orders?limit=100", ""); r.code != 200 || len(anyItems(r.rec)) != 0 {
			t.Errorf("%s: the failed write left a record: %d %s", name, r.code, r.body)
		}
		for _, hn := range []string{"first", "bad"} {
			if rows := rowsOfHandler(t, s, hn); len(rows) != 0 {
				t.Errorf("%s: the failed write left %d rows for %s", name, len(rows), hn)
			}
		}
	}
	for _, tag := range []string{"a\x00b", "\x00a", "a\xffb"} { // the Store itself refuses them alike
		err := s.Do(t.Context(), func(tx model.Tx) error {
			m := message(model.OpCreate, t0)
			m.Tags = []string{"ok", tag}
			return tx.EnqueueAll([]model.Message{m})
		})
		if err == nil {
			t.Errorf("the Store accepted the tag %q", tag)
		}
	}
}

// matchIsWriteTime: the tags of a row are what Match said of the write's own records, whatever the record becomes after it: a
// record written draft, sent, paid gives the rows draft, sent, paid, and one more write does not change a row already made.
func matchIsWriteTime(t *testing.T, s model.Store) {
	var latest string // what a Match that looked at the state of the day would say: the number the record has now
	h := apiMatch(t, s, model.OutboxHandler{Name: "state", Match: func(_ context.Context, req model.Request) []string {
		return []string{fmt.Sprint(req.Old["number"]) + ">" + fmt.Sprint(req.New["number"])}
	}})
	id := mustCreate(t, h, "orders", `{"number":"draft"}`).rec["id"].(string)
	for _, n := range []string{"sent", "paid"} {
		if r := call(h, "PUT", "/orders/"+id, `{"number":"`+n+`"}`); r.code != 200 {
			t.Fatalf("%s: %d %s", n, r.code, r.body)
		}
		latest = n
	}
	byVersion := map[int64][]string{}
	for _, m := range rowsOfHandler(t, s, "state") {
		byVersion[m.Version] = m.Tags
	}
	want := map[int64][]string{1: {"<nil>>draft"}, 2: {"draft>sent"}, 3: {"sent>paid"}}
	if len(byVersion) != 3 {
		t.Fatalf("rows by version %v, want %v (the record is %s now)", byVersion, want, latest)
	}
	for v, tags := range want {
		if !slices.Equal(byVersion[v], tags) {
			t.Errorf("version %d: tags %v, want %v", v, byVersion[v], tags)
		}
	}
}

// matchRerun: a write the Store runs twice (the first run rolled back, as on a serialization failure) calls Match again, on the
// records of the second run, and leaves one row, with the tags of the second call.
func matchRerun(t *testing.T, s model.Store) {
	calls := 0
	h := apiMatch(t, Rerun(s), model.OutboxHandler{Name: "n", Match: func(context.Context, model.Request) []string {
		calls++
		return []string{"call-" + strconv.Itoa(calls)}
	}})
	id := mustCreate(t, h, "orders", `{"number":"A"}`).rec["id"].(string)
	if r := call(h, "PUT", "/orders/"+id, `{"number":"B"}`); r.code != 200 {
		t.Fatalf("update: %d %s", r.code, r.body)
	}
	if calls != 4 {
		t.Errorf("Match was called %d times for two writes that ran twice, want 4", calls)
	}
	byVersion := map[int64][]string{}
	for _, m := range rowsOfHandler(t, s, "n") {
		if _, twice := byVersion[m.Version]; twice {
			t.Errorf("two rows of version %d", m.Version)
		}
		byVersion[m.Version] = m.Tags
	}
	if len(byVersion) != 2 || !slices.Equal(byVersion[1], []string{"call-2"}) || !slices.Equal(byVersion[2], []string{"call-4"}) {
		t.Errorf("rows by version %v, want one each, with the tags of the second run: call-2 and call-4", byVersion)
	}
}
