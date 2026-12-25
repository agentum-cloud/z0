// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestShippedDirectRowsKeepPolarity (18.20, Lean direct_differs_off_polarity): `$actor.direct` is gone, and the documented row that takes its
// place is not its mirror. "Direct" is `not (via intersects via)` AND a login token; its negation is `any [via intersects via, token not_in]`.
// An `eq true` was an allow row's conjunct and an `ne true` or `eq false` a deny row's: the first form stays in allow rows, the second in deny
// rows, in every seed and table the repository ships. The check reads the JSON.
func TestShippedDirectRowsKeepPolarity(t *testing.T) {
	t.Parallel()
	files := []string{
		"examples/identity/seed.json", "examples/identity/testdata/seed.json", "examples/settings-approval/policy/seed.json",
		"contrib/identity/testdata/tables.json", "internal/decision/seeds/decisions.json",
		"internal/decision/apptest/testdata/tables/confirm-mfa.json", "internal/decision/apptest/testdata/tables/flow-approval.json",
		"internal/decision/apptest/testdata/examples/confirm-mfa.json", "internal/decision/apptest/testdata/examples/flow-approval.json",
	}
	const viaSelf = `{"field":"$actor.via","intersects":{"ref":"$actor.via"}}`
	sites := 0
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "$actor.direct") {
			t.Errorf("%s still names $actor.direct", f)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		// visit every row (an object with a when and a then) and every use of the via atom under it
		var rows func(v any)
		rows = func(v any) {
			switch x := v.(type) {
			case []any:
				for _, e := range x {
					rows(e)
				}
			case map[string]any:
				when, hasWhen := x["when"]
				then, _ := x["then"].(map[string]any)
				if hasWhen && then != nil {
					effect, _ := then["effect"].(string)
					var walk func(n any, underNot bool)
					walk = func(n any, underNot bool) {
						switch y := n.(type) {
						case []any:
							for _, e := range y {
								walk(e, underNot)
							}
						case map[string]any:
							b, _ := json.Marshal(y)
							if string(b) == compact(t, viaSelf) {
								sites++
								if want := map[bool]string{true: "allow", false: "deny"}[underNot]; effect != want {
									t.Errorf("%s: row %v (%s) holds the %s form of the direct row", f, x["key"], effect, want)
								}
								return
							}
							for k, e := range y {
								walk(e, k == "not")
							}
						}
					}
					walk(when, false)
					return
				}
				for _, e := range x {
					rows(e)
				}
			}
		}
		rows(doc)
	}
	if sites != 25 { // every row that read the direct row: the 27 of before, less the two that the proposal rows of settings-approval held (G6: its seed keeps one, `approve-person-only`), plus the `approve-person-only` of the shipped decisions seed (G6 F1), less the four of the two synthetic settings tables (G6 F2); the two rows `admin-offboards` of 18.2d-3 are among them; plus `admin-activates-keys` of the identity example (G3: a person activates a key); plus `admin-deletes-users` (G5e: a person deletes a user) and `admin-reads-and-evicts-documents` (G7 P3: the client_metadata cache) of the identity example
		t.Errorf("the shipped direct rows are %d, want 25", sites)
	}
}

// compact is the encoding/json form of a document (sorted keys, no spaces), the form the walk compares by.
func compact(t *testing.T, doc string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatal(fmt.Sprint(err))
	}
	b, _ := json.Marshal(v)
	return string(b)
}
