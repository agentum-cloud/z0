// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// The lock-out accounting reads $request.internal and $request.handler as a person present sends them: a deny row that refuses every request
// that is not internal refuses every confirmer (lock_out); a deny row on the flow handler refuses none of them (no finding); and a deny row on
// the internal mark alone refuses none either.
func TestTheLockOutReadsInternalAndHandlerAsAPersonSendsThem(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Setting{}}, WithScopes("settings:reveal", "settings:read", "settings:update"))
	if err != nil {
		t.Fatal(err)
	}
	_, b := exampleDoc(t, "settings-approval", "person-only")
	with := func(row map[string]any) Document {
		return edit(t, b, func(m map[string]any) {
			var rows any
			if err := json.Unmarshal([]byte(metaSettingsOne), &rows); err != nil {
				t.Fatal(err)
			}
			m["meta"] = rows
			for _, tb := range m["tables"].([]any) {
				tb := tb.(map[string]any)
				tb["columns"] = append(tb["columns"].([]any),
					map[string]any{"key": "internal", "title": "i", "source": "$request", "field": "internal"},
					map[string]any{"key": "handler", "title": "h", "source": "$request", "field": "handler"})
				tb["rows"] = append(tb["rows"].([]any), row)
			}
		})
	}
	people := []lifecycle.Present{person("bob"), person("ann")}
	for name, c := range map[string]struct {
		row  map[string]any
		want []string
	}{
		"deny what is not internal": {map[string]any{"key": "x", "title": "x", "effect": "deny", "when": map[string]any{"internal": map[string]any{"eq": false}}}, []string{"lock_out"}},
		"deny the flow handler":     {map[string]any{"key": "x", "title": "x", "effect": "deny", "when": map[string]any{"handler": map[string]any{"eq": "flow"}}}, nil},
		"deny what is internal":     {map[string]any{"key": "x", "title": "x", "effect": "deny", "when": map[string]any{"internal": map[string]any{"eq": true}}}, nil},
	} {
		d := with(c.row)
		if err := d.Validate(cat); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := denyLockOut(cat, d, people); !reflect.DeepEqual(codesOf(got), c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// $request.handler is a value for every request, "" for one through no handler, never NULL: a deny row on the flow handler does not fire for a
// person (an enforced deny row that cannot be decided refuses), neither in the evaluator nor in the compiled decision.
func TestADenyRowOnTheHandlerLeavesAPersonAlone(t *testing.T) {
	doc := itemDoc(tableJSON("item", "t0", "",
		rowJSON("any", "allow", `{"field":"$request.action","in":["get","create"]}`), rowJSON("not_flow", "deny", `{"field":"$request.handler","eq":"flow"}`)))
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	person := z0.Request{Resource: "item", Op: z0.OpCreate, Actor: "mona", Kind: z0.KindPerson}
	if !srcAllow(t, doc, person, Credential{}) {
		t.Error("evaluator: a deny row on the flow handler refuses a person")
	}
	if Compile(d, itemCatalogue(t), "").refuses("item", person) {
		t.Error("refuses: a deny row on the flow handler refuses a person outright")
	}
	flow := z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindSystem, Internal: true, Handler: "flow"}
	if srcAllow(t, doc, flow, Credential{}) {
		t.Error("evaluator: the deny row on the flow handler lets the flow handler through")
	}
}

// $request.handler is a string, "" when there is none, on both sides: the evaluator and the compiled decision answer alike for a deny row on
// it (eq and in) and for an allow row that compares a record's field with it, for a request through no handler, through "flow" and through
// another handler, with a record whose field is "" and one that has none.
func TestTheEvaluatorAndTheCompiledDecisionAgreeOnTheHandler(t *testing.T) {
	cat := itemCatalogue(t)
	compiled := func(doc string) (*Compiled, Document) {
		d, err := ParseDocument([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return Compile(d, cat, ""), d
	}
	via := func(h string) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpGet, Actor: "mona", Kind: z0.KindPerson, Internal: h != "", Handler: h}
	}
	if q := via("flow"); !q.Internal {
		t.Fatal("a request through a handler is Internal")
	}
	base := itemDoc(tableJSON("item", "t0", "", rowJSON("any", "allow", `{"field":"$request.action","in":["get"]}`)))
	baseC, _ := compiled(base)
	baseDec, _, err := baseC.DecideWith(via(""), Credential{})
	if err != nil {
		t.Fatal(err)
	}
	for name, deny := range map[string]string{"eq": `{"field":"$request.handler","eq":"flow"}`, "in": `{"field":"$request.handler","in":["flow","audit"]}`} {
		doc := itemDoc(tableJSON("item", "t0", "", rowJSON("any", "allow", `{"field":"$request.action","in":["get"]}`), rowJSON("deny", "deny", deny)))
		c, d := compiled(doc)
		for who, h := range map[string]string{"no handler": "", "flow": "flow", "another": "other"} {
			a, err := d.Eval(cat, nil, via(h), nil)
			if err != nil {
				t.Fatal(err)
			}
			dec, _, err := c.DecideWith(via(h), Credential{})
			if err != nil {
				t.Fatal(err)
			}
			allowed := !c.refuses("item", via(h)) && reflect.DeepEqual(dec, baseDec)
			if a.Allow != allowed || a.Allow != (h != "flow") {
				t.Errorf("deny %s, %s: the evaluator says %v, the compiled decision %v, want %v", name, who, a.Allow, allowed, h != "flow")
			}
		}
	}

	// a record's field compared with it: "" is no handler, so it matches no field, "" or absent, and the compiled decision drops the row
	ref := itemDoc(itemTable("t", rowJSON("mine", "allow", `{"field":"$request.action","in":["get"]},{"field":"owner","eq":{"ref":"$request.handler"}}`)))
	byName := itemDoc(itemTable("t", rowJSON("mine", "allow", `{"field":"$request.action","in":["get"]},{"field":"owner","eq":"flow"}`)))
	never := itemDoc(itemTable("t", rowJSON("never", "allow", `{"field":"$request.action","in":["delete"]}`)))
	refC, refD := compiled(ref)
	byNameC, _ := compiled(byName)
	neverC, _ := compiled(never)
	for _, rec := range []map[string]any{{"owner": ""}, {}, {"owner": "flow"}, {"owner": "other"}} {
		for who, h := range map[string]string{"no handler": "", "flow": "flow", "another": "other"} {
			a, err := refD.EvalWith(cat, nil, via(h), Credential{}, rec)
			if err != nil {
				t.Fatal(err)
			}
			if want := h != "" && rec["owner"] == h; a.Allow != want {
				t.Errorf("owner %v, %s: the evaluator says %v, want %v", rec["owner"], who, a.Allow, want)
			}
		}
	}
	for who, h := range map[string]string{"no handler": "", "flow": "flow", "another": "other"} {
		got, _, err := refC.DecideWith(via(h), Credential{})
		if err != nil {
			t.Fatal(err)
		}
		var want z0.Decision
		switch h {
		case "flow":
			want, _, _ = byNameC.DecideWith(via(h), Credential{})
		case "":
			want, _, _ = neverC.DecideWith(via(h), Credential{})
		default:
			continue // another handler: the row is for "other" then, the same shape as for "flow"
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the compiled decision of the reference is not the decision of the constant: %#v, want %#v", who, got, want)
		}
	}
}
