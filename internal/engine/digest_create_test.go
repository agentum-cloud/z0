// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// createFixture is a Digest resource "key" whose table is the function rule: with status it declares the move activate (pending to active).
type createFixture struct {
	t     *testing.T
	r     model.Resource
	store model.Store
	asked []string     // "<op>/<move>" of every question of the rule
	scope []model.Cond // the conditions the rule puts on the move activate

	noteHook model.Hook // the Hook of the resource "note", when set
}

func newCreateFixture(t *testing.T, status bool, denyActivate bool, hook model.Hook) *createFixture {
	t.Helper()
	fs := []model.Field{
		{Name: "name", Type: model.String},
		{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen},
		{Name: "hint", Type: model.String, Hint: "token", Optional: true, MaxLength: 6},
	}
	var moves []model.Action
	if status {
		fs = append(fs, model.Field{Name: "status", Type: model.String, Enum: []string{"pending", "active"}, Default: "pending", Strict: true},
			model.Field{Name: "label", Type: model.String, Optional: true}) // the Input of the activate
		moves = []model.Action{{Name: "activate", Field: "status", To: "active", From: []string{"pending"}, Input: []string{"label"}}}
	}
	f := &createFixture{t: t}
	r := model.Resource{Name: "key", Plural: "keys", Fields: fs, Actions: moves, Hook: hook, Only: map[string]string{model.ActionActivate: model.CoreOwner}, // as the assembly gives every Digest resource
		Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
			f.asked = append(f.asked, string(req.Op)+"/"+req.Action)
			if denyActivate && req.Action == model.ActionActivate {
				return model.Deny(), nil
			}
			if req.Action == model.ActionActivate {
				return model.Allow(f.scope...), nil
			}
			return model.Allow(), nil
		}}
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}},
		Hook: func(ctx context.Context, req model.Request, rec map[string]any) error {
			if f.noteHook != nil {
				return f.noteHook(ctx, req, rec)
			}
			return nil
		},
		Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }}
	rs, err := model.EnableOutbox(model.Link([]model.Resource{r, note}), []model.OutboxHandler{{Name: "h"}})
	if err != nil {
		t.Fatal(err)
	}
	f.r, f.store = rs[0], testdb.NewStore(t, rs...)
	testdb.Runs(t, f.store, "h")
	return f
}

