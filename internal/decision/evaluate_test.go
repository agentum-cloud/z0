// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The draft contract types a $actor and $request slot as the judge does: from the one list of the facts.
func TestSlotKindsAreTheFactsOwn(t *testing.T) {
	e := &Evaluator{res: model.Resource{Name: "value table"}}
	env := FactsOf(e.res, e.req, e.cr).env(e.res)
	for _, slot := range []string{"actor", "request"} {
		for _, f := range env.Slots[slot].Fields {
			if got := e.kindOf(condition.Value{Kind: condition.Ref, Slot: slot, Field: f.Name}, nil); got != f.Kind {
				t.Errorf("$%s.%s: %s, the judge has %s", slot, f.Name, got, f.Kind)
			}
		}
	}
}
