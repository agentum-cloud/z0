// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"
)

// The freshness of the proof of a door is a setting of the provider alone, 5 minutes by default (no value is hard-coded in the check).
func TestTheProofFreshnessIsASettingOfTheProvider(t *testing.T) {
	t.Parallel()
	if a := newAccountSettings(Config{}, options{}); a.proofMaxAge != nil {
		t.Error("identity.proof.max_age is a setting of a module with no provider")
	}
	p := newAccountSettings(Config{Issuer: "http://localhost"}, options{}).proofMaxAge
	if p == nil || p.Key != "identity.proof.max_age" || p.Default != 5*time.Minute || p.Min != time.Minute || p.Max != time.Hour {
		t.Errorf("the setting of the provider is %+v, want identity.proof.max_age, 5 minutes in 1 minute to 1 hour", p)
	}
}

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