// create is a person's create of a key at; it says the answer, the value the holder holds and the error.
func (f *createFixture) create(at time.Time) (rec model.Record, value string, err error) {
	ann := model.WithActor(f.t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	h := new(model.Holder)
	err = f.store.Do(ann, func(tx model.Tx) (err error) {
		body := model.Record{"name": "k"}
		if _, ok := f.r.Field("status"); ok {
			body["status"] = "pending" // the Default, which the REST layer's Prepare puts in
		}
		rec, err = engine.OpCreate(model.WithHolder(ann, h), tx, f.r, body, model.Stamp{At: at, By: "ann", Kind: model.KindPerson})
		return err
	})
	return rec, h.Values()["token"], err
}

func (f *createFixture) stored() []model.Record {
	var out []model.Record
	if err := f.store.View(f.t.Context(), func(tx model.Tx) error {
		var err error
		out, err = tx.List("key", model.Query{SortField: "created_at", SortType: model.Time, Limit: 10})
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// events is "<op>/<move>" of every outbox row of handler h, sorted: PostgreSQL claims rows of one due instant in no set order.
func (f *createFixture) events(at time.Time) (out []string) {
	defer func() { slices.Sort(out) }()
	for {
		var m model.Message
		var ok bool
		if err := f.store.Do(f.t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = testdb.Claim(tx, "r", "h", at.AddDate(10, 0, 0), time.Minute)
			return err
		}); err != nil {
			f.t.Fatal(err)
		}
		if !ok {
			return out
		}
		out = append(out, string(m.Op)+"/"+m.Action)
	}
}

// A person's create that would end active is also judged as the move activate (the table is asked it, as a patch, on the record as it
// would be stored); the table that allows both stores an active key and shows one value, with the create's event and the activate's;
// the table that allows the create and denies the activate stores a pending key with no digest, shows no value, and has only the create's event.
func TestAPersonsCreateIsJudgedAsTheActivateToo(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	for name, status := range map[string]bool{"a declared move": true, "no declared move": false} {
		t.Run(name, func(t *testing.T) {
			f := newCreateFixture(t, status, false, nil)
			rec, value, err := f.create(at)
			if err != nil || !strings.HasPrefix(value, "p_") {
				t.Fatalf("both allowed: value %q err %v", value, err)
			}
			if _, shown := rec["token"]; shown {
				t.Errorf("the answer holds the digest field: %v", rec)
			}
			row := f.stored()[0]
			if row["token"] != model.DigestHex(value) || row["hint"] != value[:6] || (status && row["status"] != "active") {
				t.Errorf("stored %v, want the digest and hint of the value (and status active when declared)", row)
			}
			if want := []string{"create/", "patch/activate"}; !slices.Equal(f.asked, want) {
				t.Errorf("the rule was asked %v, want %v", f.asked, want)
			}
			if got, want := f.events(at), []string{"create/", "patch/activate"}; !slices.Equal(got, want) {
				t.Errorf("outbox rows %v, want the create's and the activate's %v", got, want)
			}
		})
		t.Run(name+", the table denies the activate", func(t *testing.T) {
			f := newCreateFixture(t, status, true, nil)
			rec, value, err := f.create(at)
			if err != nil || value != "" {
				t.Fatalf("create allowed, activate denied: value %q err %v, want a created key and no value", value, err)
			}
			if rec["id"] == nil {
				t.Errorf("no record answered: %v", rec)
			}
			row := f.stored()[0]
			if row["token"] != nil || row["hint"] != nil || (status && row["status"] != "pending") {
				t.Errorf("stored %v, want a pending key with no digest and no hint", row)
			}
			if got, want := f.events(at), []string{"create/"}; !slices.Equal(got, want) {
				t.Errorf("outbox rows %v, want the create's alone %v", got, want)
			}
		})
	}
}

// A Hook that sets the status active and a digest on a create changes nothing: the engine removes the digest, and the status is no
// start for a Strict field, so the create is refused, whether or not the table would allow the activate; nothing is stored.
func TestAHookCannotMakeACreateActive(t *testing.T) {
	t.Parallel()
	forge := func(_ context.Context, req model.Request, rec map[string]any) error {
		if req.Op == model.OpCreate {
			rec["status"], rec["token"], rec["hint"] = "active", model.DigestHex("p_known"), "p_know"
		}
		return nil
	}
	for _, deny := range []bool{false, true} {
		f := newCreateFixture(t, true, deny, forge)
		_, value, err := f.create(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))
		inv, ok := errors.AsType[*engine.Invalid](err)
		if !ok || len(inv.Errs) != 1 || inv.Errs[0].Code != model.CodeActionRefused || value != "" {
			t.Errorf("deny %v: value %q err %v, want the refusal action_refused and no value", deny, value, err)
		}
		if n := len(f.stored()); n != 0 {
			t.Errorf("deny %v: a refused create stored %d rows", deny, n)
		}
	}
}

// The Hook of a Digest resource is asked the activate a person's create is (Move activate, Old the pending record without the
// digest), as OpActivate asks it: a Hook that refuses it leaves the create pending with no value and the create's row alone, as a table
// that denies the activate does; a Hook that allows it (and completes the record) gives the active key, one value and both rows.
func TestAHookIsAskedTheActivateOfAPersonsCreate(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	for name, status := range map[string]bool{"a declared move": true, "no declared move": false} {
		for _, refuse := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				var seen []string
				hook := func(_ context.Context, req model.Request, rec map[string]any) error {
					seen = append(seen, string(req.Op)+"/"+req.Action)
					if req.Action != model.ActionActivate {
						return nil
					}
					if _, has := req.Old["token"]; has || req.Old["id"] != rec["id"] || (status && req.Old["status"] != "pending") {
						t.Errorf("the Hook of the activate got Old %v, want the pending record of the key, with no digest", req.Old)
					}
					if refuse {
						return errors.New("a disabled owner's key is not activated")
					}
					rec["name"] = "stamped"
					return nil
				}
				f := newCreateFixture(t, status, false, hook)
				_, value, err := f.create(at)
				if err != nil || (value == "") != refuse {
					t.Fatalf("refuse %v: value %q err %v", refuse, value, err)
				}
				if want := []string{"create/", "patch/activate"}; !slices.Equal(seen, want) {
					t.Errorf("the Hook was asked %v, want %v", seen, want)
				}
				row, events := f.stored()[0], []string{"create/", "patch/activate"}
				if refuse {
					events = events[:1]
					if row["token"] != nil || row["hint"] != nil || row["name"] != "k" || (status && row["status"] != "pending") {
						t.Errorf("a Hook that refuses the activate: stored %v, want the pending key", row)
					}
				} else if row["token"] != model.DigestHex(value) || row["name"] != "stamped" || (status && row["status"] != "active") {
					t.Errorf("a Hook that allows the activate: stored %v, want the active key it completed", row)
				}
				if got := f.events(at); !slices.Equal(got, events) {
					t.Errorf("outbox rows %v, want %v", got, events)
				}
			})
		}
	}
}

