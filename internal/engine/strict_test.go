// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// strictApp is a resource whose status is Strict: new, paid, shipped, cancelled, and "hold", a state a record may hold in the store
// that Values no longer lists (a removed state), which the tests put there with the store, as a release that removed it would leave it.
type strictApp struct {
	t     *testing.T
	r     model.Resource
	store model.Store
	hook  func(model.Record) // runs on the record a write ends with, before the rule and the check
}

func newStrict(t *testing.T, mutate func(*model.Resource)) *strictApp {
	t.Helper()
	r := model.Resource{Name: "job", Plural: "jobs", Fields: []model.Field{
		{Name: "status", Type: model.String, Enum: []string{"new", "paid", "shipped", "cancelled"}, Default: "new", Strict: true},
		{Name: "note", Type: model.String, Optional: true},
	}, Actions: []model.Action{
		{Name: "pay", Field: "status", To: "paid", From: []string{"new"}},
		{Name: "ship", Field: "status", To: "shipped", From: []string{"paid"}},
		{Name: "cancel", Field: "status", To: "cancelled", From: []string{"new", "paid"}},
	}}
	if mutate != nil {
		mutate(&r)
	}
	a := &strictApp{t: t, r: model.Link([]model.Resource{r})[0]}
	if a.r.Validate() == nil { // PostgreSQL refuses an invalid declaration at the DDL: the store of one that Validate refuses is not made
		a.store = testdb.NewStore(t, a.r)
	}
	a.r.Hook = func(_ context.Context, _ model.Request, rec map[string]any) error {
		if a.hook != nil {
			a.hook(rec)
		}
		return nil
	}
	return a
}

// seed stores a record as it is, with no check: the way a record from before Strict, or with a removed state, is there.
func (a *strictApp) seed(status string) string {
	a.t.Helper()
	rec := model.NewRecord(model.Record{"status": status}, model.Stamp{})
	if err := a.store.Do(a.t.Context(), func(tx model.Tx) error { return tx.Insert("job", rec) }); err != nil {
		a.t.Fatal(err)
	}
	return rec["id"].(string)
}

