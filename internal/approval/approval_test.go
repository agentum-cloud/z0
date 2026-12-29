// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestLookupByOperationID(t *testing.T) {
	t.Parallel()
	peers := map[string]model.Resource{
		"item":  {Name: "item", Plural: "items"},
		"order": {Name: "order", Plural: "orders"},
	}
	r, op := Lookup(peers, "patch_order")
	if r.Name != "order" || op.ID != "patch_order" || op.Op != model.OpPatch {
		t.Errorf("patch_order: got %q on %q", op.ID, r.Name)
	}
	if r, op := Lookup(peers, "patch"); r.Name != "" || op.ID != "" {
		t.Errorf("operation name matched %q on %q", op.ID, r.Name)
	}
}
