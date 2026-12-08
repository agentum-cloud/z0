// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import "testing"

func TestAPluralIsMadeReadableForAMenu(t *testing.T) {
	for plural, want := range map[string]string{
		"orders":          "Orders",
		"purchase_orders": "Purchase orders",
		"ui_appearances":  "Ui appearances",
		"a_b_c":           "A b c",
		"x2_rows":         "X2 rows",
		"é_x":             "É x",
		"":                "",
	} {
		if got := readable(plural); got != want {
			t.Errorf("readable(%q) = %q; want %q", plural, got, want)
		}
	}
}
