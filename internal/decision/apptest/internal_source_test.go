// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// A row that reads $request.internal is refused at save, as any unknown field is: the atom is gone (A1), the handler's name says it
// all and z0_ is core's alone; the same row on $request.handler is saved.
func TestARowOnRequestInternalIsRefusedAtSave(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	for name, c := range map[string]string{
		"an atom":      `{"field":"$request.internal","eq":true}`,
		"beside one":   `{"field":"$request.internal","eq":true},{"field":"$request.handler","eq":"flow"}`,
		"a reference":  `{"field":"flag","eq":{"ref":"$request.internal"}}`,
		"a deny row's": `{"field":"$request.internal","eq":true}`,
	} {
		effect := "allow"
		if name == "a deny row's" {
			effect = "deny"
		}
		if err := CheckOnly(cat, "item", TableJSON("", RowJSON("r", effect, c))); err == nil {
			t.Errorf("%s: a row on $request.internal was saved", name)
		}
	}
	Checked(t, cat, "item", TableJSON("", RowJSON("r", "allow", `{"field":"$request.handler","eq":"flow"}`)))
}

// A row on $request.handler names the handler whose api made the request: the evaluator and the compiled decision agree, a request through
// another handler and any other request are refused.
func TestARowOnRequestHandlerNamesTheHandler(t *testing.T) {
	t.Parallel()
	doc := TableJSON("", RowJSON("flow", "allow", `{"field":"$request.handler","eq":"flow"}`))
	list := TableJSON("", RowJSON("some", "allow", `{"field":"$request.handler","in":["flow","audit"]}`))
	via := func(h string) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindService, Handler: h}
	}
	for name, c := range map[string]struct {
		doc  string
		req  z0.Request
		want bool
	}{
		"eq, the named handler":      {doc, via("flow"), true},
		"eq, another handler":        {doc, via("other"), false},
		"eq, not through a handler":  {doc, via(""), false},
		"eq, a person":               {doc, mona, false},
		"in, the first":              {list, via("flow"), true},
		"in, the second":             {list, via("audit"), true},
		"in, another handler":        {list, via("other"), false},
		"in, not through a handler":  {list, via(""), false},
		"in, a person of that name?": {list, z0.Request{Resource: "item", Op: z0.OpGet, Actor: "flow", Kind: z0.KindPerson}, false},
	} {
		if got := srcAllow(t, c.doc, c.req, decision.Credential{}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A deny row on the handler is known to the request alone: it refuses that handler's request outright.
func TestADenyRowOnRequestHandlerRefusesThatHandlersRequestOutright(t *testing.T) {
	t.Parallel()
	c := decision.PlanOf(itemCatalogue(t), "item", []byte(TableJSON("",
		RowJSON("any", "allow", `{"field":"$request.action","in":["get","create"]}`), RowJSON("not_flow", "deny", `{"field":"$request.handler","eq":"flow"}`))))
	req := z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindService, Handler: "flow"}
	if !refuses(c, req) {
		t.Error("an enforced deny row on $request.handler does not refuse that handler's request")
	}
	req.Handler = "audit"
	if refuses(c, req) {
		t.Error("the deny row on the handler flow refuses the handler audit")
	}
}

// A cell may compare a record's field with $request.handler.
func TestARecordFieldCanBeComparedWithRequestHandler(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	d := Checked(t, cat, "item", TableJSON("", RowJSON("r", "allow", `{"field":"$request.action","eq":"get"},{"field":"owner","eq":{"ref":"$request.handler"}}`)))
	get := func(h string) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpGet, Kind: z0.KindService, Handler: h}
	}
	for name, c := range map[string]struct {
		req   z0.Request
		owner string
		want  bool
	}{"the handler owns it": {get("flow"), "flow", true}, "another owns it": {get("flow"), "other", false}, "no handler": {get(""), "flow", false}} {
		a, err := onTable(d).Eval(cat, nil, c.req, decision.Credential{}, map[string]any{"owner": c.owner})
		if err != nil || a.Allow != c.want {
			t.Errorf("%s: %v %v, want %v", name, a.Allow, err, c.want)
		}
	}
	d1, _, err1 := onPlan(decision.Compile(cat, cat.Resources["item"], d)).Decide(get("flow"), decision.Credential{})
	d2, _, err2 := onPlan(decision.Compile(cat, cat.Resources["item"], d)).Decide(get("other"), decision.Credential{})
	if err1 != nil || err2 != nil || reflect.DeepEqual(d1, d2) {
		t.Errorf("the compiled decision does not read $request.handler: %v %v", err1, err2)
	}
}

// refuses is whether the table denies the request outright: no row allows it, or a deny row fires on the request alone.
func refuses(c *decision.Plan, req z0.Request) bool {
	d, _, _ := onPlan(c).Decide(req, decision.Credential{})
	return !d.Allowed
}
