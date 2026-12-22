// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The bump of a whole is a write of its row and nothing else: its rule and its hook are not asked, no message of the whole is
// enqueued (the part's message says what was written), and the writers of the whole are those of the parts' writes. The hook of a
// resource that keeps writers sees them as req.Writers and finds no member of that name in the record, on every write.
func TestTheBumpOfAWholeIsNotAWriteOfIt(t *testing.T) {
	t.Parallel()
	var asked, hooked int
	var hookWriters [][]model.Author
	var leaked []string
	whole := model.Resource{Name: "whole", Plural: "wholes", Writers: true, Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 20, Optional: true}},
		Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
			if req.Op != model.OpGet { // the part's create reads the whole through its get scope: that is no write of it
				asked++
			}
			return model.Allow(), nil
		},
		Hook: func(_ context.Context, req model.Request, rec map[string]any) error {
			hooked++
			hookWriters = append(hookWriters, req.Writers)
			for _, m := range []map[string]any{rec, req.Old, req.New} {
				if _, has := m[model.WritersField]; has {
					leaked = append(leaked, string(req.Op))
				}
			}
			return nil
		}}
	part := model.Resource{Name: "part", Plural: "parts", Fields: []model.Field{{Name: "whole_id", Type: model.Ref, Target: "whole", Part: true, Optional: true}},
		Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }}
	rs, err := model.EnableOutbox([]model.Resource{whole, part}, []model.OutboxHandler{{Name: "h"}})
	if err != nil {
		t.Fatal(err)
	}
	s := testdb.NewStore(t, rs...)
	testdb.Runs(t, s, "h")
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	do := func(actor string, fn func(ctx context.Context, tx model.Tx, by model.Stamp) error) {
		t.Helper()
		ctx := model.WithActor(t.Context(), model.Actor{ID: actor})
		if err := s.Do(ctx, func(tx model.Tx) error { return fn(ctx, tx, model.Stamp{At: at, By: actor}) }); err != nil {
			t.Fatal(err)
		}
	}
	var w, p model.Record
	do("carol", func(ctx context.Context, tx model.Tx, by model.Stamp) (err error) {
		w, err = engine.OpCreate(ctx, tx, rs[0], model.Record{"text": "a"}, by)
		return err
	})
	asked, hooked = 0, 0
	do("alice", func(ctx context.Context, tx model.Tx, by model.Stamp) (err error) {
		p, err = engine.OpCreate(ctx, tx, rs[1], model.Record{"whole_id": w["id"]}, by)
		return err
	})
	if asked != 0 || hooked != 0 {
		t.Fatalf("the bump asked the rule %d times and the hook %d times", asked, hooked)
	}
	var got model.Record
	do("", func(ctx context.Context, tx model.Tx, by model.Stamp) (err error) {
		got, _, err = engine.GetLive(tx, "whole", w["id"].(string))
		return err
	})
	if model.Version(got) != 2 || got["updated_by"] != "alice" || !slices.Equal(actors(model.WritersOf(got)), []string{"carol", "alice"}) {
		t.Fatalf("the whole after a part: %v", got)
	}

	var msgs []model.Message
	for {
		var m model.Message
		var ok bool
		if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = testdb.Claim(tx, "r", "h", at.AddDate(10, 0, 0), time.Minute)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		msgs = append(msgs, m)
	}
	slices.SortFunc(msgs, func(a, b model.Message) int { return strings.Compare(b.Resource, a.Resource) }) // rows of one due instant are claimed in no defined order
	if len(msgs) != 2 || msgs[0].Resource != "whole" || msgs[0].Version != 1 || msgs[1].Resource != "part" {
		t.Fatalf("the messages are the whole's create and the part's create, got %+v", msgs)
	}

	// every write of the whole itself runs the hook with the set and without the member
	ifm := func(id string) int64 {
		var v int64
		do("", func(_ context.Context, tx model.Tx, _ model.Stamp) error {
			r, _, err := tx.Get("whole", id)
			v = model.Version(r)
			return err
		})
		return v
	}
	id := w["id"].(string)
	v := ifm(id)
	do("dan", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpUpdate(ctx, tx, rs[0], id, model.Record{"text": "b"}, engine.NamesOf(model.Record{"text": "b"}), by, v)
		return err
	})
	v = ifm(id)
	do("eve", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpPatch(ctx, tx, rs[0], id, model.Record{"text": "c"}, by, v)
		return err
	})
	// the part leaves, so the whole may go
	do("eve", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpDelete(ctx, tx, rs[1], p["id"].(string), by, 1)
		return err
	})
	hookWriters = nil
	v = ifm(id)
	do("fay", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpDelete(ctx, tx, rs[0], id, by, v)
		return err
	})
	v = ifm(id)
	do("gil", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpRestore(ctx, tx, rs[0], id, by, v)
		return err
	})
	if len(leaked) != 0 {
		t.Errorf("the hook found the writers in the record of %v", leaked)
	}
	before := []string{"carol", "alice", "dan", "eve"}
	if len(hookWriters) != 2 || !slices.Equal(actors(hookWriters[0]), before) || !slices.Equal(actors(hookWriters[1]), append(slices.Clone(before), "fay")) {
		t.Errorf("the hook of a delete and a restore saw %v, want the set before each write", hookWriters)
	}
	do("", func(ctx context.Context, tx model.Tx, by model.Stamp) (err error) {
		got, _, err = tx.Get("whole", id)
		return err
	})
	if want := []string{"carol", "alice", "dan", "eve", "fay", "gil"}; !slices.Equal(actors(model.WritersOf(got)), want) {
		t.Errorf("writers %v, want %v", actors(model.WritersOf(got)), want)
	}

	// an optional edge left empty bumps nothing and is no error
	do("hal", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, err := engine.OpCreate(ctx, tx, rs[1], model.Record{}, by)
		return err
	})
}

