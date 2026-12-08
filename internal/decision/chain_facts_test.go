// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// $actor.chain and $actor.chain_len are filled from one function (chainOf), for every request: a request with no actor holds an EMPTY
// chain of length 0, a known value and never an absent one, so a row that reads it cannot read NULL where the plan reads a list.
func TestTheChainFactsComeFromOneFunction(t *testing.T) {
	const a, b = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	for name, req := range map[string]model.Request{
		"no actor":           {},
		"a visitor":          {Anonymous: true},
		"a person":           {Actor: a, Kind: model.KindPerson},
		"an agent":           {Actor: a, Kind: model.KindAgent, Via: b},
		"an agent for none":  {Actor: a, Kind: model.KindAgent},
		"a service":          {Actor: a, Kind: model.KindService, Via: b},
		"an actor named cli": {Actor: "cli", Kind: model.KindAgent, Via: a},
	} {
		ids, n := chainOf(req)
		rec := FactsOf(req, Credential{}).env(model.Resource{}).Slots["actor"].Rec
		if got, ok := rec["chain"].([]string); !ok || !reflect.DeepEqual(got, ids) || got == nil {
			t.Errorf("%s: actor.chain is %#v, want %#v from chainOf", name, rec["chain"], ids)
		}
		if got, ok := rec["chain_len"].(int64); !ok || got != int64(n) {
			t.Errorf("%s: actor.chain_len is %#v, want %d from chainOf", name, rec["chain_len"], n)
		}
	}
}
