// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"strings"
	"testing"
)

// TestAnInputNamedZ0IsRefused: the names z0_* belong to the inputs core generates (z0_entitled, z0_meet, z0_hop1, z0_part, z0_held,
// z0_bound_held), which the generated partition row reads; a table that names an input so is refused when it is saved, in a permission
// table and in a value table, before a name of its own could stand in for one of them. Any other name is free.
func TestAnInputNamedZ0IsRefused(t *testing.T) {
	cat := aggCatalogue()
	table := func(name string) string {
		return fmt.Sprintf(`{"hit":"PRIORITY","inputs":[%s],"outputs":[{"name":"effect","values":["deny","allow"]}],"rows":[{"key":"r","when":{"field":"$input.%s","gte":0},"then":{"effect":"allow"}}]}`,
			in(name, count("currency")), name)
	}
	for _, name := range []string{"z0_entitled", "z0_meet", "z0_hop1", "z0_part", "z0_held", "z0_bound_held", "z0_mine", "z0_"} {
		_, err := CheckDecisionTable(cat, "currency", []byte(table(name)))
		if err == nil || !strings.Contains(err.Error(), `"`+name+`"`) || !strings.Contains(err.Error(), "z0_") {
			t.Errorf("a permission table with the input %q: err %v, want a refusal that names it", name, err)
		}
	}
	value := `{"hit":"FIRST","inputs":[` + in("z0_entitled", count("currency")) + `],"outputs":[{"name":"x","type":"int"}],"rows":[{"key":"r","when":{"field":"$input.z0_entitled","gte":0},"then":{"x":1}}]}`
	if _, err := CheckDecisionTable(cat, "", []byte(value)); err == nil || !strings.Contains(err.Error(), `"z0_entitled"`) {
		t.Errorf("a value table with the input z0_entitled: err %v, want a refusal that names it", err)
	}
	for _, name := range []string{"mine", "z0", "zz0_a", "entitled"} {
		if _, err := CheckDecisionTable(cat, "currency", []byte(table(name))); err != nil {
			t.Errorf("the input %q: %v", name, err)
		}
	}
}
