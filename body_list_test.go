// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"strings"
	"testing"
)

// A CodeHolder declares a list of strings in a stored resource, which the start refuses; a CodeSheet declares it in an unstored one.
type CodeHolder struct{ Schema }

func (CodeHolder) Fields() []Field { return []Field{Strings("codes")} }

type CodeSheet struct{ Schema }

func (CodeSheet) Fields() []Field { return []Field{Strings("codes")} }
func (CodeSheet) Unstored() bool  { return true }

// A list of strings is for the Answer of a route (the recovery codes of a confirmed factor): its schema is an array of strings, a route
// that puts one in its Body is refused by the start, naming why (a request list has no size bound), and a stored resource has none.
func TestAStringsFieldIsAnAnswerOnly(t *testing.T) {
	t.Parallel()
	answer := Body{Strings("recovery_codes")}
	props, _ := answer.Schema()["properties"].(map[string]any)
	member, _ := props["recovery_codes"].(map[string]any)
	items, _ := member["items"].(map[string]any)
	if member["type"] != "array" || items["type"] != "string" {
		t.Errorf("the schema of the list is %v, want an array of strings", member)
	}
	if err := answer.Check(map[string]any{"recovery_codes": []any{"a", "b"}}); err != nil {
		t.Errorf("a list of texts: %v", err)
	}
	for name, v := range map[string]any{"a text": "a", "a number in it": []any{1}, "an object": map[string]any{}} {
		if err := answer.Check(map[string]any{"recovery_codes": v}); err == nil {
			t.Errorf("%s was taken as a list of texts", name)
		}
	}
	ok := text("x")
	route := func(b, a Body) Route {
		return Route{Method: "POST", Path: "/codes", ID: "codes", Public: true, Body: b, Answer: a, Handler: ok}
	}
	err := checkOf(routedPlugin(route(Body{Strings("codes")}, nil)))
	if err == nil || !strings.Contains(err.Error(), "a request list has no size bound") || !strings.Contains(err.Error(), "for an Answer only") || exitCode(err) != 2 {
		t.Errorf("a Strings field in a Body: %v (exit %d), want a setup error that names the bound", err, exitCode(err))
	}
	if err := checkOf(routedPlugin(route(Body{String("who").MaxLen(5)}, answer))); err != nil {
		t.Errorf("a Strings field in an Answer: %v", err)
	}
	if _, err := resources([]Interface{CodeHolder{}}); err == nil || !strings.Contains(err.Error(), "for a route's Answer") {
		t.Errorf("a Strings field of a stored resource: %v, want it refused", err)
	}
	if _, err := resources([]Interface{CodeSheet{}}); err != nil {
		t.Errorf("a Strings field of an unstored resource: %v", err)
	}
}

// Pick keeps the members a Body declares: Check of the whole refuses the others, which a form reader (RFC 6749 §3.2) ignores.
func TestBodyPick(t *testing.T) {
	t.Parallel()
	rec := map[string]any{"name": "abc", "kind": "b", "client_id": "x", "grant_type": "y"}
	got := testBody.Pick(rec)
	if want := map[string]any{"name": "abc", "kind": "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Pick = %v, want %v", got, want)
	}
	if len(rec) != 4 {
		t.Errorf("Pick changed rec: %v", rec)
	}
	if testBody.Check(rec) == nil || testBody.Check(got) != nil {
		t.Errorf("Check of the whole = %v, of the pick = %v: want the first refused and the second kept", testBody.Check(rec), testBody.Check(got))
	}
	if got := testBody.Pick(nil); len(got) != 0 {
		t.Errorf("Pick of nil = %v, want nothing", got)
	}
	if got := (Body{nil, String("a")}).Pick(map[string]any{"a": "1", "b": "2"}); !reflect.DeepEqual(got, map[string]any{"a": "1"}) {
		t.Errorf("Pick with a nil field = %v", got)
	}
}
