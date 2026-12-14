// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import "testing"

// G4 F6 (a): the Hook's reset (a DELETE of the row) is held to the rules between settings, through the real Hook of this module: an approval
// names its request, so erase_after@approval is no longer than the request's, and a reset puts the approval at never, longer than a request
// window that is set: 422. A reset that no rule holds is 204.
func TestTheResetOfAWindowIsHeldToTheRulesBetweenSettings(t *testing.T) {
	t.Parallel()
	h := scoped(t, ungovernedOptions(), rate)
	const days5, days10 = "432000000", "864000000"
	id := func(key, value string) string {
		return str(h.must(201, "ann"+fullScopes, "POST", "/settings", `{"key":"`+key+`","value":"`+value+`"}`), "id")
	}
	approval := id("z0.data.erase_after@approval", days5) // the approval first: while it is never, no request window is shorter than never
	id("z0.data.erase_after@approval_request", days10)
	h.must(422, "ann"+fullScopes, "DELETE", "/settings/"+approval, ``, `"1.z0"`) // never is longer than the 10 days of the request it names
	h.must(200, "ann"+fullScopes, "GET", "/settings/"+approval, ``)              // the row is still there
	free := id("z0.data.keep_for@setting", days5)
	h.must(204, "ann"+fullScopes, "DELETE", "/settings/"+free, ``, `"1.z0"`) // a reset no rule holds
}