func (a *strictApp) status(id string) string {
	a.t.Helper()
	var s string
	err := a.store.View(a.t.Context(), func(tx model.Tx) error {
		rec, _, err := tx.Get("job", id)
		s, _ = rec["status"].(string)
		return err
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return s
}

// refused says the error is the 400 of a action_refused on /status.
func refused(err error) bool {
	inv, ok := errors.AsType[*engine.Invalid](err)
	return ok && len(inv.Errs) == 1 && inv.Errs[0].Field == "/status" && inv.Errs[0].Code == model.CodeActionRefused
}

func (a *strictApp) create(body model.Record) error {
	if err := engine.PrepareCreate(a.r, body, false); err != nil {
		return err
	}
	return a.store.Do(a.t.Context(), func(tx model.Tx) error {
		_, err := engine.OpCreate(a.t.Context(), tx, a.r, body, model.Stamp{})
		return err
	})
}

func (a *strictApp) patch(id string, body model.Record) error {
	return a.store.Do(a.t.Context(), func(tx model.Tx) error {
		_, ok, err := engine.OpPatch(a.t.Context(), tx, a.r, id, body, model.Stamp{}, 0)
		if err == nil && !ok {
			return errors.New("not found")
		}
		return err
	})
}

func (a *strictApp) put(id string, body model.Record) error {
	named, err := engine.PrepareReplace(a.r, body)
	if err != nil {
		return err
	}
	return a.store.Do(a.t.Context(), func(tx model.Tx) error {
		_, _, err := engine.OpUpdate(a.t.Context(), tx, a.r, id, body, named, model.Stamp{}, 0)
		return err
	})
}

func TestAStrictFieldIsDeclaredWithADefaultAndAMove(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*model.Resource){
		"no default":                  func(r *model.Resource) { r.Fields[0].Default = nil },
		"no move":                     func(r *model.Resource) { r.Actions = nil },
		"optional":                    func(r *model.Resource) { r.Fields[0].Optional = true },
		"immutable":                   func(r *model.Resource) { r.Fields[0].Immutable = true },
		"no action sets or inputs it": func(r *model.Resource) { r.Fields[1].Strict = true },
	} {
		r := newStrict(t, mutate).r
		if r.Validate() == nil {
			t.Errorf("%s: the Strict field was accepted", name)
		}
	}
	if err := newStrict(t, nil).r.Validate(); err != nil {
		t.Errorf("the good declaration: %v", err)
	}
}

func TestAStrictRecordStartsAtTheDefault(t *testing.T) {
	t.Parallel()
	a := newStrict(t, nil)
	if err := a.create(model.Record{"status": "paid"}); !refused(err) {
		t.Errorf("a create at paid: %v, want action_refused", err)
	}
	if err := a.create(model.Record{}); err != nil { // the Default is given
		t.Errorf("a create at the Default: %v", err)
	}
}

func TestAStrictFieldChangesOnlyByAnEdge(t *testing.T) {
	t.Parallel()
	a := newStrict(t, nil)
	id := a.seed("new")
	if err := a.patch(id, model.Record{"status": "shipped"}); !refused(err) {
		t.Errorf("new to shipped: %v, want action_refused", err)
	}
	if err := a.patch(id, model.Record{"status": "paid", "note": "x"}); err != nil {
		t.Errorf("new to paid: %v", err)
	}
	if err := a.patch(id, model.Record{"status": "new"}); !refused(err) { // back to the Default is no edge of a live state
		t.Errorf("paid to new: %v, want action_refused", err)
	}
	if err := a.patch(id, model.Record{"note": "y"}); err != nil || a.status(id) != "paid" {
		t.Errorf("a patch that leaves the status alone: %v, %s", err, a.status(id))
	}
	// a PUT that leaves the field out sets the Default: no step from paid
	if err := a.put(id, model.Record{"note": "z"}); !refused(err) || a.status(id) != "paid" {
		t.Errorf("a PUT without status on a paid record: %v, %s, want action_refused", err, a.status(id))
	}
	if err := a.put(id, model.Record{"status": "paid", "note": "z"}); err != nil {
		t.Errorf("a PUT that keeps the status: %v", err)
	}
	if err := a.put(id, model.Record{"status": "shipped"}); err != nil {
		t.Errorf("a PUT that is the edge: %v", err)
	}
	// a PUT without the field is fine on a record still at the Default
	fresh := a.seed("new")
	if err := a.put(fresh, model.Record{"note": "z"}); err != nil {
		t.Errorf("a PUT without status at the Default: %v", err)
	}
}

func TestAHookThatMovesAStrictFieldIsHeldToTheEdges(t *testing.T) {
	t.Parallel()
	a := newStrict(t, nil)
	id := a.seed("new")
	a.hook = func(rec model.Record) { rec["status"] = "shipped" }
	if err := a.patch(id, model.Record{"note": "x"}); !refused(err) {
		t.Errorf("a hook that ships a new job: %v, want action_refused", err)
	}
	if err := a.create(model.Record{}); !refused(err) {
		t.Errorf("a hook that creates a shipped job: %v, want action_refused", err)
	}
}

func TestARemovedStateMayGoBackToTheDefaultAndNowhereElse(t *testing.T) {
	t.Parallel()
	a := newStrict(t, nil)
	id := a.seed("hold")
	if err := a.patch(id, model.Record{"status": "paid"}); !refused(err) {
		t.Errorf("hold to paid: %v, want action_refused", err)
	}
	if err := a.patch(id, model.Record{"note": "x"}); err == nil { // the stored value is no state of the Enum any more: the record is stuck
		t.Errorf("a patch of a record in a removed state that leaves the state alone was accepted")
	}
	if err := a.patch(id, model.Record{"status": "new"}); err != nil || a.status(id) != "new" {
		t.Errorf("hold back to the Default: %v, %s", err, a.status(id))
	}
}

func TestADeleteAndARestoreKeepAStrictValue(t *testing.T) {
	t.Parallel()
	a := newStrict(t, nil)
	id := a.seed("hold")
	if err := a.store.Do(t.Context(), func(tx model.Tx) error {
		if _, ok, err := engine.OpDelete(t.Context(), tx, a.r, id, model.Stamp{}, 0); err != nil || !ok {
			t.Errorf("delete: %v %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Do(t.Context(), func(tx model.Tx) error {
		if _, ok, err := engine.OpRestore(t.Context(), tx, a.r, id, model.Stamp{}, 0); err != nil || !ok {
			t.Errorf("restore: %v %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := a.status(id); got != "hold" {
		t.Errorf("the status after a delete and a restore: %q, want hold", got)
	}
}

func TestAMoveAnyIsALegalStepOfAStrictField(t *testing.T) {
	t.Parallel()
	a := newStrict(t, func(r *model.Resource) {
		r.Actions = append(r.Actions, model.Action{Name: "reopen", Field: "status", Any: true})
	})
	id := a.seed("shipped")
	if err := a.patch(id, model.Record{"status": "new"}); err != nil {
		t.Errorf("a MoveAny step: %v", err)
	}
}

// Two writes of one paid record that carry no version: one ships it, one cancels it. The store serializes them, and the second is
// judged on the state the first left (a retry reruns it): it is refused with action_refused, never a second move.
func TestTwoRacingStrictWritesWithoutAVersionHaveOneWinner(t *testing.T) {
	t.Parallel()
	for range 20 {
		a := newStrict(t, nil)
		id := a.seed("paid")
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, to := range []string{"shipped", "cancelled"} {
			wg.Add(1)
			go func() { defer wg.Done(); errs[i] = a.patch(id, model.Record{"status": to}) }()
		}
		wg.Wait()
		if (errs[0] != nil || !refused(errs[1])) && (errs[1] != nil || !refused(errs[0])) {
			t.Fatalf("two racing writes answered %v and %v", errs[0], errs[1])
		}
	}
}
