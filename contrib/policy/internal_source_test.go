// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

const internalCols = `[
 {"key":"action","title":"Action","source":"$request","field":"action"},
 {"key":"internal","title":"Internal","source":"$request","field":"internal"},
 {"key":"handler","title":"Handler","source":"$request","field":"handler"}]`

// A row on $request.internal admits the engine's own request and nothing else; the evaluator and the compiled decision agree (srcAllow).
func TestARowOnRequestInternalAdmitsOnlyTheEnginesOwnRequest(t *testing.T) {
	doc := itemDoc(tableJSON("item", "t0", "", internalCols, rowJSON("engine", "allow", `"internal":{"eq":true}`)))
	deny := itemDoc(tableJSON("item", "t0", "", internalCols, rowJSON("any", "allow", `"action":{"in":["get","create"]}`), rowJSON("not_engine", "deny", `"internal":{"eq":true}`)))
	system := z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindSystem}
	internal := system
	internal.Internal = true
	for name, c := range map[string]struct {
		doc  string
		req  z0.Request
		want bool
	}{
		"allow row, the engine's":      {doc, internal, true},
		"allow row, the system":        {doc, system, false},
		"allow row, a person":          {doc, mona, false},
		"allow row, a visitor":         {doc, guest, false},
		"deny row, the engine's":       {deny, internal, false},
		"deny row, the same, not so":   {deny, system, true},
		"allow row, a person's create": {doc, z0.Request{Resource: "item", Op: z0.OpCreate, Actor: "mona", Kind: z0.KindPerson}, false},
	} {
		if got := srcAllow(t, c.doc, c.req, Credential{}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The search never tries an Internal request that z0 cannot send: a visitor, a person and an agent never come through a handler's api, nor
// does a request with no sign-in.
func TestAnInternalCandidateIsOnlyWhatAHandlerAPISends(t *testing.T) {
	for name, w := range map[string]wit{
		"a visitor":          {action: "get", internal: true, anonymous: true, writers: 1},
		"a person":           {action: "get", internal: true, kind: "person", actor: "u1", writers: 1},
		"an agent":           {action: "get", internal: true, kind: "agent", actor: "u1", writers: 1},
		"no sign-in":         {action: "get", internal: true, writers: 1},
		"a person, no actor": {action: "get", internal: true, kind: "person", writers: 1},
	} {
		if w.possible() {
			t.Errorf("%s through a handler's api is a request z0 never sends, and the search tries it", name)
		}
	}
	for name, w := range map[string]wit{
		"the system":       {action: "create", internal: true, kind: "system", writers: 1},
		"a service actor":  {action: "create", internal: true, kind: "service", actor: "u1", writers: 1},
		"an unknown actor": {action: "create", internal: true, kind: "unknown", actor: "u1", writers: 1},
	} {
		if !w.possible() {
			t.Errorf("%s through a handler's api is a request z0 sends, and the search refuses it", name)
		}
	}
}

// colsI is the columns of the widening tests with one on $request.internal in place of the second amount.
var colsI = strings.Replace(colsW, `{"key":"amount2","title":"A2","source":"record","field":"amount"}`, `{"key":"internal","title":"Internal","source":"$request","field":"internal"}`, 1)

func docI(rows ...string) string {
	return lintDoc(tbl("orders", "order", colsI, "["+strings.Join(rows, ",")+"]"))
}

// A change that adds a row for the engine's own requests widens, and its witness is an Internal request that z0 can send.
func TestCheckWidenARowForTheEnginesOwnRequestsIsAWidening(t *testing.T) {
	person := rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")
	engine := rowL("e", `{"action":{"eq":"get"},"internal":{"eq":true}}`, "allow")
	fs := checkW(t, docI(person, engine), docI(person))
	f := oneFinding(t, fs, "widens")
	if f.Witness["internal"] != true || f.Witness["anonymous"] == true || f.Witness["kind"] == "person" {
		t.Errorf("the witness is not a request through a handler's api: %v", f.Witness)
	}
	bearsOut(t, f, docI(person, engine), docI(person))
}

// A deny row on $request.internal is one the request alone decides: it refuses the engine's own request whatever its token, and no other.
func TestADenyRowOnRequestInternalRefusesTheEnginesRequestOutright(t *testing.T) {
	d, err := ParseDocument([]byte(itemDoc(tableJSON("item", "t0", "", internalCols,
		rowJSON("any", "allow", `"action":{"in":["get","create"]}`), rowJSON("not_engine", "deny", `"internal":{"eq":true}`)))))
	if err != nil {
		t.Fatal(err)
	}
	c := Compile(d, itemCatalogue(t), "")
	engine := z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindSystem, Internal: true}
	if !c.refuses("item", engine) {
		t.Error("an enforced deny row on $request.internal does not refuse the engine's request")
	}
	engine.Internal = false
	if c.refuses("item", engine) {
		t.Error("the deny row on $request.internal refuses a request that is not the engine's")
	}
}

// A cell may compare a record's field with $request.internal, in the evaluator and in the compiled decision.
func TestARecordFieldCanBeComparedWithRequestInternal(t *testing.T) {
	d, err := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("r", "allow", `"action":{"eq":"get"},"flag":{"eq":{"ref":"$request.internal"}}`)))))
	if err != nil {
		t.Fatal(err)
	}
	cat := itemCatalogue(t)
	get := z0.Request{Resource: "item", Op: z0.OpGet, Kind: z0.KindSystem}
	engine := get
	engine.Internal = true
	for name, c := range map[string]struct {
		req  z0.Request
		flag bool
		want bool
	}{"the engine's, a flagged record": {engine, true, true}, "the engine's, an unflagged one": {engine, false, false},
		"not the engine's, a flagged record": {get, true, false}, "not the engine's, an unflagged one": {get, false, true}} {
		a, err := d.EvalWith(cat, nil, c.req, Credential{}, map[string]any{"flag": c.flag})
		if err != nil || a.Allow != c.want {
			t.Errorf("%s: %v %v, want %v", name, a.Allow, err, c.want)
		}
	}
	// the compiled decision binds the reference: the two requests do not give the same filter
	d1, _, err1 := Compile(d, cat, "").DecideWith(engine, Credential{})
	d2, _, err2 := Compile(d, cat, "").DecideWith(get, Credential{})
	if err1 != nil || err2 != nil || reflect.DeepEqual(d1, d2) {
		t.Errorf("the compiled decision does not read $request.internal: %v %v %v", err1, err2, reflect.DeepEqual(d1, d2))
	}
}

