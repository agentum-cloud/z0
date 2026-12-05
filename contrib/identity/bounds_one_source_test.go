// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "testing"

// The floor of a password (AddUser, the CLI, the wire) and the bounds of a code are the bounds of their settings: one source each.
func TestTheSettingsBoundsAreTheWireConstants(t *testing.T) {
	t.Parallel()
	a := newAccountSettings(Config{}, options{})
	if a.passwordMin.Min != minPassword {
		t.Errorf("identity.password.min_length Min %d, the floor of AddUser %d", a.passwordMin.Min, minPassword)
	}
	if a.otpDigits.Min != minDigits || a.otpDigits.Max != maxDigits {
		t.Errorf("identity.otp.digits bounds %d..%d, the wire takes %d..%d", a.otpDigits.Min, a.otpDigits.Max, minDigits, maxDigits)
	}
}
