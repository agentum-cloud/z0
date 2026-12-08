// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

const (
	chainA = "11111111-1111-4111-8111-111111111111"
	chainB = "22222222-2222-4222-8222-222222222222"
)

// $actor.chain and $actor.chain_len are filled from one function (model.ChainOf): a request with no actor holds an EMPTY chain, a known list
// that matches nothing, and NO length (NULL): every comparison on the length of the chain of nobody is unknown, so the row denies it.
func TestTheChainFactsComeFromOneFunction(t *testing.T) {
	const a, b = chainA, chainB
	for name, req := range map[string]model.Request{
		"no actor":           {},
		"a visitor":          {Anonymous: true},
		"a person":           {Actor: a, Kind: model.KindPerson},
		"an agent":           {Actor: a, Kind: model.KindAgent, Via: b},
		"an agent for none":  {Actor: a, Kind: model.KindAgent},
		"a service":          {Actor: a, Kind: model.KindService, Via: b},
		"an actor named cli": {Actor: "cli", Kind: model.KindAgent, Via: a},
	} {
		ids, n := model.ChainOf(req)
		rec := FactsOf(req, Credential{}).env(model.Resource{}).Slots["actor"].Rec
		if got, ok := rec["chain"].([]string); !ok || !reflect.DeepEqual(got, ids) || got == nil {
			t.Errorf("%s: actor.chain is %#v, want %#v from ChainOf", name, rec["chain"], ids)
		}
		got, ok := rec["chain_len"].(int64)
		if present := req.Actor != ""; present && (!ok || got != int64(n)) || !present && rec["chain_len"] != nil {
			t.Errorf("%s: actor.chain_len is %#v, want %d from ChainOf (absent with no actor)", name, rec["chain_len"], n)
		}
	}
}

// TestTheActorIdIsInTheChain (C18): a request binds $actor.id and a chain that holds it, for every constructor of an actor: an agent of its
// own, an agent via a person (there the id is the actor's, the chain also holds the person), a person and a service; an anonymous request has
// an empty chain and no id. And Canon: a chain is empty exactly when there is no actor, and its length counts the distinct members.
func TestTheActorIdIsInTheChain(t *testing.T) {
	for name, req := range map[string]model.Request{
		"agent":             {Actor: chainA, Kind: model.KindAgent},
		"agent via persons": {Actor: chainA, Kind: model.KindAgent, Via: chainB},
		"person":            {Actor: chainA, Kind: model.KindPerson},
		"service":           {Actor: chainA, Kind: model.KindService, Via: chainB},
		"anonymous":         {Anonymous: true},
		"nobody":            {},
	} {
		rec := FactsOf(req, Credential{}).env(model.Resource{}).Slots["actor"].Rec
		chain, _ := rec["chain"].([]string)
		id, has := rec["id"].(string)
		if has != (req.Actor != "") || has && !slices.Contains(chain, id) {
			t.Errorf("%s: actor.id %q is not in the chain %v", name, id, chain)
		}
		if (len(chain) == 0) != (req.Actor == "") {
			t.Errorf("%s: the chain %v is empty exactly when there is no actor, not here", name, chain)
		}
	}
	// the chain counts distinct members: the actor named again in its Via is one
	if _, n := model.ChainOf(model.Request{Actor: chainA, Kind: model.KindAgent, Via: chainA}); n != 1 {
		t.Errorf("an agent acting for itself has a chain of %d, want 1", n)
	}
}

// TestThePresentAndBoundFlagsAreZeroOrOne (C18): $actor.present and $request.z0_bound_set are known booleans for every request.
func TestThePresentAndBoundFlagsAreZeroOrOne(t *testing.T) {
	for _, req := range []model.Request{{}, {Actor: chainA, Kind: model.KindPerson}} {
		env := FactsOf(req, Credential{}).env(model.Resource{}).Slots
		if _, ok := env["actor"].Rec["present"].(bool); !ok {
			t.Errorf("%+v: actor.present is %#v, want a bool", req, env["actor"].Rec["present"])
		}
		if _, ok := env["request"].Rec["z0_bound_set"].(bool); !ok {
			t.Errorf("%+v: z0_bound_set is %#v, want a bool", req, env["request"].Rec["z0_bound_set"])
		}
	}
}

// TestTheActorIsPresentExactlyWhenTheChainIsNotEmpty (delta d1, the Canon of the memo key): for every request core binds, the request has an
// actor exactly when its chain holds a member, so the key (the chain, the bound) tells every two requests with different lists apart.
func TestTheActorIsPresentExactlyWhenTheChainIsNotEmpty(t *testing.T) {
	for _, req := range []model.Request{
		{}, {Anonymous: true},
		{Actor: chainA, Kind: model.KindPerson},
		{Actor: chainA, Kind: model.KindAgent, Via: chainB},
		{Actor: chainA, Kind: model.KindAgent, Via: "cli"},
	} {
		ids, n := model.ChainOf(req)
		f := FactsOf(req, Credential{})
		if (n > 0) != f.present || (len(ids) > 0 && n == 0) {
			t.Errorf("%+v: the chain has %d members (%v) and present is %v", req, n, ids, f.present)
		}
	}
}

// emptyReader reads no record: the store of an app with no membership.
type emptyReader struct{}

func (emptyReader) Get(string, string) (map[string]any, bool, error)          { return nil, false, nil }
func (emptyReader) List(string, int, ...model.Cond) ([]map[string]any, error) { return nil, nil }

// TestAConstructorWithoutTheListRefuses (C12): a request that carries no list ($request.z0_partitions is NULL) is refused by the generated
// row, on the plan and on the reference alike, as is a request whose list is empty; only a list that holds the record's partition lets it by.
// The absent list is never read as an empty one that happens to deny, nor skipped.
func TestAConstructorWithoutTheListRefuses(t *testing.T) {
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
	// the mutated table carries its own generated row: the catalogue that judges it generates none
	plain := cat
	plain.Entitlement = nil
	rec := map[string]any{"id": "x", "firm_id": chainA}
	at := time.Unix(1700000000, 0)
	for name, c := range map[string]struct {
		parts []string
		set   bool // PartitionsSet: presence is explicit, a nil slice with it set holds nothing
		want  bool
	}{
		"no list":                        {nil, false, false},
		"no list, a slice given":         {[]string{chainA}, false, false},
		"an empty list":                  {[]string{}, true, false},
		"a nil slice, the list set":      {nil, true, false},
		"another firm":                   {[]string{chainB}, true, false},
		"the records's firm":             {[]string{chainB, chainA}, true, true},
		"the records's firm, list unset": {[]string{chainA}, false, false},
	} {
		req := model.Request{Resource: "invoice", Op: model.OpGet, At: at, Actor: chainA, Kind: model.KindPerson, Partitions: model.NewPartitionList(c.parts, c.set)}
		// a list that is there (an empty one too) leaves a filter on the column, so the plan answers for the records it holds; none refuses the
		// whole request
		_, _, ok, tr, err := Compile(plain, inv, whole).Scope(req, Credential{})
		if refused := !c.set; err != nil || ok == refused || refused && !slices.Contains(tr.Deny, PartitionRow) {
			t.Errorf("%s: the plan answers ok=%v deny=%v err=%v", name, ok, tr.Deny, err)
		}
		if v, err := whole.Eval(plain, emptyReader{}, req, Credential{}, rec); err != nil || v.Allow != c.want {
			t.Errorf("%s: the reference answers %+v err=%v, want allow=%v", name, v, err, c.want)
		}
	}
}
