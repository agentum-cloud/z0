// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The cases of RefScope at the engine: check A judges the Refs a write names (the body's, whatever the value; one the write changes; every one
// of a create and a restore) and never reads a Ref an update keeps, so a withdrawn get changes no answer about a kept target.

const dflt = "22222222-3333-4444-8555-666666666666" // the part a replace that leaves part_id out names: its Default

var errNoPart = errors.New("no part has this code")

// parts is a part, whose get the rows give whole, or, once withdrawn, only for the part named "open"; and a use that names a part. The use's
// Hook moves the edge to the part a note "move:<id>" names, patches the use a note "touch:<id>" names through its Writer, and resolves a code
// to the part of that name: by a raw read, or, with throughGet, by the actor's get as well (a part the actor cannot get is no part).
type parts struct {
	t                   *testing.T
	part, use           model.Resource
	store               model.Store
	revoked, throughGet atomic.Bool
	id                  map[string]string
}

func newParts(t *testing.T) *parts {
	t.Helper()
	p := &parts{t: t, id: map[string]string{}}
	open := func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }
	part := model.Resource{Name: "part", Plural: "parts", Fields: []model.Field{{Name: "name", Type: model.String, Filter: true, MaxLength: model.MaxIndexed}},
		Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
			if req.Op == model.OpGet && p.revoked.Load() {
				return model.Allow(model.CondEq("name", "open")), nil
			}
			return model.Allow(), nil
		}}
	use := model.Resource{Name: "use", Plural: "uses", Judge: open, Hook: p.hook, Fields: []model.Field{
		{Name: "note", Type: model.String, Optional: true},
		{Name: "code", Type: model.String, Optional: true},
		{Name: "part_id", Type: model.Ref, Target: "part", Filter: true, Optional: true, Default: dflt}}}
	rs := model.Link([]model.Resource{part, use})
	p.part, p.use = rs[0], rs[1]
	p.store = testdb.NewStore(t, rs...)
	p.do(func(tx model.Tx) error {
		for _, name := range []string{"open", "s", "o", "d"} {
			rec := model.Record{"name": name}
			if name == "d" {
				rec["id"] = dflt
			}
			out, err := engine.OpCreate(p.ctx(), tx, p.part, rec, model.Stamp{})
			if err != nil {
				return err
			}
			p.id[name] = out["id"].(string)
		}
		return nil
	})
	return p
}

func (p *parts) hook(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op == model.OpDelete || req.Op == model.OpRestore {
		return nil
	}
	note, _ := rec["note"].(string)
	if id, ok := strings.CutPrefix(note, "move:"); ok {
		rec["part_id"] = id
	}
	if id, ok := strings.CutPrefix(note, "touch:"); ok {
		if err := model.WriterFrom(ctx).Patch("use", id, map[string]any{"note": "touched"}); err != nil {
			return err
		}
	}
	code, _ := rec["code"].(string)
	if code == "" {
		return nil
	}
	found, err := model.ReaderFrom(ctx).List("part", 2, model.CondEq("name", code))
	if err != nil || len(found) != 1 {
		return cmpErr(err, errNoPart)
	}
	id, _ := found[0]["id"].(string)
	if p.throughGet.Load() { // the module's duty: a code resolves only to a part the actor can get, so a hidden one is no part
		if _, ok, err := model.GetterFrom(ctx)(ctx, "part", id); err != nil || !ok {
			return cmpErr(err, errNoPart)
		}
	}
	rec["part_id"] = id
	return nil
}

func cmpErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

func (p *parts) ctx() context.Context {
	return model.WithActor(p.t.Context(), model.Actor{ID: "alice"})
}

func (p *parts) do(f func(tx model.Tx) error) {
	p.t.Helper()
	if err := p.store.Do(p.t.Context(), f); err != nil {
		p.t.Fatal(err)
	}
}

// try runs one write in its own transaction and answers its error.
func (p *parts) try(f func(ctx context.Context, tx model.Tx) error) error {
	return p.store.Do(p.t.Context(), func(tx model.Tx) error { return f(p.ctx(), tx) })
}

func (p *parts) create(rec model.Record) (string, error) {
	var id string
	err := p.try(func(ctx context.Context, tx model.Tx) error {
		out, err := engine.OpCreate(ctx, tx, p.use, rec, model.Stamp{})
		if err == nil {
			id = out["id"].(string)
		}
		return err
	})
	return id, err
}

func (p *parts) patch(id string, body model.Record) error {
	return p.try(func(ctx context.Context, tx model.Tx) error {
		_, _, err := engine.OpPatch(ctx, tx, p.use, id, body, model.Stamp{}, 0)
		return err
	})
}

