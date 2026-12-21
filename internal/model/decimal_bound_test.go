// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// 19.9 item 2: a Decimal may have a Min and a Max, compared exactly, the bound itself inside: one unit of the last place past it is too_small or too_large.
func TestADecimalBoundIsExact(t *testing.T) {
	t.Parallel()
	lo, hi := int64(-1), int64(2)
	f := Field{Name: "rate", Type: Decimal, Precision: 6, Scale: 4, Min: &lo, Max: &hi}
	if err := f.validateRules(); err != nil {
		t.Errorf("a Decimal with a Min and a Max: %v", err)
	}
	for v, want := range map[string]string{
		"-1": "", "-1.0000": "", "-0.9999": "", "0": "", "1.9999": "", "2": "", "2.0000": "",
		"-1.0001": CodeTooSmall, "-2": CodeTooSmall, "2.0001": CodeTooLarge, "3": CodeTooLarge,
	} {
		if code, why := decimalRule(f, v); code != want {
			t.Errorf("%s: %q %q, want %q", v, code, why, want)
		}
	}
}