// A row on $request.handler names the handler whose api made the request: the evaluator and the compiled decision agree, a request through
// another handler, an internal one that names none (never sent) and any other request are refused.
func TestARowOnRequestHandlerNamesTheHandler(t *testing.T) {
	doc := itemDoc(tableJSON("item", "t0", "", internalCols, rowJSON("flow", "allow", `"internal":{"eq":true},"handler":{"eq":"flow"}`)))
	list := itemDoc(tableJSON("item", "t0", "", internalCols, rowJSON("some", "allow", `"handler":{"in":["flow","audit"]}`)))
	via := func(h string) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindSystem, Internal: h != "", Handler: h}
	}
	for name, c := range map[string]struct {
		doc  string
		req  z0.Request
		want bool
	}{
		"eq, the named handler":      {doc, via("flow"), true},
		"eq, another handler":        {doc, via("other"), false},
		"eq, internal, no name":      {doc, z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindSystem, Internal: true}, false},
		"eq, not through a handler":  {doc, via(""), false},
		"eq, a person":               {doc, mona, false},
		"in, the first":              {list, via("flow"), true},
		"in, the second":             {list, via("audit"), true},
		"in, another handler":        {list, via("other"), false},
		"in, not through a handler":  {list, via(""), false},
		"in, a person of that name?": {list, z0.Request{Resource: "item", Op: z0.OpGet, Actor: "flow", Kind: z0.KindPerson}, false},
	} {
		if got := srcAllow(t, c.doc, c.req, Credential{}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A deny row on the handler is known to the request alone, as the internal one is: it refuses that handler's request outright.
func TestADenyRowOnRequestHandlerRefusesThatHandlersRequestOutright(t *testing.T) {
	d, err := ParseDocument([]byte(itemDoc(tableJSON("item", "t0", "", internalCols,
		rowJSON("any", "allow", `"action":{"in":["get","create"]}`), rowJSON("not_flow", "deny", `"handler":{"eq":"flow"}`)))))
	if err != nil {
		t.Fatal(err)
	}
	c := Compile(d, itemCatalogue(t), "")
	req := z0.Request{Resource: "item", Op: z0.OpCreate, Kind: z0.KindSystem, Internal: true, Handler: "flow"}
	if !c.refuses("item", req) {
		t.Error("an enforced deny row on $request.handler does not refuse that handler's request")
	}
	req.Handler = "audit"
	if c.refuses("item", req) {
		t.Error("the deny row on the handler flow refuses the handler audit")
	}
}

// A cell may compare a record's field with $request.handler.
func TestARecordFieldCanBeComparedWithRequestHandler(t *testing.T) {
	d, err := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("r", "allow", `"action":{"eq":"get"},"owner":{"eq":{"ref":"$request.handler"}}`)))))
	if err != nil {
		t.Fatal(err)
	}
	cat := itemCatalogue(t)
	get := func(h string) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpGet, Kind: z0.KindSystem, Internal: h != "", Handler: h}
	}
	for name, c := range map[string]struct {
		req   z0.Request
		owner string
		want  bool
	}{"the handler owns it": {get("flow"), "flow", true}, "another owns it": {get("flow"), "other", false}, "no handler": {get(""), "flow", false}} {
		a, err := d.EvalWith(cat, nil, c.req, Credential{}, map[string]any{"owner": c.owner})
		if err != nil || a.Allow != c.want {
			t.Errorf("%s: %v %v, want %v", name, a.Allow, err, c.want)
		}
	}
	d1, _, err1 := Compile(d, cat, "").DecideWith(get("flow"), Credential{})
	d2, _, err2 := Compile(d, cat, "").DecideWith(get("other"), Credential{})
	if err1 != nil || err2 != nil || reflect.DeepEqual(d1, d2) {
		t.Errorf("the compiled decision does not read $request.handler: %v %v", err1, err2)
	}
}