func (p *parts) put(id string, body model.Record) error {
	named, err := engine.PrepareReplace(p.use, body)
	if err != nil {
		return err
	}
	return p.try(func(ctx context.Context, tx model.Tx) error {
		_, _, err := engine.OpUpdate(ctx, tx, p.use, id, body, named, model.Stamp{}, 0)
		return err
	})
}

func (p *parts) partOf(id string) any {
	var got any
	p.do(func(tx model.Tx) error {
		rec, _, err := tx.Get("use", id)
		got = rec["part_id"]
		return err
	})
	return got
}

// missAt says err is check A's 400 unknown_reference at /part_id, and answers its field errors.
func missAt(t *testing.T, what string, err error) []engine.FieldError {
	t.Helper()
	inv, ok := errors.AsType[*engine.Invalid](err)
	if !ok || inv.Code != model.CodeUnknownReference || len(inv.Errs) != 1 || inv.Errs[0].Field != "/part_id" {
		t.Errorf("%s: %v, want 400 unknown_reference at /part_id", what, err)
		return nil
	}
	return inv.Errs
}

// Law: RefScope.named_cases. After the actor's get of a linked part is withdrawn: (1) a PATCH of another field commits, as with the grant, and the
// record still names the part; (3) a PATCH whose body sends the same part again is 400 unknown_reference at the field; (4) a body naming the stored
// hidden part and one naming another hidden part get the same 400; (5) a restore of a use deleted after the link is 400, and commits once the
// grant is back; (6) a Hook that moves the kept edge to a part the rows refuse is 400; a create judges every Ref, the Hook's too; a replace that
// leaves the Ref out judges its Default; the delete of the kept part stays 409 referenced (check B).
func TestAWriteJudgesTheReferencesItNamesAndNeverAKeptOne(t *testing.T) {
	t.Parallel()
	p := newParts(t)
	s, o := p.id["s"], p.id["o"]
	u, err := p.create(model.Record{"part_id": s})
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.create(model.Record{"part_id": s})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.patch(u, model.Record{"note": "with the grant"}); err != nil {
		t.Fatalf("the control, a PATCH of another field with the grant: %v", err)
	}
	if err := p.try(func(ctx context.Context, tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, tx, p.use, v, model.Stamp{}, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p.revoked.Store(true)

	if err := p.patch(u, model.Record{"note": "n"}); err != nil { // (1)
		t.Errorf("(1) a PATCH of another field once the get of the kept part is withdrawn: %v, want the answer with the grant", err)
	}
	if got := p.partOf(u); got != s {
		t.Errorf("(1) the use names %v after the PATCH, want the kept part %s", got, s)
	}
	same := missAt(t, "(3) a PATCH that sends the kept hidden part again", p.patch(u, model.Record{"part_id": s}))
	other := missAt(t, "(4) a PATCH that names another hidden part", p.patch(u, model.Record{"part_id": o}))
	if !reflect.DeepEqual(same, other) {
		t.Errorf("(4) the stored hidden part answers %v and another hidden part %v: a guess is told apart", same, other)
	}
	if err := p.patch(u, model.Record{"note": "move:" + o}); err != nil { // (6)
		missAt(t, "(6) a Hook that moves the kept edge to a hidden part", err)
	} else {
		t.Error("(6) a Hook that moves the kept edge to a hidden part committed")
	}
	if _, err := p.create(model.Record{"note": "move:" + p.id["open"]}); err != nil {
		t.Errorf("a create whose Hook names a part the rows show: %v", err)
	}
	if _, err := p.create(model.Record{"note": "move:" + s}); err != nil {
		missAt(t, "a create whose Hook names a hidden part", err)
	} else {
		t.Error("a create whose Hook names a hidden part committed: a create judges every Ref")
	}
	missAt(t, "a replace that leaves the Ref out, whose Default is hidden", p.put(u, model.Record{"note": "put"}))
	restore := func() error {
		return p.try(func(ctx context.Context, tx model.Tx) error {
			_, _, err := engine.OpRestore(ctx, tx, p.use, v, model.Stamp{}, 0)
			return err
		})
	}
	missAt(t, "(5) a restore of a use whose part is hidden", restore())
	err = p.try(func(ctx context.Context, tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, tx, p.part, s, model.Stamp{}, 0)
		return err
	})
	if _, ok := errors.AsType[*engine.Referenced](err); !ok {
		t.Errorf("a delete of the kept part while a live use names it: %v, want 409 referenced", err)
	}
	p.revoked.Store(false)
	if err := restore(); err != nil {
		t.Errorf("(5) the restore once the grant is back: %v", err)
	}
}

// Law: RefScope.one_action_one_scope. A PUT's named set is the client's body before PrepareReplace puts the Defaults in: a PUT that leaves a
// defaulted Ref out asks its token no parts:read for the Default and commits on uses:update alone (the rows still judge the Default: the test
// above refuses a hidden one), while the same Ref named in the body asks parts:read, which the token lacks: 400 unknown_reference.
func TestAReplaceThatLeavesADefaultedReferenceOutAsksTheTokenNothingOfIt(t *testing.T) {
	t.Parallel()
	p := newParts(t)
	u, err := p.create(model.Record{"part_id": p.id["s"]})
	if err != nil {
		t.Fatal(err)
	}
	tok := model.WithActor(t.Context(), model.Actor{ID: "alice", Token: &model.Token{Scopes: []string{"uses:update"}, Check: true}})
	put := func(body model.Record) error {
		named, err := engine.PrepareReplace(p.use, body)
		if err != nil {
			return err
		}
		return p.store.Do(t.Context(), func(tx model.Tx) error {
			_, _, err := engine.OpUpdate(tok, tx, p.use, u, body, named, model.Stamp{}, 0)
			return err
		})
	}
	missAt(t, "a PUT whose body names the Default, no parts:read", put(model.Record{"note": "named", "part_id": dflt}))
	if err := put(model.Record{"note": "left out"}); err != nil {
		t.Errorf("a PUT that leaves the defaulted Ref out, no parts:read: %v, want it committed", err)
	}
	if got := p.partOf(u); got != dflt {
		t.Errorf("the use names %v after the PUT, want its Default %s", got, dflt)
	}
	// a caller that passes no names asks the token of every member of the prepared body, the Default's Ref included: more, never less (a use
	// of s, so the Default changes the Ref)
	u2, err := p.create(model.Record{"part_id": p.id["s"]})
	if err != nil {
		t.Fatal(err)
	}
	body := model.Record{"note": "no names"}
	if _, err := engine.PrepareReplace(p.use, body); err != nil {
		t.Fatal(err)
	}
	missAt(t, "a PUT whose caller passes no names, no parts:read", p.store.Do(t.Context(), func(tx model.Tx) error {
		_, _, err := engine.OpUpdate(tok, tx, p.use, u2, body, nil, model.Stamp{}, 0)
		return err
	}))
}

// Law: RefScope.named_cases. An inner write (a Hook's Writer) has no client body: its own record decides which Refs are kept, so a patch of a
// use whose part the actor no longer gets commits, as the client's own would.
func TestAnInnerWriteKeepsTheReferencesItsOwnRecordKeeps(t *testing.T) {
	t.Parallel()
	p := newParts(t)
	kept, err := p.create(model.Record{"part_id": p.id["s"]})
	if err != nil {
		t.Fatal(err)
	}
	outer, err := p.create(model.Record{"part_id": p.id["open"]})
	if err != nil {
		t.Fatal(err)
	}
	p.revoked.Store(true)
	if err := p.patch(outer, model.Record{"note": "touch:" + kept}); err != nil {
		t.Errorf("a Hook's patch of a use whose kept part is hidden: %v", err)
	}
	p.do(func(tx model.Tx) error {
		rec, _, err := tx.Get("use", kept)
		if rec["note"] != "touched" || rec["part_id"] != p.id["s"] {
			t.Errorf("the inner patch left %v", rec)
		}
		return err
	})
}

// Law: RefScope.resolve_cases. A Hook that resolves a body's text field to a Ref, on a PATCH after the actor's get of the stored part is withdrawn:
// resolved through the actor's get, the stored part's code and another hidden part's code get the same answer. Resolved by a raw read (the
// control) the two differ: the stored one is kept and commits, the other is judged and refused, an oracle on the stored target.
func TestAHookThatResolvesThroughTheActorsGetIsNoOracle(t *testing.T) {
	t.Parallel()
	p := newParts(t)
	u, err := p.create(model.Record{"part_id": p.id["s"]})
	if err != nil {
		t.Fatal(err)
	}
	p.revoked.Store(true)
	p.throughGet.Store(true)
	stored, other := p.patch(u, model.Record{"code": "s"}), p.patch(u, model.Record{"code": "o"})
	if stored == nil || other == nil || stored.Error() != other.Error() || reflect.TypeOf(stored) != reflect.TypeOf(other) {
		t.Errorf("through the actor's get: the stored part's code %v, another hidden part's %v, want one refusal for both", stored, other)
	}
	p.throughGet.Store(false)
	stored, other = p.patch(u, model.Record{"code": "s"}), p.patch(u, model.Record{"code": "o"})
	if stored != nil {
		t.Errorf("the control, a raw read of the stored part's code: %v, want it kept", stored)
	}
	missAt(t, "the control, a raw read of another hidden part's code", other)
}
