// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

func digestResource() []model.Resource {
	return model.Link([]model.Resource{{Name: "key", Plural: "keys", Fields: []model.Field{
		{Name: "name", Type: model.String},
		{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen},
		{Name: "hint", Type: model.String, Hint: "token", Optional: true, MaxLength: 6},
	}}})
}

// Go-must: created_at of a key is the create's own Request.At, and the 24 h window is measured on the At of the activate, never the wall clock.
func TestTheWindowOfAPendingKeyIsMeasuredOnTheRequestClock(t *testing.T) {
	t.Parallel()
	rs := digestResource()
	st := testdb.NewStore(t, rs...)
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	agent := model.WithActor(t.Context(), model.Actor{ID: "bot", Kind: model.KindAgent})
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	var id string
	if err := st.Do(agent, func(tx model.Tx) error {
		rec, err := engine.OpCreate(agent, tx, rs[0], model.Record{"name": "k"}, model.Stamp{At: at, By: "bot", Kind: model.KindAgent})
		if err == nil {
			id, _ = rec["id"].(string)
			if rec["created_at"] != model.TimeText(at) {
				t.Errorf("created_at %v, want the At of the create %v", rec["created_at"], model.TimeText(at))
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	activate := func(ctx_ time.Time) (string, bool, error) {
		h := new(model.Holder)
		var found bool
		err := st.Do(ann, func(tx model.Tx) error {
			var err error
			_, found, err = engine.OpActivate(model.WithHolder(ann, h), tx, rs[0], id, nil, model.Stamp{At: ctx_, By: "ann", Kind: model.KindPerson}, 0)
			return err
		})
		return h.Values()["token"], found, err
	}
	if v, found, err := activate(at.Add(model.DigestTTL)); v != "" || found || err != nil {
		t.Errorf("at the window: value %q found %v err %v, want none, not found", v, found, err)
	}
	v, found, err := activate(at.Add(model.DigestTTL - time.Second))
	if err != nil || !found || !strings.HasPrefix(v, "p_") {
		t.Fatalf("one second before the window: value %q found %v err %v", v, found, err)
	}
	if _, found, err := activate(at.Add(time.Hour)); found || err == nil {
		t.Errorf("a second activate: found %v err %v, want a refusal", found, err)
	}
}

// Go-must: the holder is reset on each attempt: a value left in it by an earlier attempt is gone when the activate starts, and when it
// fails (the second activate of a record) the holder holds nothing.
func TestTheHolderIsEmptyAfterAnActivateThatFailsOrRetries(t *testing.T) {
	t.Parallel()
	rs := digestResource()
	st := testdb.NewStore(t, rs...)
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	agent := model.WithActor(t.Context(), model.Actor{ID: "bot", Kind: model.KindAgent})
	var id string
	if err := st.Do(agent, func(tx model.Tx) error {
		rec, err := engine.OpCreate(agent, tx, rs[0], model.Record{"name": "k"}, model.Stamp{At: at, By: "bot", Kind: model.KindAgent})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h := new(model.Holder)
	h.Set("other", "left-by-an-earlier-attempt") // a key the activate never writes: only its Reset at the start removes it
	activate := func() (found bool, err error) {
		err = st.Do(ann, func(tx model.Tx) (err error) {
			_, found, err = engine.OpActivate(model.WithHolder(ann, h), tx, rs[0], id, nil, model.Stamp{At: at.Add(time.Hour), By: "ann", Kind: model.KindPerson}, 0)
			return err
		})
		return
	}
	if found, err := activate(); err != nil || !found {
		t.Fatalf("activate: found %v err %v", found, err)
	}
	if v := h.Values(); len(v) != 1 || !strings.HasPrefix(v["token"], "p_") {
		t.Fatalf("the holder holds %v, want the value of this attempt only", v)
	}
	if found, err := activate(); found || err == nil { // already active
		t.Fatalf("second activate: found %v err %v, want a refusal", found, err)
	}
	if v := h.Values(); v != nil {
		t.Errorf("a refused activate left %v in the holder", v)
	}

	// a failure AFTER the value was drawn (the store refuses the write): the value of that attempt must not stay in the holder
	var id2 string
	if err := st.Do(agent, func(tx model.Tx) error {
		rec, err := engine.OpCreate(agent, tx, rs[0], model.Record{"name": "k2"}, model.Stamp{At: at, By: "bot", Kind: model.KindAgent})
		id2, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h2 := new(model.Holder)
	err := st.Do(ann, func(tx model.Tx) error {
		_, _, err := engine.OpActivate(model.WithHolder(ann, h2), failingUpdate{tx}, rs[0], id2, nil, model.Stamp{At: at.Add(time.Hour), By: "ann", Kind: model.KindPerson}, 0)
		return err
	})
	if err == nil {
		t.Fatal("the failing store did not fail the activate")
	}
	if v := h2.Values(); v != nil {
		t.Errorf("an activate that failed after drawing its value left %v in the holder", v)
	}
}

// The engine alone makes the digest and the hint: a patch whose Hook sets them commits with them as stored (none, on a pending key).
func TestAPatchKeepsTheDigestAndHintAHookSets(t *testing.T) {
	t.Parallel()
	rs := digestResource()
	rs[0].Hook = func(_ context.Context, req model.Request, rec map[string]any) error {
		if req.Op == model.OpPatch {
			rec["token"], rec["hint"] = model.DigestHex("p_forged"), "p_forg"
		}
		return nil
	}
	st := testdb.NewStore(t, rs...)
	agent := model.WithActor(t.Context(), model.Actor{ID: "bot", Kind: model.KindAgent})
	by := model.Stamp{At: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), By: "bot", Kind: model.KindAgent}
	if err := st.Do(agent, func(tx model.Tx) error {
		rec, err := engine.OpCreate(agent, tx, rs[0], model.Record{"name": "k"}, by)
		if err != nil {
			return err
		}
		_, _, err = engine.OpPatch(agent, tx, rs[0], rec["id"].(string), model.Record{"name": "k2"}, by, 0)
		if err != nil {
			return err
		}
		got, _, err := tx.Get("key", rec["id"].(string))
		if got["name"] != "k2" || got["token"] != nil || got["hint"] != nil {
			t.Errorf("the key after a patch whose Hook set the digest and the hint: %v", got)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// failingUpdate is a Tx whose Update fails: the write of an activate fails after its value was drawn.
type failingUpdate struct{ model.Tx }

func (failingUpdate) Update(string, model.Record) error { return errors.New("the store is down") }

// Go-must 10b: an activate with no holder (a batch, a Writer, a flow) is refused, draws no value and stores nothing.
func TestAnActivateWithNoHolderIsRefusedAndStoresNothing(t *testing.T) {
	t.Parallel()
	rs := digestResource()
	st := testdb.NewStore(t, rs...)
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	agent := model.WithActor(t.Context(), model.Actor{ID: "bot", Kind: model.KindAgent})
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	var id string
	if err := st.Do(agent, func(tx model.Tx) error {
		rec, err := engine.OpCreate(agent, tx, rs[0], model.Record{"name": "k"}, model.Stamp{At: at, By: "bot", Kind: model.KindAgent})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := st.Do(ann, func(tx model.Tx) error {
		_, found, err := engine.OpActivate(ann, tx, rs[0], id, nil, model.Stamp{At: at.Add(time.Hour), By: "ann", Kind: model.KindPerson}, 0)
		if found {
			t.Error("an activate with no holder found the record")
		}
		return err
	})
	if inv, ok := errors.AsType[*engine.Invalid](err); !ok || len(inv.Errs) != 1 || inv.Errs[0].Code != model.CodeGenerated {
		t.Errorf("err %v, want the refusal generated", err)
	}
	_ = st.View(ann, func(tx model.Tx) error {
		if rec, _, _ := tx.Get("key", id); rec["token"] != nil || rec["hint"] != nil || fmt.Sprint(rec["version"]) != "1" {
			t.Errorf("a refused activate left %v", rec)
		}
		return nil
	})
}
