// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package versionlife

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A8 (D209): the create question of a version is asked with the handler's mark of the write (a row on $request.handler answers it as it
// judged the write), and a no is ErrAsRule.
func TestMayCreateAsksWithTheMarkOfTheWrite(t *testing.T) {
	var got model.Request
	yes := func(_ context.Context, r model.Request) error { got = r; return nil }
	req := model.Request{Resource: "decision_version", Op: model.OpCreate, Actor: "pat", Via: "bot", Internal: true, Handler: "z0_mod"}
	if err := MayCreate(context.Background(), yes, req, map[string]any{"table": 1}); err != nil || !got.Internal || got.Handler != "z0_mod" ||
		got.Actor != "pat" || got.Via != "bot" || got.Op != model.OpCreate || got.New["table"] != 1 {
		t.Errorf("asked %+v (%v), want the create with the mark, the actor and the agent of the write", got, err)
	}
	no := func(context.Context, model.Request) error { return model.ErrForbidden }
	if err := MayCreate(context.Background(), no, req, map[string]any{}); !errors.Is(err, model.ErrAsRule) {
		t.Errorf("a no: %v, want ErrAsRule", err)
	}
}
