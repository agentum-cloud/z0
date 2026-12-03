// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// boundConditionMatchesStore is the law of a condition written as data: parsed, checked, bound against a random record of the
// environment (NULLs included) and scoped, it lists on the Store the records the Go check of the same filter accepts, and no other
// evaluator is involved. A few thousand random documents of eq, in, ranges, groups, literal values, references and now run over the rows
// of the scope tree test.
func boundConditionMatchesStore(t *testing.T, s model.Store) {
	rng := rand.New(rand.NewPCG(13, 17)) // #nosec G404 -- a fixed seed: the specimen must repeat, nothing here is secret
	all := seedSpecimen(t, s, rng)
	var decl []condition.Field
	for _, f := range specimen.Fields {
		decl = append(decl, condition.Field{Name: f.Name, Kind: model.Types[f.Type].Name, Enum: f.Enum != nil, Scale: f.Scale})
	}
	slots := func(actor model.Record) map[string]condition.Slot {
		return map[string]condition.Slot{
			condition.Subject: {Fields: decl},
			"actor":           {Fields: decl, Rec: actor},
		}
	}
	lit := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var gen func(depth int) string
	gen = func(depth int) string {
		switch k := rng.IntN(10); {
		case k < 6 || depth >= 3:
			name := scopeFields[rng.IntN(len(scopeFields))]
			f, _ := specimen.Field(name)
			ops := []string{"eq"}
			if model.Types[f.Type].Ordered {
				ops = append(ops, "gt", "gte", "lt", "lte")
			}
			if f.Type == model.Ref {
				ops = append(ops, "in")
			}
			op := ops[rng.IntN(len(ops))]
			value := func() string {
				switch rng.IntN(4) {
				case 0:
					if f.Type == model.Time {
						return fmt.Sprintf(`{"now": "%dh"}`, rng.IntN(2000)-1000)
					}
					fallthrough
				case 1, 2:
					return fmt.Sprintf(`{"ref": "$actor.%s"}`, name)
				}
				for range 20 {
					if v := all[rng.IntN(len(all))][name]; v != nil {
						return lit(v)
					}
				}
				return lit(samples[f.Type][0])
			}
			if op != "in" {
				return fmt.Sprintf(`{"field": %q, %q: %s}`, name, op, value())
			}
			vs := []string{value(), value(), value()}[:1+rng.IntN(3)]
			return fmt.Sprintf(`{"field": %q, "in": [%s]}`, name, strings.Join(vs, ","))
		default:
			head := []string{"any", "all"}[rng.IntN(2)]
			subs := make([]string, 1+rng.IntN(3))
			for i := range subs {
				subs[i] = gen(depth + 1)
			}
			return fmt.Sprintf(`{%q: [%s]}`, head, strings.Join(subs, ","))
		}
	}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for n := range 3000 {
		doc := gen(0)
		c, err := condition.ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("document %d %s: %v", n, doc, err)
		}
		if err := c.Check(map[string][]condition.Field{condition.Subject: decl, "actor": decl}, condition.ModeScope); err != nil {
			t.Fatalf("document %d %s: Check: %v", n, doc, err)
		}
		actor := all[rng.IntN(len(all))]
		bound, err := c.Bind(condition.Env{At: at, Mode: condition.ModeScope, Slots: slots(actor)})
		if err != nil {
			t.Fatalf("document %d %s: Bind: %v", n, doc, err)
		}
		fs, err := specimen.Scope([]model.Cond{bound})
		if err != nil {
			t.Fatalf("document %d %s: Scope: %v", n, doc, err)
		}
		var want, got []string
		for _, rec := range all {
			if !model.IsLive(rec) {
				continue
			}
			if in, err := model.Matches(nil, fs, rec); err != nil {
				t.Fatal(err)
			} else if in {
				want = append(want, rec["id"].(string))
			}
		}
		err = s.View(ctx, func(tx model.Tx) error {
			recs, err := tx.List("specimen", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100})
			for _, rec := range recs {
				got = append(got, rec["id"].(string))
			}
			return err
		})
		if err != nil {
			t.Fatalf("document %d %s: %v", n, doc, err)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("document %d %s with the actor %v:\nthe Store lists %v\nthe Go check has %v", n, doc, actor, got, want)
		}
	}
}
