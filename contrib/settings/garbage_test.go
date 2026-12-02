// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// A stored value of the separation switch that is not a bool reads as ON: failing open would let a proposer confirm. The row is written
// by SQL, as a damaged or hand-edited row would be.
func TestAnUndecodableSwitchValueReadsAsOn(t *testing.T) {
	stores(t, func(t *testing.T, h hi, sql func(string, ...any)) {
		if sql == nil {
			t.Skip("a damaged value is written by SQL")
		}
		sid := str(h.must(201, "carol", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
		rid := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
		for _, v := range []string{`"x"`, `7`, `{`, ``, `null`, `"null"`, `0`, `[]`, `{}`} {
			sql(`UPDATE settings SET status = 'active', value = $1 WHERE id = $2`, v, sid)
			if c, m := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`); c == 200 {
				t.Fatalf("ann confirms her own proposal while the switch holds %q: %d %v", v, c, m)
			}
		}
	})
}
