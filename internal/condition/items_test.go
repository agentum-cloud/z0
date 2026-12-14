// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

const (
	idA = "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c"
	idB = "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6d"
)

func strs(typ string, texts ...string) Value {
	v := Value{Kind: Items, Typ: typ}
	for _, s := range texts {
		v.Args = append(v.Args, Value{Kind: Literal, Text: s, Str: true, Typ: typ})
	}
	return v
}

// A list of literals is the value of an input as an evaluate gives it: an in reads its members as constants, an empty one is FALSE for in
// and TRUE for not_in (no NULL), and InputKinds names what each input computes, the list's members and a typed literal included.
func TestAListOfLiteralsIsAnInput(t *testing.T) {
	t.Parallel()
	inputs := []Input{
		{Name: "names", Value: strs("ref", idA, idB)},
		{Name: "none", Value: strs("ref")},
		{Name: "when", Value: Value{Kind: Literal, Text: "2026-01-02T03:04:05Z", Str: true, Typ: "time"}},
		{Name: "n", Value: Value{Kind: Literal, Text: "5", Typ: "int"}},
	}
	env := listEnv(inputs)
	bind := func(doc string) model.Cond {
		t.Helper()
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		c, err := n.Bind(env)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if got, want := bind(`{"field":"folder_id","in":{"ref":"$input.names"}}`), model.CondIn("folder_id", idA, idB); !reflect.DeepEqual(got, want) {
		t.Errorf("in the list: %+v, want %+v", got, want)
	}
	for doc, want := range map[string]model.Tri{
		`{"field":"folder_id","in":{"ref":"$input.none"}}`:     model.TriFalse,
		`{"field":"folder_id","not_in":{"ref":"$input.none"}}`: model.TriTrue,
	} {
		if got, ok := model.ConstOf(bind(doc)); !ok || got != want {
			t.Errorf("%s: %v %v, want %v", doc, got, ok, want)
		}
	}
	kinds, err := InputKinds(map[string][]Field{Subject: env.Slots[Subject].Fields}, inputs)
	if want := map[string]string{"names": "[]ref", "none": "[]ref", "when": "time", "n": "decimal"}; err != nil || !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds: %v %v, want %v", kinds, err, want)
	}
	// a member that is not a value of the kind, and a list of two kinds, are faults of the inputs
	bad := []Input{{Name: "x", Value: Value{Kind: Items, Typ: "time", Args: []Value{{Kind: Literal, Text: "no", Str: true, Typ: "time"}}}}}
	if _, err := InputKinds(nil, bad); err == nil {
		t.Error("a member that is no time")
	}
	mixed := []Input{{Name: "x", Value: Value{Kind: Items, Args: []Value{{Kind: Literal, Text: "a", Str: true}, {Kind: Literal, Text: "1"}}}}}
	if _, err := InputKinds(nil, mixed); err == nil {
		t.Error("a list of a string and a number")
	}
}
