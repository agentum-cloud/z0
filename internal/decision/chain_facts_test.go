// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// $actor.chain and $actor.chain_len are filled from one function (chainOf): a request with no actor holds an EMPTY chain, a known list that
// matches nothing, and NO length (NULL): every comparison on the length of the chain of nobody is unknown, so the row denies it.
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
		got, ok := rec["chain_len"].(int64)
		if present := req.Actor != ""; present && (!ok || got != int64(n)) || !present && rec["chain_len"] != nil {
			t.Errorf("%s: actor.chain_len is %#v, want %d from chainOf (absent with no actor)", name, rec["chain_len"], n)
		}
	}
}

// emptyReader reads no record: the store of an app with no membership.
type emptyReader struct{}

func (emptyReader) Get(string, string) (map[string]any, bool, error)          { return nil, false, nil }
func (emptyReader) List(string, int, ...model.Cond) ([]map[string]any, error) { return nil, nil }

// A request with no actor is denied by the generated row EVEN WITH its "no actor" case removed (a scratch mutation of the row): the length
// of the chain of nobody is NULL, so the row's own test of it fires, on the plan and on the reference alike. The denial does not rest on
// one case alone.
func TestAnAnonymousRequestIsDeniedWithoutTheNoActorCase(t *testing.T) {
	ref := func(name, target string) model.Field {
		return model.Field{Name: name + "_id", Type: model.Ref, Target: target, Immutable: true}
	}
	inv := model.Resource{Name: "invoice", Plural: "invoices", Fields: []model.Field{ref("firm", "firm")}, Partition: model.Partition{Kind: model.PartitionPath, Path: "firm"}}
	cat := AppOf([]model.Resource{
		{Name: "firm", Plural: "firms", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "seat", Plural: "seats", Fields: []model.Field{ref("user", "person"), ref("firm", "firm")}, Partition: model.Partition{Kind: model.PartitionGlobal}},
		inv,
	})
	cat.Entitlement = &model.Entitlement{Resource: "seat", User: "user", Root: "firm"}
	allowAll := Table{Resource: "invoice", Rows: []Row{{Key: "all", Then: Then{Effect: allow}}}}
	whole, err := cat.withPartition(inv, allowAll)
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Any []json.RawMessage `json:"any"`
	}
	last := &whole.Rows[len(whole.Rows)-1]
	if last.Key != PartitionRow || json.Unmarshal(last.When, &cases) != nil {
		t.Fatalf("the generated row is %q %s", last.Key, last.When)
	}
	noActor := slices.IndexFunc(cases.Any, func(c json.RawMessage) bool { return strings.Contains(string(c), `"$actor.present","eq":false`) })
	if noActor < 0 {
		t.Fatalf("no case of the row is the no actor case: %s", last.When)
	}
	cases.Any = slices.Delete(slices.Clone(cases.Any), noActor, noActor+1)
	last.When, _ = json.Marshal(cases)
	// the mutated table carries its own generated row and inputs: the catalogue that judges it generates none
	plain := cat
	plain.Entitlement = nil
	rec := map[string]any{"id": "x", "firm_id": "11111111-1111-4111-8111-111111111111"}
	at := time.Unix(1700000000, 0)
	for name, req := range map[string]model.Request{
		"no actor":         {Resource: "invoice", Op: model.OpGet, At: at},
		"no actor, a list": {Resource: "invoice", Op: model.OpList, At: at},
	} {
		if _, _, ok, tr, err := Compile(plain, inv, whole).Scope(req, Credential{}); err != nil || ok || !slices.Contains(tr.Deny, PartitionRow) {
			t.Errorf("%s: the plan answers ok=%v deny=%v err=%v, want the generated row to refuse", name, ok, tr.Deny, err)
		}
		if v, err := whole.Eval(plain, emptyReader{}, req, Credential{}, rec); err != nil || v.Allow || !slices.Contains(v.Rows, PartitionRow) {
			t.Errorf("%s: the reference answers %+v err=%v, want the generated row to refuse", name, v, err)
		}
	}
}
