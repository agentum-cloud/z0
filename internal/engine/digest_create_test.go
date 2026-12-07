// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// createFixture is a Digest resource "key" whose table is the function rule: with status it declares the move activate (pending to active).
type createFixture struct {
	t     *testing.T
	r     model.Resource
	store model.Store
	asked []string // "<op>/<move>" of every question of the rule
}

func newCreateFixture(t *testing.T, status bool, denyActivate bool, hook model.Hook) *createFixture {
	t.Helper()
	fs := []model.Field{
		{Name: "name", Type: model.String},
		{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen},
		{Name: "hint", Type: model.String, Hint: "token", Optional: true, MaxLength: 6},
	}
	var moves []model.Move
	if status {
		fs = append(fs, model.Field{Name: "status", Type: model.String, Enum: []string{"pending", "active"}, Default: "pending", Strict: true})
		moves = []model.Move{{Name: "activate", Field: "status", To: "active", From: []string{"pending"}}}
	}
	f := &createFixture{t: t}
	r := model.Resource{Name: "key", Plural: "keys", Fields: fs, Moves: moves, Hook: hook,
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			f.asked = append(f.asked, string(req.Op)+"/"+req.Move)
			if denyActivate && req.Move == model.ActivateMove {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}
	rs, err := model.EnableOutbox(model.Link([]model.Resource{r}), []model.OutboxHandler{{Name: "h"}})
	if err != nil {
		t.Fatal(err)
	}
	f.r, f.store = rs[0], memstore.New(rs...)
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
	_ = f.store.View(f.t.Context(), func(tx model.Tx) error {
		var err error
		out, err = tx.List("key", model.Query{Limit: 10})
		return err
	})
	return out
}

// events is "<op>/<move>" of every outbox row of handler h, in the order they were made.
func (f *createFixture) events(at time.Time) (out []string) {
	for {
		var m model.Message
		var ok bool
		if err := f.store.Do(f.t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = tx.Claim("r", "h", at.AddDate(10, 0, 0), time.Minute)
			return err
		}); err != nil {
			f.t.Fatal(err)
		}
		if !ok {
			return out
		}
		out = append(out, string(m.Op)+"/"+m.Move)
	}
}

// Go-must: a person's create that would end active is also judged as the move activate (the table is asked it, as a patch, on the record as it
// would be stored); the table that allows both stores an active key and shows one value, with the create's event and the activate's;
// the table that allows the create and denies the activate stores a pending key with no digest, shows no value, and has only the create's event.
func TestAPersonsCreateIsJudgedAsTheActivateToo(t *testing.T) {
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

// Go-must: a Hook that sets the status active and a digest on a create changes nothing: the engine removes the digest, and the status is no
// start for a Strict field, so the create is refused, whether or not the table would allow the activate; nothing is stored.
func TestAHookCannotMakeACreateActive(t *testing.T) {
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
		if !ok || len(inv.Errs) != 1 || inv.Errs[0].Code != model.CodeMoveRefused || value != "" {
			t.Errorf("deny %v: value %q err %v, want the refusal move_refused and no value", deny, value, err)
		}
		if n := len(f.stored()); n != 0 {
			t.Errorf("deny %v: a refused create stored %d rows", deny, n)
		}
	}
}
