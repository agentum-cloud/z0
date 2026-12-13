// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"testing"
)

// W5-S S7: the get a table's flow name is checked by is judged at the request's instant, as every other ask is. A row of the flow resource that
// reads $request.at (here: no get before the year 2000) therefore admits the save; with the zero instant it denied every get, and the flow
// was unknown to a person who may read it.
func TestAFlowNameIsCheckedAtTheRequestsInstant(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		oldGets := func(c *config) {
			ts := []map[string]any{{"name": "allow-flow", "resource": "flow", "table": tableOf(`[` + allowRow + `,{"key":"no-old-gets","when":{"all":[` +
				`{"field":"$request.action","eq":"get"},{"field":"$request.at","lt":"2000-01-01T00:00:00Z"}]},"then":{"effect":"deny"}}]`)}}
			b, _ := json.Marshal(ts)
			WithSeed(b)(c)
		}
		w := worldOf(t, mk, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules("flow_version", "flow_run", "flow_step", "flow_wait"), oldGets, asTestActor)
		w.make("/flows", `{"name":"refunds"}`)
		if code, body := w.saveChargebackRows(namedChargebackRows); code != 201 {
			t.Errorf("a table that names a flow its saver may read now: %d %s", code, body)
		}
	})
}
