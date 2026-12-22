// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestTheEndOfADelay (FlowMoves2 `paused_sends_nothing`): the end of a delay is refused before its time (not_due) and while its run, as the transaction
// reads it, is not running (run_not_running): a driver that read the run running before a pause committed ends nothing. The answer of a call is no delay: it
// is recorded whatever the run's state. The root's TestResumeDueDelay meets the same race through the driver.
func TestTheEndOfADelay(t *testing.T) {
	t.Parallel()
	def := map[string]any{"steps": []any{map[string]any{"stepId": "d", "delay": "1s"}, map[string]any{"stepId": "c", "operationId": "create_x"}}}
	for _, c := range []struct {
		name, status, node string
		after              time.Duration // from the row's create to the write
		code               string
	}{
		{"a running run, the delay over", RunRunning, "d", 2 * time.Second, ""},
		{"a paused run, the delay over", RunPaused, "d", 2 * time.Second, "run_not_running"},
		{"a run that compensates, the delay over", RunCompensating, "d", 2 * time.Second, "run_not_running"},
		{"a running run, the delay not over", RunRunning, "d", 500 * time.Millisecond, "not_due"},
		{"a paused run, the answer of a call", RunPaused, "c", 0, ""},
	} {
		rd := &txReader{recs: map[string]map[string]any{"r": {"status": c.status, "flow_version_id": "v"}, "v": {"definition": def}}, now: t0}
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd})
		req := model.Request{Op: model.OpPatch, At: t0.Add(c.after), Old: map[string]any{"flow_run_id": "r", "node": c.node, "created_at": t0}}
		if err := delayOver(ctx, req); codeOf(err) != c.code || c.code == "" && err != nil {
			t.Errorf("%s: %v, want %q", c.name, err, c.code)
		}
	}
}
