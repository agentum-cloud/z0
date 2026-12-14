// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The draft contract types a $actor and $request slot as the judge does: from the one list of the facts. (A set is no scalar: no input is one.)
func TestSlotKindsAreTheFactsOwn(t *testing.T) {
	t.Parallel()
	e := &Evaluator{res: model.Resource{Name: "value table"}}
	env := FactsOf(e.res, e.req, e.cr).env(e.res)
	for _, slot := range []string{"actor", "request"} {
		for _, f := range env.Slots[slot].Fields {
			if strings.HasPrefix(f.Kind, "[]") {
				continue
			}
			kinds, err := e.kinds([]condition.Input{{Name: "x", Value: condition.Value{Kind: condition.Ref, Slot: slot, Field: f.Name}}})
			if err != nil || kinds["x"] != f.Kind {
				t.Errorf("$%s.%s: %q %v, the judge has %s", slot, f.Name, kinds["x"], err, f.Kind)
			}
		}
	}
}
