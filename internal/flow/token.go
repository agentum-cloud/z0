// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// ErrRunNotRunning is the refusal of a write of a run's call whose run may not make it now: the run is gone, or its status does not take that
// call (docs/flow.md, "The run's token"). The API answers 422 hook_refused with the fault run_not_running, and the answer is never kept under the
// Idempotency-Key.
var ErrRunNotRunning = errors.New("z0: the run of this token is not running")

type txGuardKey struct{}

// TxGuard is a check a request's write runs inside its own transaction, after the answer kept under its Idempotency-Key is looked for (a replay is
// never checked) and before the write: an error refuses the write and rolls the transaction back, so nothing is kept.
type TxGuard = func(tx model.Tx) error

// WithTxGuard is ctx with the guard of the writes of the request. Only the flow driver sets it, on the context of a run's call it sends through
// the api of its handler.
func WithTxGuard(ctx context.Context, g TxGuard) context.Context {
	return context.WithValue(ctx, txGuardKey{}, g)
}

// TxGuardFrom is the guard of the writes of ctx, nil when it has none.
func TxGuardFrom(ctx context.Context) TxGuard {
	g, _ := ctx.Value(txGuardKey{}).(TxGuard)
	return g
}

// TokenGuard is the check of a run's call, made by the write of the operation it calls, in that write's own transaction (docs/flow.md,
// "The run's token"). It reads the row of the run FOR SHARE, so a stop that commits meanwhile waits for the write, or makes the database abort one
// of the two and the retry sees the stop; the call takes effect only while its run is in a status that takes that kind of key. The refusal is
// ErrRunNotRunning, which the write turns into an answer that is never kept under its Idempotency-Key. A run that is not there refuses too.
//
// The call is also fenced by its try (FlowSettle): row is the step row whose call it is (the try its key names), and the write takes
// effect only while that row is of this run and node and still active (sent, with no answer). A request of an older try still in flight after a
// "not landed" and a retry, or after its row was answered or made unknown, is refused by z0's own api whatever the clocks: its row is no longer
// active, and the new try has a row of its own. An active row is always its node's latest try (a new try's row is made only over a failed one), and
// a step row is never deleted.
// Law: FlowTry.inv_answer
func TokenGuard(run, key, node, row string) TxGuard {
	return func(tx model.Tx) error {
		r, found, err := tx.GetForShare(model.ResFlowRun, run)
		switch {
		case err != nil:
			return err
		case !found || !model.IsLive(r):
			return ErrRunNotRunning
		}
		if !takes(r, key, node) {
			return ErrRunNotRunning
		}
		s, found, err := tx.Get(model.ResFlowStep, row)
		switch {
		case err != nil:
			return err
		case !found || versionlife.Str(s, "flow_run_id") != run || versionlife.Str(s, "status") != StepActive:
			return ErrRunNotRunning
		}
		want := node
		if key == KeyKindUndo {
			want = UndoPrefix + node
		}
		if versionlife.Str(s, "node") != want {
			return ErrRunNotRunning
		}
		return nil
	}
}

// takes says the run r is in a status that takes a call under a key of this kind for the node. A forward call is taken while the run runs and,
// for the one step that may have been sent and not answered, while it compensates and has no plan yet (it is sent again under its own key
// before the plan is made, so that no effect is left out of it). An undo call is taken only while the run compensates, for a step of its plan.
func takes(r map[string]any, key, node string) bool {
	status, planned := versionlife.Str(r, "status"), r["planned"] == true
	switch key {
	case KeyKindForward:
		return status == RunRunning || status == RunCompensating && !planned
	case KeyKindUndo:
		return status == RunCompensating && planned && slices.Contains(PlanOf(r), node)
	}
	return false
}
