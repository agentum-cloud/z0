// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// A request reaches the engine with its instant (the handler takes it once); a zero one is a fault of the caller, refused, and never
// answered from the wall clock.
func TestAZeroInstantIsRefused(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	doc := TableJSON("", RowJSON("all", "allow", `{"field":"$request.action","ne":null}`))
	d := Checked(t, cat, "item", doc)
	req := z0.Request{Resource: "item", Op: z0.OpGet, Actor: "mona", Kind: z0.KindPerson}
	if _, err := Eval(d, cat, nil, req, decision.Credential{}, nil); !errors.Is(err, decision.ErrNoInstant) {
		t.Errorf("Eval with no At: %v, want ErrNoInstant", err)
	}
	p := decision.Compile(cat, cat.Resources["item"], d)
	if _, _, _, _, err := p.Gather(req, decision.Credential{}); !errors.Is(err, decision.ErrNoInstant) {
		t.Errorf("Gather with no At: %v, want ErrNoInstant", err)
	}
	if _, _, err := p.Decide(req, decision.Credential{}); !errors.Is(err, decision.ErrNoInstant) {
		t.Errorf("Decide with no At: %v, want ErrNoInstant", err)
	}
	req.At = stamp(req).At
	if a, err := Eval(d, cat, nil, req, decision.Credential{}, nil); err != nil || !a.Allow {
		t.Errorf("Eval with an At: %v %v", a, err)
	}
}

// Every now of a judgement is the instant of its request: that of an allow row, of a deny row and of an input, each asked of a record that parts
// them at that instant. The request is of a year far from the machine's clock, so a row that read a clock of its own gives another list.
func TestATableReadsOneInstantTheRequests(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	item := cat.Resources["item"]
	doc := Checked(t, cat, "item", TableJSON(`"inputs":[{"name":"edge","value":{"now":"-1h"}}],`,
		RowJSON("until-now", "allow", `{"field":"created_at","lte":{"now":"0s"}}`),
		RowJSON("too-old", "deny", `{"field":"created_at","lt":{"now":"-2h"}}`),
		RowJSON("at-the-edge", "deny", `{"field":"created_at","eq":{"ref":"$input.edge"}}`)))
	for _, year := range []int{2001, 2091} {
		at := time.Date(year, 2, 3, 4, 5, 6, 0, time.UTC)
		req := z0.Request{Resource: "item", Op: z0.OpList, Actor: "mona", Kind: z0.KindPerson, At: at}
		a, _, err := decision.Compile(cat, item, doc).Decide(req, decision.Credential{})
		if err != nil || !a.Allowed || a.All {
			t.Fatalf("%d: %+v %v", year, a, err)
		}
		var got []time.Duration
		for _, age := range []time.Duration{-time.Microsecond, 0, time.Hour - time.Microsecond, time.Hour, time.Hour + time.Microsecond, 2 * time.Hour, 2*time.Hour + time.Microsecond} {
			rec := model.Record{"id": "0f8fad5b-d9cb-469f-a165-70867728950e", "created_at": at.Add(-age).Format(time.RFC3339Nano)}
			listed, err := model.HoldsOn(item, nil, rec)(a.Scope)
			if err != nil {
				t.Fatal(err)
			}
			if listed {
				got = append(got, age)
			}
			req.Op = z0.OpGet // the reference judges the record in hand, by value
			if v, err := Eval(doc, cat, nil, req, decision.Credential{}, rec); err != nil || v.Allow != listed {
				t.Errorf("%d: a record %v old: the list has it %v, the get %v (%v)", year, age, listed, v.Allow, err)
			}
		}
		if want := []time.Duration{0, time.Hour - time.Microsecond, time.Hour + time.Microsecond, 2 * time.Hour}; !slices.Equal(got, want) {
			t.Errorf("%d: the records seen are %v old, want %v", year, got, want)
		}
	}
}