// The writes the Hook asked for while it was asked the activate of a create are done only when the activate is made: a Hook
// that refuses it, or a table that denies it after the Hook, leaves none of them.
func TestTheWritesOfARefusedActivateAreDropped(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		refuse, deny bool
		notes        int
	}{"the Hook refuses": {refuse: true}, "the table denies": {deny: true}, "both allow": {notes: 1}} {
		t.Run(name, func(t *testing.T) {
			hook := func(ctx context.Context, req model.Request, _ map[string]any) error {
				if req.Action != model.ActionActivate {
					return nil
				}
				if _, err := model.WriterFrom(ctx).Create("note", map[string]any{"n": "a"}); err != nil {
					return err
				}
				if c.refuse {
					return errors.New("no")
				}
				return nil
			}
			f := newCreateFixture(t, true, c.deny, hook)
			if _, _, err := f.create(at); err != nil {
				t.Fatal(err)
			}
			_ = f.store.View(t.Context(), func(tx model.Tx) error {
				if got, _ := tx.List("note", model.Query{SortField: "created_at", SortType: model.Time, Limit: 10}); len(got) != c.notes {
					t.Errorf("%d notes stored, want %d", len(got), c.notes)
				}
				return nil
			})
		})
	}
}

// The writes of a refused activate no more count as written: a later write of the same chain (here the Hook of a note the create
// asked for) may write the record the dropped write was to write, and it is stored.
func TestTheRecordOfADroppedWriteMayBeWrittenLater(t *testing.T) {
	t.Parallel()
	dup := model.NewID()
	hook := func(ctx context.Context, req model.Request, _ map[string]any) error {
		w := model.WriterFrom(ctx)
		switch {
		case req.Action == model.ActionActivate:
			if _, err := w.Create("note", map[string]any{"id": dup, "n": "dropped"}); err != nil {
				return err
			}
			return errors.New("no")
		case req.Op == model.OpCreate:
			_, err := w.Create("note", map[string]any{"n": "trigger"})
			return err
		}
		return nil
	}
	f := newCreateFixture(t, true, false, hook)
	f.noteHook = func(ctx context.Context, _ model.Request, rec map[string]any) error {
		if rec["n"] != "trigger" {
			return nil
		}
		_, err := model.WriterFrom(ctx).Create("note", map[string]any{"id": dup, "n": "later"})
		return err
	}
	if _, value, err := f.create(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil || value != "" {
		t.Fatalf("value %q err %v, want a pending key", value, err)
	}
	var got []string
	_ = f.store.View(t.Context(), func(tx model.Tx) error {
		rows, _ := tx.List("note", model.Query{SortField: "created_at", SortType: model.Time, Limit: 10})
		for _, r := range rows {
			got = append(got, r["n"].(string))
		}
		return nil
	})
	slices.Sort(got)
	if want := []string{"later", "trigger"}; !slices.Equal(got, want) {
		t.Errorf("notes %v, want %v", got, want)
	}
}

// A rule whose scope for the activate admits the record as it would be stored but not the pending one (status = active) does not
// activate the create: a pending key, no value, the create's row alone.
func TestAScopeThatLeavesOutThePendingRecordLeavesTheKeyPending(t *testing.T) {
	t.Parallel()
	f := newCreateFixture(t, true, false, nil)
	f.scope = []model.Cond{model.CondEq("status", "active")}
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	_, value, err := f.create(at)
	if err != nil || value != "" {
		t.Fatalf("value %q err %v, want a created key and no value", value, err)
	}
	if row := f.stored()[0]; row["token"] != nil || row["status"] != "pending" {
		t.Errorf("stored %v, want a pending key with no digest", row)
	}
	if got, want := f.events(at), []string{"create/"}; !slices.Equal(got, want) {
		t.Errorf("outbox rows %v, want the create's alone", got)
	}
}

// pending is an agent's create of a key: stored pending, with no digest. It says the id.
func (f *createFixture) pending(at time.Time) string {
	bot := model.WithActor(f.t.Context(), model.Actor{ID: "bot", Kind: model.KindAgent})
	var id string
	if err := f.store.Do(bot, func(tx model.Tx) error {
		rec, err := engine.OpCreate(bot, tx, f.r, model.Record{"name": "p", "status": "pending"}, model.Stamp{At: at, By: "bot", Kind: model.KindAgent})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// Lean L5 OnlyEffect: the Input of the activate of a Digest resource is core's to write. A create that
// sets it and a PATCH that changes it are refused (immutable) as to any handler that is not core; the activate's route writes it, and the
// key is made.
func TestTheInputOfTheActivateIsCoresToWrite(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	by := model.Stamp{At: at, By: "ann", Kind: model.KindPerson}
	immutable := func(what string, err error) {
		t.Helper()
		if inv, ok := errors.AsType[*engine.Invalid](err); !ok || len(inv.Errs) != 1 || inv.Errs[0].Code != model.CodeImmutable || inv.Errs[0].Field != "/label" {
			t.Errorf("%s: %v, want the refusal immutable at /label", what, err)
		}
	}
	f := newCreateFixture(t, true, false, nil)
	immutable("a create naming the Input", f.store.Do(ann, func(tx model.Tx) error {
		_, err := engine.OpCreate(model.WithHolder(ann, new(model.Holder)), tx, f.r, model.Record{"name": "c", "status": "pending", "label": "x"}, by)
		return err
	}))
	k := f.pending(at)
	immutable("a PATCH of the Input", f.store.Do(ann, func(tx model.Tx) error {
		_, _, err := engine.OpPatch(ann, tx, f.r, k, model.Record{"label": "x"}, by, 0)
		return err
	}))
	h := new(model.Holder)
	if err := f.store.Do(ann, func(tx model.Tx) error {
		_, _, err := engine.OpActivate(model.WithHolder(ann, h), tx, f.r, k, model.Record{"label": "L"}, by, 0)
		return err
	}); err != nil || !strings.HasPrefix(h.Values()["token"], "p_") {
		t.Fatalf("the activate with its Input: %v, want it made", err)
	}
	for _, row := range f.stored() {
		if row["id"] == k && (row["label"] != "L" || row["status"] != "active") {
			t.Errorf("stored %v, want the key active with the label L", row)
		}
	}
}

// Lean L5 activate_is_only, hook_write_not_routed, other_record_not_routed: the activate of a Digest resource is core's
// Only entry. A person's PATCH, OpAction (Tx.Action) of it, and a Hook's Writer patch of another pending key to active, within OpActivate or
// within a create judged as the activate, are refused; nothing of them is stored. OpActivate itself commits.
func TestOnlyCoresRouteMakesTheActivate(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	by := model.Stamp{At: at, By: "ann", Kind: model.KindPerson}
	var other string
	forge := func(ctx context.Context, req model.Request, rec map[string]any) error {
		if req.Action == model.ActionActivate && other != "" {
			return model.WriterFrom(ctx).Patch("key", other, map[string]any{"status": "active"})
		}
		if req.Op == model.OpPatch && rec["name"] == "hooked" { // a PATCH of the name whose Hook activates that very key
			rec["status"] = "active"
		}
		return nil
	}
	refused := func(err error) bool { _, ok := errors.AsType[*model.Refusal](err); return ok }
	f := newCreateFixture(t, true, false, forge)
	k1 := f.pending(at)
	m, _ := f.r.ActionByName(model.ActionActivate)
	for name, write := range map[string]func(tx model.Tx) error{
		"a PATCH": func(tx model.Tx) error {
			_, _, err := engine.OpPatch(ann, tx, f.r, k1, model.Record{"status": "active"}, by, 0)
			return err
		},
		"an OpAction": func(tx model.Tx) error { _, _, err := engine.OpAction(ann, tx, f.r, m, k1, nil, by, 0); return err },
		"a PATCH of the name whose Hook": func(tx model.Tx) error {
			_, _, err := engine.OpPatch(ann, tx, f.r, k1, model.Record{"name": "hooked"}, by, 0)
			return err
		},
	} {
		if err := f.store.Do(ann, write); !refused(err) {
			t.Errorf("%s of activate: %v, want a refusal of Only", name, err)
		}
	}
	other = f.pending(at)
	k2 := f.pending(at)
	h := new(model.Holder)
	err := f.store.Do(ann, func(tx model.Tx) error {
		_, _, err := engine.OpActivate(model.WithHolder(ann, h), tx, f.r, k2, nil, by, 0)
		return err
	})
	if err == nil || h.Values()["token"] != "" {
		t.Errorf("an activate whose Hook activates another key: %v, value %q, want refused whole", err, h.Values()["token"])
	}
	if _, _, err := f.create(at); err == nil {
		t.Error("a create judged as the activate whose Hook activates another key: committed, want refused")
	}
	for _, row := range f.stored() {
		if row["status"] != "pending" || row["token"] != nil {
			t.Errorf("stored %v, want every key pending with no digest", row)
		}
	}
	other = ""
	if err := f.store.Do(ann, func(tx model.Tx) error {
		_, _, err := engine.OpActivate(model.WithHolder(ann, h), tx, f.r, k1, nil, by, 0)
		return err
	}); err != nil || !strings.HasPrefix(h.Values()["token"], "p_") {
		t.Errorf("a person's activate: %v, want it made", err)
	}
}

// A Hook's z0.StepUp on the activate of a person's create is held until the table allows the activate, and is then the answer, as a patch's
// (rg3a-9): the create fails with the step-up, nothing is stored, no value is shown. A table that denies the activate still leaves a pending key.
func TestAHookStepUpOnAPersonsCreateIsTheAnswerWhereTheTableAllows(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	step := func(_ context.Context, req model.Request, _ map[string]any) error {
		if req.Action == model.ActionActivate {
			return &model.StepUpError{MaxAge: 600}
		}
		return nil
	}
	t.Run("the table allows the activate", func(t *testing.T) {
		f := newCreateFixture(t, true, false, step)
		_, value, err := f.create(at)
		ref, refused := errors.AsType[*model.Refusal](err)
		if !refused || ref.Why == nil || !ref.Why.StepUp || ref.Why.MaxAge != 600 || value != "" {
			t.Fatalf("value %q, error %v, want the step-up with max_age 600 and no value", value, err)
		}
		if rows := f.stored(); len(rows) != 0 {
			t.Errorf("stored %v, want nothing", rows)
		}
	})
	t.Run("the table denies the activate", func(t *testing.T) {
		f := newCreateFixture(t, true, true, step)
		if _, value, err := f.create(at); err != nil || value != "" {
			t.Fatalf("value %q, error %v, want a pending key", value, err)
		}
		if rows := f.stored(); len(rows) != 1 || rows[0]["status"] != "pending" {
			t.Errorf("stored %v, want one pending key", rows)
		}
	})
}

// saidTx keeps what the last announcement of a write said of its fields.
type saidTx struct {
	model.Tx
	said *model.Noted
}

func (s saidTx) Announce(resource, id string, op model.Op, action string, n model.Noted) {
	*s.said = n
	s.Tx.Announce(resource, id, op, action, n)
}

// A person who may activate a key and not read it leaves, in the trail, the state the action sets and the Input they sent; what the Hook made of another field
// and the digest are names alone.
// Law: MaskWrite.keeps_what_was_asked
func TestABlindActivateGivesItsStateAndItsInput(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	f := newCreateFixture(t, true, false, func(_ context.Context, req model.Request, rec map[string]any) error {
		if req.Action == model.ActionActivate {
			rec["name"] = "hooked"
		}
		return nil
	})
	id := f.pending(at)
	allow := f.r.Judge
	f.r.Judge = func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
		d, err := allow(ctx, rd, req)
		d.Mask = map[string]model.Cond{"name": model.CondAny(), "status": model.CondAny(), "label": model.CondAny()} // shown on no record
		return d, err
	}
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	var said model.Noted
	if err := f.store.Do(ann, func(tx model.Tx) error {
		_, ok, err := engine.OpActivate(model.WithHolder(ann, new(model.Holder)), saidTx{tx, &said}, f.r, id, model.Record{"label": "mine"}, model.Stamp{At: at, By: "ann", Kind: model.KindPerson}, 0)
		if err == nil && !ok {
			err = errors.New("the key is not found")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := model.Noted{Hidden: []string{"label", "name", "status", "token"}, Secrets: []string{"token"}, KeepNew: []string{"label", "status"}}
	if !reflect.DeepEqual(said, want) {
		t.Errorf("the announcement says %+v, want %+v", said, want)
	}
}
