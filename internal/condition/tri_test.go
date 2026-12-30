// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// An atom on $request or $actor folds at bind (Cond3 fold_sound, fold_closed): TRUE is an All of none, FALSE an Any of none, NULL the
// Null node, and all and any simplify as Kleene's logic does. has and lacks follow Cond3 hasV and lacksV.
func TestFoldSoundAndClosed(t *testing.T) {
	t.Parallel()
	decl := []Field{
		{Name: "kind", Kind: "string"}, {Name: "none", Kind: "string"}, {Name: "n", Kind: "int"},
		{Name: "writers", Kind: "[]string"}, {Name: "empty", Kind: "[]string"}, {Name: "gone", Kind: "[]string"},
		{Name: "id", Kind: "string"},
	}
	env := Env{At: time.Unix(0, 0), Slots: map[string]Slot{
		Subject:   {Fields: []Field{{Name: "amount", Kind: "int"}}},
		"request": {Fields: decl, Rec: map[string]any{"kind": "agent", "n": json.Number("5"), "writers": []string{"a", "b"}, "empty": []any{}}},
		"actor":   {Fields: decl, Rec: map[string]any{"id": "a"}},
		"record":  {Fields: decl, Rec: map[string]any{"id": "a"}}, // a record in hand: $record.f folds as $actor.f does
	}}
	yes, no, null := model.CondAll(), model.CondAny(), model.CondTri(model.TriUnknown)
	amount := model.CondCmp("amount", model.Gt, json.Number("1"))
	const row = `{"field":"amount","gt":1}`
	atom := func(f, op, v string) string { return `{"field":"` + f + `","` + op + `":` + v + `}` }
	T, F, N := atom("$request.kind", "eq", `"agent"`), atom("$request.kind", "ne", `"agent"`), atom("$request.none", "eq", `"x"`)
	for doc, want := range map[string]model.Cond{
		T: yes, F: no, N: null,
		atom("$record.id", "eq", `{"ref":"$actor.id"}`):          yes,
		atom("$record.none", "eq", `"x"`):                        null,
		atom("$request.none", "eq", "null"):                      yes,
		atom("$request.none", "ne", "null"):                      no,
		atom("$request.kind", "ne", "null"):                      yes,
		atom("$request.n", "lt", "9"):                            yes,
		atom("$request.n", "not_in", `[1, {"ref":"$actor.n"}]`):  null,
		atom("$request.kind", "in", `["person","agent"]`):        yes,
		atom("$request.writers", "has", `{"ref":"$actor.id"}`):   yes,
		atom("$request.writers", "lacks", `{"ref":"$actor.id"}`): no,
		atom("$request.writers", "has", `"c"`):                   no,
		atom("$request.writers", "has", `{"ref":"$actor.none"}`): null,
		atom("$request.empty", "has", `{"ref":"$actor.none"}`):   no,
		atom("$request.empty", "lacks", `{"ref":"$actor.none"}`): yes,
		atom("$request.gone", "has", `"a"`):                      null,
		atom("$request.gone", "lacks", `"a"`):                    null,
		atom("amount", "eq", "null"):                             model.CondCmp("amount", model.IsNull, nil),
		atom("amount", "ne", "null"):                             model.CondCmp("amount", model.NotNull, nil),
		atom("amount", "gt", `{"ref":"$actor.n"}`):               null,
		`{"all":[` + T + `,` + row + `]}`:                        model.CondAll(amount),
		`{"all":[` + F + `,` + row + `]}`:                        no,
		`{"all":[` + N + `,` + row + `]}`:                        model.CondAll(null, amount),
		`{"all":[` + N + `,` + T + `]}`:                          null,
		`{"all":[` + N + `,` + F + `]}`:                          no,
		`{"any":[` + T + `,` + row + `]}`:                        yes,
		`{"any":[` + F + `,` + row + `]}`:                        model.CondAny(amount),
		`{"any":[` + N + `,` + F + `]}`:                          null,
		`{"any":[` + F + `,` + F + `]}`:                          no,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		canon, _ := json.Marshal(n)
		if again, err := ParseNode(canon); err != nil || !reflect.DeepEqual(again, n) {
			t.Errorf("%s: the canonical form %s does not parse back (%v)", doc, canon, err)
		}
		if err := n.Check(map[string][]Field{Subject: env.Slots[Subject].Fields, "request": decl, "actor": decl, "record": decl}); err != nil {
			t.Fatalf("%s: Check: %v", doc, err)
		}
		if got, err := n.Bind(env); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s binds %+v (%v), want %+v", doc, got, err, want)
		}
	}
	for doc, code := range map[string]string{
		atom("amount", "has", "1"):                         FaultKindMismatch, // no record field is a set
		atom("$request.kind", "has", `"a"`):                FaultKindMismatch,
		atom("$request.writers", "eq", `"a"`):              FaultKindMismatch,
		atom("$request.kind", "gt", `"a"`):                 FaultKindMismatch,
		atom("$request.nope", "eq", `"a"`):                 FaultUnknownPath,
		atom("amount", "eq", `{"ref":"$request.writers"}`): FaultKindMismatch,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		err = n.Check(map[string][]Field{Subject: env.Slots[Subject].Fields, "request": decl, "actor": decl})
		if e, ok := err.(*Error); !ok || e.Faults[0].Code != code {
			t.Errorf("%s: %v, want %s", doc, err, code)
		}
	}
	for _, bad := range []string{atom("$trigger.x", "eq", "1"), atom("$actor", "eq", "1"), atom("amount", "in", "[null]"), atom("amount", "lt", "null")} {
		if _, err := ParseNode([]byte(bad)); err == nil {
			t.Errorf("%s parsed", bad)
		}
	}
}