// actors is the actors of a set of writers, in order.
func actors(ws []model.Author) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Actor
	}
	return out
}

// A chain of parts (order, line, option) is bumped from the bottom to the top, each once, with the writer in every set; two resources that
// are parts of each other end the walk at the record that was written, and two edges that name one record bump it once.
func TestAChainOfPartsIsBumpedOnceAndACycleEnds(t *testing.T) {
	t.Parallel()
	allow := func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }
	ref := func(name, target string) model.Field {
		return model.Field{Name: name, Type: model.Ref, Target: target, Part: true, Optional: true}
	}
	rs := model.Link([]model.Resource{
		{Name: "order", Plural: "orders", Writers: true, Judge: allow, Fields: []model.Field{{Name: "n", Type: model.Int, Optional: true}}},
		{Name: "line", Plural: "lines", Writers: true, Judge: allow, Fields: []model.Field{ref("order_id", "order"), {Name: "order2_id", Type: model.Ref, Target: "order", Part: true, Optional: true, Inverse: "lines2"}}},
		{Name: "opt", Plural: "opts", Judge: allow, Fields: []model.Field{ref("line_id", "line")}},
		// a and b are parts of each other
		{Name: "ca", Plural: "cas", Writers: true, Judge: allow, Fields: []model.Field{ref("cb_id", "cb")}},
		{Name: "cb", Plural: "cbs", Writers: true, Judge: allow, Fields: []model.Field{ref("ca_id", "ca")}},
	})
	s := testdb.NewStore(t, rs...)
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	do := func(actor, via string, fn func(ctx context.Context, tx model.Tx, by model.Stamp) error) {
		t.Helper()
		ctx := model.WithActor(t.Context(), model.Actor{ID: actor, Via: via})
		if err := s.Do(ctx, func(tx model.Tx) error { return fn(ctx, tx, model.Stamp{At: at, By: actor}) }); err != nil {
			t.Fatal(err)
		}
	}
	get := func(resource, id string) (rec model.Record) {
		do("", "", func(_ context.Context, tx model.Tx, _ model.Stamp) (err error) {
			rec, _, err = tx.Get(resource, id)
			return err
		})
		return rec
	}
	create := func(actor, via string, r model.Resource, rec model.Record) string {
		var out model.Record
		do(actor, via, func(ctx context.Context, tx model.Tx, by model.Stamp) (err error) {
			out, err = engine.OpCreate(ctx, tx, r, rec, by)
			return err
		})
		return out["id"].(string)
	}
	o := create("carol", "", rs[0], model.Record{})
	l := create("carol", "", rs[1], model.Record{"order_id": o, "order2_id": o}) // two edges, one order
	if model.Version(get("order", o)) != 2 {
		t.Fatalf("a line with two edges to one order bumped it %d times", model.Version(get("order", o))-1)
	}
	p := create("alice", "bot", rs[2], model.Record{"line_id": l})
	ln, or := get("line", l), get("order", o)
	if model.Version(ln) != 2 || model.Version(or) != 3 || or["updated_by"] != "alice" {
		t.Fatalf("an option reached the line at version %d and the order at %d", model.Version(ln), model.Version(or))
	}
	want := []model.Author{{Actor: "carol"}, {Actor: "alice", Via: "bot"}}
	if !slices.Equal(model.WritersOf(ln), want) || !slices.Equal(model.WritersOf(or), want) {
		t.Fatalf("writers of the line %v and of the order %v, want %v in both", model.WritersOf(ln), model.WritersOf(or), want)
	}
	do("dan", "", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpDelete(ctx, tx, rs[2], p, by, 1)
		return err
	})
	if model.Version(get("line", l)) != 3 || model.Version(get("order", o)) != 4 {
		t.Fatalf("a delete of the option left the line at %d and the order at %d", model.Version(get("line", l)), model.Version(get("order", o)))
	}

	// the cycle: a names b and b names a; a write of a bumps b, and b's own parent is the record that was written
	a := create("carol", "", rs[3], model.Record{})
	b := create("carol", "", rs[4], model.Record{"ca_id": a}) // bumps a: a is at version 2
	do("carol", "", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, _, err := engine.OpPatch(ctx, tx, rs[3], a, model.Record{"cb_id": b}, by, 2)
		return err
	})
	ra, rb := get("ca", a), get("cb", b)
	if model.Version(ra) != 3 || model.Version(rb) != 2 {
		t.Fatalf("after one write of a in the cycle: a is at %d (want 3: its create, the bump by b, its own write), b at %d (want 2)", model.Version(ra), model.Version(rb))
	}
}