// A candidate that names a handler is an internal request, and one that does not is never refused for naming none.
func TestAHandlerCandidateIsAnInternalOne(t *testing.T) {
	if (&wit{action: "create", handler: "flow", kind: "system", writers: 1}).possible() {
		t.Error("a handler named by a request that is not internal is a request z0 never sends")
	}
	if !(&wit{action: "create", handler: "flow", internal: true, kind: "system", writers: 1}).possible() {
		t.Error("an internal request through the handler flow is one z0 sends")
	}
}

// A row for the handler flow widens a version that has none, and the witness names it and is internal.
func TestCheckWidenARowForOneHandlerIsAWidening(t *testing.T) {
	cols := strings.Replace(colsW, `{"key":"amount2","title":"A2","source":"record","field":"amount"}`, `{"key":"handler","title":"Handler","source":"$request","field":"handler"}`, 1)
	doc := func(rows ...string) string {
		return lintDoc(tbl("orders", "order", cols, "["+strings.Join(rows, ",")+"]"))
	}
	person := rowL("a", `{"action":{"eq":"get"},"kind":{"eq":"person"}}`, "allow")
	flow := rowL("e", `{"action":{"eq":"get"},"handler":{"eq":"flow"}}`, "allow")
	f := oneFinding(t, checkW(t, doc(person, flow), doc(person)), "widens")
	if f.Witness["handler"] != "flow" || f.Witness["internal"] != true {
		t.Errorf("the witness is not a request through the handler flow: %v", f.Witness)
	}
	bearsOut(t, f, doc(person, flow), doc(person))
}

// $request.handler is an open string: ne and not_in on it would say "every handler but this", which the check cannot list, so they are refused.
func TestARowOnRequestHandlerTakesNoNeOrNotIn(t *testing.T) {
	for _, cond := range []string{`"handler":{"ne":"flow"}`, `"handler":{"not_in":["flow"]}`} {
		doc := itemDoc(tableJSON("item", "t0", "", internalCols, rowJSON("r", "allow", cond)))
		d, err := ParseDocument([]byte(doc))
		if err == nil {
			err = d.Validate(itemCatalogue(t))
		}
		if err == nil {
			t.Errorf("%s: the document is accepted", cond)
		}
	}
}