// Literal null is a presence test. A reference that resolves to null remains a comparison.
// Law: Cond3.fold_sound
func TestThreeValuesIncludingAbsentOperands(t *testing.T) {
	t.Parallel()
	yes, no, unk := model.TriTrue, model.TriFalse, model.TriUnknown
	fields := []Field{{Name: "n", Kind: "int"}, {Name: "b", Kind: "int"}}
	n := `{"field":"$request.n","ne":null}`
	f := `{"field":"$request.n","eq":null}`
	u := `{"field":"$request.n","ne":{"ref":"$request.b"}}`
	bb := `{"field":"$request.b","eq":{"ref":"$request.b"}}`
	rows := []string{n, f, u}
	all := [3][3]model.Tri{{yes, no, unk}, {no, no, no}, {unk, no, unk}}
	anyOf := [3][3]model.Tri{{yes, yes, yes}, {yes, no, unk}, {yes, unk, unk}}
	for _, rec := range []map[string]any{{"n": json.Number("5"), "b": nil}, {"n": json.Number("5")}} {
		env := Env{At: time.Unix(1, 0), Slots: map[string]Slot{"request": {Fields: fields, Rec: rec}}}
		check := func(doc string, want model.Tri) {
			t.Helper()
			if tri, closed := tri3(t, doc, env); !closed || tri != want {
				t.Fatalf("%s gives %v (closed %v), want %v", doc, tri, closed, want)
			}
		}
		check(bb, unk)
		check(`{"not":`+bb+`}`, unk)
		for i, a := range rows {
			check(a, [3]model.Tri{yes, no, unk}[i])
			check(`{"not":`+a+`}`, [3]model.Tri{no, yes, unk}[i])
			for j, b := range rows {
				check(`{"all":[`+a+","+b+`]}`, all[i][j])
				check(`{"any":[`+a+","+b+`]}`, anyOf[i][j])
			}
		}
	}
}

// At a table $input is a sequence of named inputs. In a flow it is a slot.
// Bind has always preferred an explicit slot to a same-named input.
func TestTheInputSlotIsTheLocalScope(t *testing.T) {
	t.Parallel()
	term, err := ParseValue([]byte(`{"+":[{"ref":"$input.qty"},1]}`))
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := ParseInputs([]byte(`[{"name":"qty","value":2}]`))
	if err != nil {
		t.Fatal(err)
	}
	slots := map[string]Slot{"input": {Fields: []Field{{Name: "qty", Kind: "int"}}, Rec: map[string]any{"qty": json.Number("7")}}}
	for _, tc := range []struct {
		name string
		env  Env
		want string
	}{
		{"table", Env{Inputs: inputs}, "3"},
		{"flow", Env{Slots: slots}, "8"},
		{"both", Env{Slots: slots, Inputs: inputs}, "8"},
	} {
		tc.env.At = time.Unix(42, 0)
		x, _, err := term.Bind(tc.env)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(tc.name, x.Value)
		if fmt.Sprint(x.Value) != tc.want {
			t.Errorf("%s: got %v, want %s", tc.name, x.Value, tc.want)
		}
	}
}
