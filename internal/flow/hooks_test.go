// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestEngineKeepsUndoingAsItIs: the mark of a compensation is written by the compensate move alone, in the client's branch of the Hook; the engine's own
// writes never change it, in either direction.
func TestEngineKeepsUndoingAsItIs(t *testing.T) {
	for _, c := range []struct{ was, now bool }{{true, false}, {false, true}} {
		req := model.Request{Old: map[string]any{"status": RunRunning, "undoing": c.was}}
		rec := map[string]any{"status": RunRunning, "undoing": c.now}
		var fault model.FieldError
		if err := engineMove(context.Background(), req, rec); !errors.As(err, &fault) || fault.Code != "server_field" {
			t.Errorf("the engine changed the mark from %v to %v: %v", c.was, c.now, err)
		}
	}
	req := model.Request{Old: map[string]any{"status": RunRunning, "undoing": true}}
	if err := engineMove(context.Background(), req, map[string]any{"status": RunCompensating, "undoing": true}); err != nil {
		t.Errorf("a write that keeps the mark: %v", err)
	}
}
