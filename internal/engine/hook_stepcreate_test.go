// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A Hook's QueueCreateStep makes the record in the transaction of its write, after it, as a step of that write: the Hook of the record it makes
// sees the mark (model.IsStep) and the write it is a step of (Outer). The database's clock a Hook reads (model.NowFrom) is the transaction's.
func TestAHooksCreateStepIsMadeAsAStepOfItsWrite(t *testing.T) {
	t.Parallel()
	var stepOf string
	var now time.Time
	thing := model.Resource{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
		var err error
		if now, err = model.NowFrom(ctx); err != nil {
			return err
		}
		return model.QueueCreateStep(ctx, "peer", map[string]any{"n": "made"})
	}
	peer := model.Resource{Name: "peer", Plural: "peers", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	peer.Hook = func(_ context.Context, req model.Request, _ map[string]any) error {
		if model.IsStep(req) {
			stepOf = req.Outer.Resource
		}
		return nil
	}
	rs := model.Link([]model.Resource{thing, peer})
	var peers []model.Record
	err := testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
		if _, err := engine.OpCreate(t.Context(), tx, rs[0], model.Record{}, model.Stamp{}); err != nil {
			return err
		}
		var err error
		peers, err = tx.List("peer", model.Query{SortField: "created_at", SortType: model.Time, Limit: 10})
		return err
	})
	if err != nil || len(peers) != 1 || peers[0]["n"] != "made" || stepOf != "thing" {
		t.Fatalf("the step made %v (%v), as a step of %q", peers, err, stepOf)
	}
	if now.IsZero() || time.Since(now) > time.Minute {
		t.Errorf("the hook's clock %v is not the transaction's", now)
	}
}

// nowlessTx is a transaction that tells no clock.
type nowlessTx struct{ model.Tx }

// faultyClockTx is a transaction whose clock read fails, as a SELECT now() does when the deadline expires or the connection drops.
type faultyClockTx struct{ model.Tx }

var errClockRead = errors.New("timeout: context deadline exceeded")

func (faultyClockTx) Now() (time.Time, error) { return time.Time{}, errClockRead }

// A failed read of the database's clock is the database's error, as a failed Get is: the write fails with it whether the Hook returns it
// or swallows it, never as the Hook's refusal (422 hook_refused).
func TestAFailedClockReadOfAHookIsTheDatabasesError(t *testing.T) {
	t.Parallel()
	for _, swallow := range []bool{false, true} {
		thing := model.Resource{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
		thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
			if _, err := model.NowFrom(ctx); err != nil && !swallow {
				return err
			}
			return nil
		}
		rs := model.Link([]model.Resource{thing})
		var werr error
		_ = testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
			_, werr = engine.OpCreate(t.Context(), faultyClockTx{tx}, rs[0], model.Record{}, model.Stamp{})
			return werr
		})
		if _, refused := errors.AsType[*engine.HookRefusal](werr); !errors.Is(werr, errClockRead) || refused {
			t.Errorf("swallowed %v: the write %v, want the clock's error and no hook refusal", swallow, werr)
		}
	}
}

// The clock of a Hook's Reader is valid only inside the hook call, and only over a transaction that tells one: a context the hook kept, and a
// transaction with no clock, answer an error, never a time and never a panic.
func TestAHooksClockIsItsTransactionsWhileItRuns(t *testing.T) {
	t.Parallel()
	var kept context.Context
	var inside error
	thing := model.Resource{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
		kept = ctx
		_, inside = model.NowFrom(ctx)
		return nil
	}
	rs := model.Link([]model.Resource{thing})
	err := testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
		_, err := engine.OpCreate(t.Context(), nowlessTx{tx}, rs[0], model.Record{}, model.Stamp{})
		return err
	})
	if err != nil || inside == nil {
		t.Errorf("a transaction with no clock: the write %v, the hook's clock %v", err, inside)
	}
	var after error
	err = testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
		_, err := engine.OpCreate(t.Context(), tx, rs[0], model.Record{}, model.Stamp{})
		_, after = model.NowFrom(kept) // the transaction is still open: only the end of the hook call closes the clock
		return err
	})
	if err != nil || inside != nil || after == nil {
		t.Errorf("the write %v, the clock inside %v, after the hook %v", err, inside, after)
	}
}
