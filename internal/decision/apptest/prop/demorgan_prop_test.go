// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package prop

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/decision/apptest"
)

// TestDeMorganOnRandomRows is the law of `not` over random tables (Lean Cond3 de_morgan_all, not_all_is_any_not): a table whose rows say
// all[c1, c2, ...] and the same table with each row written not any[not all[c1], not all[c2], ...] answer alike, on Eval and on the SQL
// a list compiles to, over records with NULLs, for a person, an agent, a service and a visitor.
func TestDeMorganOnRandomRows(t *testing.T) {
	t.Parallel()
	w := apptest.NewPooledWorld(t)
	rng := rand.New(rand.NewPCG(20261211, 18))
	creators, bodies := apptest.RandomRecords(rng, 24)
	w.Seed(creators, bodies)
	toks := []string{"ann", "bob", "cat", "bot", "svc", ""}
	used, mixed := 0, 0
	const trials = 150
	for trial := range trials {
		ts := apptest.RandomTable(rng)
		plain, morgan := apptest.Render(ts), apptest.RenderDeMorgan(ts)
		if apptest.CheckOnly(w.Cat, "item", plain) != nil || apptest.CheckOnly(w.Cat, "item", morgan) != nil {
			continue // a draw the save refuses (the deeper tree may pass a bound)
		}
		used++
		listed := map[string][]string{}
		w.Install(plain)
		ep := apptest.Checked(t, w.Cat, "item", plain)
		for _, tok := range toks {
			listed[tok] = w.ListIDs(tok)
		}
		w.Install(morgan)
		em := apptest.Checked(t, w.Cat, "item", morgan)
		for _, tok := range toks {
			if got := w.ListIDs(tok); !slices.Equal(got, listed[tok]) {
				t.Fatalf("trial %d, %q: the table lists %v, its De Morgan form lists %v\n%s\n%s", trial, tok, listed[tok], got, plain, morgan)
			}
			if n := len(listed[tok]); n > 0 && n < len(w.Recs) {
				mixed++
			}
			for _, rec := range w.Recs {
				req := z0.Request{Resource: "item", Op: z0.OpList, Actor: tok, Kind: kinds[tok], Anonymous: tok == "", At: time.Now()}
				a, err := apptest.Eval(ep, w.Cat, nil, req, decision.Credential{}, rec)
				if err != nil {
					t.Fatal(err)
				}
				b, err := apptest.Eval(em, w.Cat, nil, req, decision.Credential{}, rec)
				if err != nil {
					t.Fatal(err)
				}
				if a.Allow != b.Allow {
					t.Fatalf("trial %d, %q, record %v: Eval allows %v, its De Morgan form %v\n%s\n%s", trial, tok, rec["label"], a.Allow, b.Allow, plain, morgan)
				}
			}
		}
	}
	if used < trials/2 || mixed < trials/4 {
		t.Fatalf("the draw is too thin: %d of %d tables valid in both forms, %d answers that keep some records and drop others", used, trials, mixed)
	}
}
