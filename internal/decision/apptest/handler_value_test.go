// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// $request.handler is a value for every request, "" for one through no handler, never NULL: a deny row on the flow handler does not fire for a
// person (an enforced deny row that cannot be decided refuses), neither in the evaluator nor in the compiled decision.
func TestADenyRowOnTheHandlerLeavesAPersonAlone(t *testing.T) {
	doc := TableJSON("",
		RowJSON("any", "allow", `{"field":"$request.action","in":["get","create"]}`), RowJSON("not_flow", "deny", `{"field":"$request.handler","eq":"flow"}`))
	person := z0.Request{Resource: "item", Op: z0.OpCreate, Actor: "mona", Kind: z0.KindPerson}
	if !srcAllow(t, doc, person, decision.Credential{}) {
		t.Error("evaluator: a deny row on the flow handler refuses a person")
	}
	if refuses(decision.PlanOf(itemCatalogue(t), "item", []byte(doc)), person) {
		t.Error("refuses: a deny row on the flow handler refuses a person outright")
	}
	flow := z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindService, Internal: true, Handler: "flow"}
	if srcAllow(t, doc, flow, decision.Credential{}) {
		t.Error("evaluator: the deny row on the flow handler lets the flow handler through")
	}
}

// $request.handler is a string, "" when there is none, on both sides: the evaluator and the compiled decision answer alike for a deny row on
// it (eq and in) and for an allow row that compares a record's field with it, for a request through no handler, through "flow" and through
// another handler, with a record whose field is "" and one that has none.
func TestTheEvaluatorAndTheCompiledDecisionAgreeOnTheHandler(t *testing.T) {
	cat := itemCatalogue(t)
	compiled := func(doc string) (*decision.Plan, decision.Table) {
		d := Checked(t, cat, "item", doc)
		return decision.Compile(cat, cat.Resources["item"], d), d
	}
	via := func(h string) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpGet, Actor: "mona", Kind: z0.KindPerson, Internal: h != "", Handler: h}
	}
	if q := via("flow"); !q.Internal {
		t.Fatal("a request through a handler is Internal")
	}
	base := TableJSON("", RowJSON("any", "allow", `{"field":"$request.action","in":["get"]}`))
	baseC, _ := compiled(base)
	baseDec, _, err := onPlan(baseC).Decide(via(""), decision.Credential{})
	if err != nil {
		t.Fatal(err)
	}
	for name, deny := range map[string]string{"eq": `{"field":"$request.handler","eq":"flow"}`, "in": `{"field":"$request.handler","in":["flow","audit"]}`} {
		doc := TableJSON("", RowJSON("any", "allow", `{"field":"$request.action","in":["get"]}`), RowJSON("deny", "deny", deny))
		c, d := compiled(doc)
		for who, h := range map[string]string{"no handler": "", "flow": "flow", "another": "other"} {
			a, err := onTable(d).Eval(cat, nil, via(h), decision.Credential{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			dec, _, err := onPlan(c).Decide( via(h), decision.Credential{})
			if err != nil {
				t.Fatal(err)
			}
			allowed := !refuses(c, via(h)) && reflect.DeepEqual(dec, baseDec)
			if a.Allow != allowed || a.Allow != (h != "flow") {
				t.Errorf("deny %s, %s: the evaluator says %v, the compiled decision %v, want %v", name, who, a.Allow, allowed, h != "flow")
			}
		}
	}

	// a record's field compared with it: "" is no handler, so it matches no field, "" or absent, and the compiled decision drops the row
	ref := TableJSON("", RowJSON("mine", "allow", `{"field":"$request.action","in":["get"]},{"field":"owner","eq":{"ref":"$request.handler"}}`))
	byName := TableJSON("", RowJSON("mine", "allow", `{"field":"$request.action","in":["get"]},{"field":"owner","eq":"flow"}`))
	never := TableJSON("", RowJSON("never", "allow", `{"field":"$request.action","in":["delete"]}`))
	refC, refD := compiled(ref)
	byNameC, _ := compiled(byName)
	neverC, _ := compiled(never)
	for _, rec := range []map[string]any{{"owner": ""}, {}, {"owner": "flow"}, {"owner": "other"}} {
		for who, h := range map[string]string{"no handler": "", "flow": "flow", "another": "other"} {
			a, err := onTable(refD).Eval(cat, nil, via(h), decision.Credential{}, rec)
			if err != nil {
				t.Fatal(err)
			}
			if want := h != "" && rec["owner"] == h; a.Allow != want {
				t.Errorf("owner %v, %s: the evaluator says %v, want %v", rec["owner"], who, a.Allow, want)
			}
		}
	}
	for who, h := range map[string]string{"no handler": "", "flow": "flow", "another": "other"} {
		got, _, err := onPlan(refC).Decide(via(h), decision.Credential{})
		if err != nil {
			t.Fatal(err)
		}
		var want decision.Answer
		switch h {
		case "flow":
			want, _, _ = onPlan(byNameC).Decide(via(h), decision.Credential{})
		case "":
			want, _, _ = onPlan(neverC).Decide(via(h), decision.Credential{})
		default:
			continue // another handler: the row is for "other" then, the same shape as for "flow"
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the compiled decision of the reference is not the decision of the constant: %#v, want %#v", who, got, want)
		}
	}
}
