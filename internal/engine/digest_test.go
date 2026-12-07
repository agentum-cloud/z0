// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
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
	rs := digestResource()
	st := memstore.New(rs...)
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
			_, found, err = engine.OpActivate(model.WithHolder(ann, h), tx, rs[0], id, model.Stamp{At: ctx_, By: "ann", Kind: model.KindPerson}, 0)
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

// Go-must: a row with no created_at stamp fails closed at activate (nothing is stored, no value is drawn).
func TestAPendingKeyWithNoStampIsNeverActivated(t *testing.T) {
	rs := digestResource()
	st := memstore.New(rs...)
	ann := model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: model.KindPerson})
	seed := model.NewRecord(model.Record{"name": "k"}, model.Stamp{})
	delete(seed, "created_at")
	id := seed["id"].(string)
	if err := st.Do(ann, func(tx model.Tx) error { return tx.Insert("key", seed) }); err != nil {
		t.Fatal(err)
	}
	h := new(model.Holder)
	err := st.Do(ann, func(tx model.Tx) error {
		_, found, err := engine.OpActivate(model.WithHolder(ann, h), tx, rs[0], id, model.Stamp{At: time.Now(), By: "ann", Kind: model.KindPerson}, 0)
		if found {
			t.Error("a row with no stamp was activated")
		}
		return err
	})
	if err != nil || h.Values() != nil {
		t.Errorf("err %v values %v, want a plain not found and no value", err, h.Values())
	}
}
