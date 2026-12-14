// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// W5-S S3: "@owners" is core's placeholder for the owners' ids, replaced before core's own tables are saved. A table that still holds it
// (an API save, a WithSeed, a plugin's seed: all take this check) is refused, in a row's when and in an input, and the ids it stands for pass.
func TestAnOwnersPlaceholderIsRefusedAtSave(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	cat := AppOf([]model.Resource{item})
	table := func(inputs, cell string) []byte {
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},` + inputs + `"rows":[` +
			`{"key":"owners","when":{"field":"$actor.id",` + cell + `},"then":{"effect":"allow"}}]}`)
	}
	for name, c := range map[string]struct {
		inputs, cell string
		refused      bool
	}{
		"in the placeholder": {"", `"in":["@owners"]`, true},
		"among ids":          {"", `"in":["u1","@owners"]`, true},
		"eq the placeholder": {"", `"eq":"@owners"`, true},
		"ids":                {"", `"in":["u1","u2"]`, false},
		"a lookalike":        {"", `"in":["@owner"]`, false},
		"in an input":        {`"inputs":[{"name":"o","value":"@owners"}],`, `"eq":{"ref":"$input.o"}`, true},
	} {
		_, err := CheckDecisionTable(cat, "item", table(c.inputs, c.cell))
		if (err != nil) != c.refused || c.refused && !strings.Contains(err.Error(), "@owners") {
			t.Errorf("%s: %v, want refused %v", name, err, c.refused)
		}
	}
}
