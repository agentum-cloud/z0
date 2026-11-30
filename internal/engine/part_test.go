// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// The bump of a whole is a write of its row and nothing else: its rule and its hook are not asked, no message of the whole is
// enqueued (the part's message says what was written), and the writers of the whole are those of the parts' writes. The hook of a
// resource that keeps writers sees them as req.Writers and finds no member of that name in the record, on every write.
func TestTheBumpOfAWholeIsNotAWriteOfIt(t *testing.T) {
	var asked, hooked int
	var hookWriters [][]string
	var leaked []string
	whole := model.Resource{Name: "whole", Plural: "wholes", Writers: true, Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 20, Optional: true}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Op != model.ActionGet { // the part's create reads the whole through its get scope: that is no write of it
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
		Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	rs, err := model.EnableOutbox([]model.Resource{whole, part}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := memstore.New(rs...)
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
	if model.Version(got) != 2 || got["updated_by"] != "alice" || !slices.Equal(model.WritersOf(got), []string{"carol", "alice"}) {
		t.Fatalf("the whole after a part: %v", got)
	}

	var msgs []model.Message
	for {
		var m model.Message
		var ok bool
		if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = tx.Claim("r", at.AddDate(10, 0, 0), time.Minute)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		msgs = append(msgs, m)
	}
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
		_, _, err := engine.OpUpdate(ctx, tx, rs[0], id, model.Record{"text": "b"}, by, v)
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
	if len(hookWriters) != 2 || !slices.Equal(hookWriters[0], before) || !slices.Equal(hookWriters[1], append(slices.Clone(before), "fay")) {
		t.Errorf("the hook of a delete and a restore saw %v, want the set before each write", hookWriters)
	}
	do("", func(ctx context.Context, tx model.Tx, by model.Stamp) (err error) {
		got, _, err = tx.Get("whole", id)
		return err
	})
	if want := []string{"carol", "alice", "dan", "eve", "fay", "gil"}; !slices.Equal(model.WritersOf(got), want) {
		t.Errorf("writers %v, want %v", model.WritersOf(got), want)
	}

	// an optional edge left empty bumps nothing and is no error
	do("hal", func(ctx context.Context, tx model.Tx, by model.Stamp) error {
		_, err := engine.OpCreate(ctx, tx, rs[1], model.Record{}, by)
		return err
	})
}
