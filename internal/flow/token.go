// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// TokenGuard is the check of a run's token, made by the write of the operation the token calls, in that write's own transaction (docs/flow.md,
// "The run's token"). It reads the row of the run FOR SHARE, so a stop that commits meanwhile waits for the write, or makes the database abort one
// of the two and the retry sees the stop; the call takes effect only while its run is in a status that takes that kind of key. The refusal is
// model.ErrRunNotRunning, which the write turns into an answer that is never kept under its Idempotency-Key. A run that is not there refuses too.
// Law: FlowTry.inv_answer
func TokenGuard(run, key, node string) model.TxGuard {
	return func(tx model.Tx) error {
		r, found, err := tx.GetForShare(ResRun, run)
		switch {
		case err != nil:
			return err
		case !found || !model.IsLive(r):
			return model.ErrRunNotRunning
		}
		if !takes(r, key, node) {
			return model.ErrRunNotRunning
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
	case KeyForward:
		return status == RunRunning || status == RunCompensating && !planned
	case KeyUndo:
		return status == RunCompensating && planned && slices.Contains(PlanOf(r), node)
	}
	return false
}
