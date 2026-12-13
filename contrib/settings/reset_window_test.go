// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// G4 F6 (a): the Hook's reset (a DELETE of the row) is held to the rules between settings, through the real Hook of this module: a decision
// version names a decision, so erase_after@decision_version is no longer than the decision's, and a reset puts it at never, longer than a
// decision window that is set: 422. A reset that no rule holds is 204.
func TestTheResetOfAWindowIsHeldToTheRulesBetweenSettings(t *testing.T) {
	h := scoped(t, ungovernedOptions(), rate)
	const days5, days10 = "432000000", "864000000"
	id := func(key, value string) string {
		return str(h.must(201, "ann"+fullScopes, "POST", "/settings", `{"key":"`+key+`","value":"`+value+`"}`), "id")
	}
	version := id("z0.data.erase_after@decision_version", days5)
	id("z0.data.erase_after@decision", days10)
	h.must(422, "ann"+fullScopes, "DELETE", "/settings/"+version, ``, `"1.z0"`) // never is longer than the 10 days of the decision it names
	h.must(200, "ann"+fullScopes, "GET", "/settings/"+version, ``)               // the row is still there
	free := id("z0.data.keep_for@setting", days5)
	h.must(204, "ann"+fullScopes, "DELETE", "/settings/"+free, ``, `"1.z0"`) // a reset no rule holds
}
