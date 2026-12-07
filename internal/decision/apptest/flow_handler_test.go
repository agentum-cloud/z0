// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The flow-approval example lets the engine's own handler write the runs, the steps and the waits through its api (a row on
// $request.internal and $request.handler, for the actions of reading, creating and updating: no delete and no restore), so closed by default
// does not bury its bookkeeping, and lets nobody else write them: not another handler, not the engine's request of no handler, not a client of
// any kind. The evaluator and the compiled decision say the same. The resources are core's.
func TestTheShippedFlowTemplateLetsTheEnginesHandlerWriteItsOwnRows(t *testing.T) {
	b, err := os.ReadFile("testdata/tables/flow-approval.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		Resource string
		Table    json.RawMessage
	}
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	cat, err := appOf([]z0.Interface{Refund{}})
	if err != nil {
		t.Fatal(err)
	}
	engine := []string{fl.ResRun, fl.ResStep, fl.ResWait}
	tables := map[string]decision.Table{}
	for _, e := range entries {
		for _, r := range engine {
			if e.Resource == r {
				tables[r] = Checked(t, cat, r, string(e.Table))
			}
		}
	}
	via := func(res string, op z0.Op, handler string) z0.Request {
		return z0.Request{Resource: res, Op: op, Kind: z0.KindService, Internal: handler != "", Handler: handler}
	}
	person := func(res string, op z0.Op) z0.Request {
		return z0.Request{Resource: res, Op: op, Actor: "ann", Kind: z0.KindPerson}
	}
	for _, res := range engine {
		for name, c := range map[string]struct {
			req  z0.Request
			want bool
		}{
			"the engine's handler creates":    {via(res, z0.OpCreate, fl.HandlerName), true},
			"the engine's handler updates":    {via(res, z0.OpUpdate, fl.HandlerName), true},
			"the engine's handler reads":      {via(res, z0.OpGet, fl.HandlerName), true},
			"the engine's handler lists":      {via(res, z0.OpList, fl.HandlerName), true},
			"the engine's handler patches":    {via(res, z0.OpPatch, fl.HandlerName), true},
			"the engine's handler deletes":    {via(res, z0.OpDelete, fl.HandlerName), false},
			"the engine's handler restores":   {via(res, z0.OpRestore, fl.HandlerName), false},
			"another handler creates":         {via(res, z0.OpCreate, "other"), false},
			"the system outside a handler":    {via(res, z0.OpCreate, ""), false},
			"a person creates":                {person(res, z0.OpCreate), false},
			"a person reads":                  {person(res, z0.OpGet), true},
			"a person updates":                {person(res, z0.OpUpdate), false},
			"an internal request, no handler": {z0.Request{Resource: res, Op: z0.OpCreate, Kind: z0.KindService, Internal: true}, false},
		} {
			d := tables[res]
			a, err := onTable(d).Eval(cat, nil, c.req, decision.Credential{}, nil)
			if err != nil || a.Allow != c.want {
				t.Errorf("%s, %s: %v %v, want %v", res, name, a.Allow, err, c.want)
			}
			_, tr, err := onPlan(decision.Compile(cat, cat.Resources[res], d)).Decide(c.req, decision.Credential{})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(tr.Allow) > 0 && len(tr.Deny) == 0; got != c.want {
				t.Errorf("%s, %s: the compiled decision is %v, want %v", res, name, got, c.want)
			}
		}
	}
}
