// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"errors"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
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
