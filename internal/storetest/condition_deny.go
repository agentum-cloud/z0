// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// twoValuedDenyBreaks is Cond3 two_valued_deny_breaks: a deny that cannot be judged refuses, in the Go check of a get and in the list of
// the Store alike. The NULL is the record's (v_int gt 100 on an empty v_int) or the actor's (v_int gt $actor.limit with no limit), and
// a bind that turned the second into FALSE would admit every record.
func twoValuedDenyBreaks(t *testing.T, s model.Store) {
	all := seedSpecimen(t, s, rand.New(rand.NewPCG(3, 5))) // #nosec G404 -- a fixed seed: the specimen must repeat
	decl := []condition.Field{{Name: "v_int", Kind: model.Types[model.Int].Name}, {Name: "limit", Kind: model.Types[model.Int].Name}}
	for doc, denied := range map[string]func(v any) bool{
		`{"field": "v_int", "gt": 100}`:                     func(v any) bool { return v == nil || model.Compare(model.Int, v, json.Number("100")) > 0 },
		`{"field": "v_int", "gt": {"ref": "$actor.limit"}}`: func(any) bool { return true },
		`{"field": "$actor.limit", "gt": 100}`:              func(any) bool { return true },
	} {
		n, err := condition.ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		deny, err := n.Bind(condition.Env{At: time.Unix(0, 0), Mode: condition.ModeScope, Slots: map[string]condition.Slot{
			condition.Subject: {Fields: decl}, "actor": {Fields: decl, Rec: map[string]any{}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		fs, err := specimen.Scope([]model.Cond{model.CondUnless(model.CondAll(), deny)})
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, rec := range all {
			if !model.IsLive(rec) {
				continue
			}
			in, err := model.Matches(nil, fs, rec)
			if err != nil || in == denied(rec["v_int"]) {
				t.Errorf("deny %s: the check of v_int %v says %v (%v)", doc, rec["v_int"], in, err)
			}
			if !denied(rec["v_int"]) {
				want = append(want, rec["id"].(string))
			}
		}
		var got []string
		for _, rec := range list(t, s, "specimen", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100}) {
			got = append(got, rec["id"].(string))
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("deny %s: the list holds %v, want %v", doc, got, want)
		}
	}
}
