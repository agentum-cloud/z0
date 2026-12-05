// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// viaVerify: sam is a person acting directly ("sam"), through the agent ai ("sam-ai") or through another agent ("sam-other").
func viaVerify(ctx context.Context, tok string) (z0.Principal, error) {
	via, ok := map[string]string{"sam": "", "sam-ai": "ai", "sam-other": "other"}[tok]
	if !ok {
		return itemVerify(ctx, tok) // ann reads the seed back
	}
	return z0.Principal{Actor: "sam", Via: via, Kind: z0.KindPerson, Scopes: []string{"items:read", "items:create"}, Audience: []string{itemAud}}, nil
}

// viaTrial is the table of Z0laws.Cond3 via_trial: every get and list allowed, denied where the owner is an agent the request came
// through.
var viaTrial = tableJSON("", rowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`),
	rowJSON("not-through-the-owner", "deny", `{"field":"owner","in":{"ref":"$actor.via"}}`))

// The goldens of via_trial, get and list, on both stores: ai's record is refused through ai and admitted directly or through another
// agent; a record with no owner is admitted directly (in [] is FALSE: [] is never bound as NULL) and refused through any agent (a NULL
// owner in a non-empty list is NULL, not FALSE). A visitor has no actor: its list is [].
func TestViaInTheTrialRow(t *testing.T) {
	for _, store := range []string{"memory", "postgres"} {
		t.Run(store, func(t *testing.T) {
			w := newWorldWith(t, store, viaVerify)
			w.seed([]string{"sam", "sam", "sam"}, []string{`{"label":"ai","owner":"ai"}`, `{"label":"sam","owner":"sam"}`, `{"label":"none"}`})
			checked(t, w.cat, "item", viaTrial)
			if p := w.install(viaTrial); p.Closed != "" {
				t.Fatal(p.Closed)
			}
			ids := map[string]string{}
			for _, r := range w.recs {
				l, _ := r["label"].(string)
				ids[l] = r["id"].(string)
			}
			for tok, want := range map[string][]string{
				"sam":       {"ai", "none", "sam"},
				"sam-ai":    {"sam"},
				"sam-other": {"ai", "sam"},
				"":          {"ai", "none", "sam"},
			} {
				if got := w.visible(tok); !slices.Equal(got, want) {
					t.Errorf("%q lists %v, want %v", tok, got, want)
				}
				for label, id := range ids {
					code, _ := w.call(tok, "GET", "/items/"+id, "")
					if got := code == 200; got != slices.Contains(want, label) {
						t.Errorf("%q gets %s: %d", tok, label, code)
					}
				}
			}
		})
	}
}

// not_in is the Kleene not of in: a NULL owner is admitted directly (not_in [] is TRUE) and refused through an agent.
func TestViaNotIn(t *testing.T) {
	doc := tableJSON("", rowJSON("only-through-another", "allow", `{"all":[{"field":"$request.action","in":["get","list"]},{"field":"owner","not_in":{"ref":"$actor.via"}}]}`))
	w := newWorldWith(t, "memory", viaVerify)
	w.seed([]string{"sam", "sam"}, []string{`{"label":"ai","owner":"ai"}`, `{"label":"none"}`})
	checked(t, w.cat, "item", doc)
	w.install(doc)
	for tok, want := range map[string][]string{"sam": {"ai", "none"}, "sam-ai": {}, "sam-other": {"ai"}} {
		if got := w.visible(tok); !slices.Equal(got, want) {
			t.Errorf("%q lists %v, want %v", tok, got, want)
		}
	}
}

// The count at save binds $actor.via as a non-empty list, never NULL nor []: the deny row keeps its atom, as a list of one literal.
func TestViaWorstCountsTheList(t *testing.T) {
	count := func(doc string) int {
		n, _, err := decision.PlanOf(itemCatalogue(t), "item", []byte(doc)).Worst("get")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	one := tableJSON("", rowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`),
		rowJSON("not-x", "deny", `{"field":"owner","in":["x"]}`))
	if got, want := count(viaTrial), count(one); got != want || want == 0 {
		t.Errorf("the count of a get is %d nodes, want %d: the via atom folded away", got, want)
	}
}
