// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Go-must (Lean L5 routed, hook_write_not_routed, other_record_not_routed): the core bit comes from withActivate alone, names that
// record alone, and a question (withoutChain) does not carry it; OpAction's withAction never sets it; Request.Handler stays empty.
func TestTheCoreBitNamesOneRecordAndIsCleared(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "key"}
	k1, k2 := model.Record{"id": "k1"}, model.Record{"id": "k2"}
	ctx := withActivate(t.Context(), r, "k1")
	if !activating(ctx, r, k1) || owner(ctx, r, k1, "") != model.CoreOwner {
		t.Fatal("withActivate does not mark the activate of its record as core's")
	}
	if activating(ctx, r, k2) || activating(ctx, model.Resource{Name: "other"}, k1) || activating(ctx, r, nil) {
		t.Error("the core bit names another record, another resource or a create")
	}
	if activating(withoutChain(ctx), r, k1) {
		t.Error("a question keeps the core bit")
	}
	if activating(withAction(t.Context(), r, "k1", model.ActivateAction), r, k1) {
		t.Error("OpAction's mark of the action activate is core's")
	}
	if h := request(ctx, r, model.OpPatch).Handler; h != "" {
		t.Errorf("Request.Handler of core's activate is %q, want empty", h)
	}
}
