// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"maps"
	"slices"
	"strconv"
)

// maxGrid bounds the grid: the cells it holds, one for each resource, action and kind. A larger grid is cut and says so.
const maxGrid = 2000

// gridOf is the grid of a check: for each resource the document names, each action the catalogue has for it, and each kind of caller (and
// the anonymous one), the answer of the version in force (nil: none, the answer is "") and of this one, as the compiled Rules give them for a
// request with no record and no token: allow, deny, or depends (a record cell decides). The cells are in the order of the catalogue, so the
// same inputs give the same grid; it feeds the approvers' view, nothing else reads it.
func gridOf(cat Catalogue, d Document, old *Document) []any {
	out := []any{}
	next := Compile(d, cat, "")
	var prev *Compiled
	if old != nil {
		prev = Compile(*old, cat, "")
	}
	names := map[string]bool{}
	for _, t := range d.Tables {
		names[t.Resource] = true
	}
	callers := append(slices.Clone(Kinds), "anonymous")
	for _, name := range slices.Sorted(maps.Keys(names)) {
		res, ok := cat[name]
		if !ok {
			continue
		}
		for _, action := range res.Actions {
			for _, kind := range callers {
				if len(out) == maxGrid {
					return append(out, map[string]any{"truncated": "true", "limit": strconv.Itoa(maxGrid)}) // a report holds strings, lists and maps
				}
				req := requestOf(name, action, kind, "", kind == "anonymous")
				cell := map[string]any{"resource": name, "action": action, "kind": kind, "old": "", "new": ""}
				cell["new"], _, _ = answerOf(next, req)
				if prev != nil {
					cell["old"], _, _ = answerOf(prev, req)
				}
				out = append(out, cell)
			}
		}
	}
	return out
}
