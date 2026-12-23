// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A not is Kleene's NOT (Lean Cond3 neg_sound, not_two_valued_opens): TRUE and FALSE swap, NULL stays NULL, so an allow row that waits on a
// NULL fact closes and a deny row on it fires. A constant folds at bind; a not of a record's comparison is kept as a node.
func TestNotIsKleene(t *testing.T) {
	t.Parallel()
	decl := []Field{{Name: "kind", Kind: "string"}, {Name: "none", Kind: "string"}}
	env := Env{At: time.Unix(0, 0), Slots: map[string]Slot{
		Subject:   {Fields: []Field{{Name: "amount", Kind: "int"}}},
		"request": {Fields: decl, Rec: map[string]any{"kind": "agent"}},
		"actor":   {Fields: decl, Rec: map[string]any{}},
	}}
	yes, no, null := model.CondAll(), model.CondAny(), model.CondTri(model.TriUnknown)
	amount := model.CondCmp("amount", model.Gt, json.Number("1"))
	const row = `{"field":"amount","gt":1}`
	atom := func(f, op, v string) string { return `{"field":"` + f + `","` + op + `":` + v + `}` }
	T, F, N := atom("$request.kind", "eq", `"agent"`), atom("$request.kind", "ne", `"agent"`), atom("$request.none", "eq", `"x"`)
	not := func(c string) string { return `{"not":` + c + `}` }
	all, anyOf := func(cs ...string) string { return `{"all":[` + strings.Join(cs, ",") + `]}` }, func(cs ...string) string { return `{"any":[` + strings.Join(cs, ",") + `]}` }
	for doc, want := range map[string]model.Cond{
		not(T):                       no, // TRUE <-> FALSE
		not(F):                       yes,
		not(N):                       null, // NULL stays NULL
		not(not(T)):                  yes,
		not(not(N)):                  null,
		not(all(N, F)):               yes, // all[NULL, FALSE] is FALSE
		not(all(N, T)):               null,
		not(anyOf(N, T)):             no,
		not(anyOf(N, F)):             null,
		anyOf(N, not(N)):             null, // Kleene: NULL or NULL is NULL, not TRUE (no excluded middle)
		all(N, not(N)):               null,
		not(row):                     model.CondNot(amount), // a comparison of the record stays a node
		not(not(row)):                model.CondNot(model.CondNot(amount)),
		all(T, not(row)):             model.CondAll(model.CondNot(amount)),
		anyOf(F, not(row)):           model.CondAny(model.CondNot(amount)),
		not(all(T, row)):             model.CondNot(model.CondAll(amount)),
		not(anyOf(N, row)):           model.CondNot(model.CondAny(null, amount)),
		all(not(anyOf(T, row)), row): no,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		canon, _ := json.Marshal(n)
		if again, err := ParseNode(canon); err != nil || !reflect.DeepEqual(again, n) {
			t.Errorf("%s: the canonical form %s does not parse back (%v)", doc, canon, err)
		}
		if err := n.Check(map[string][]Field{Subject: env.Slots[Subject].Fields, "request": decl, "actor": decl}); err != nil {
			t.Fatalf("%s: Check: %v", doc, err)
		}
		if got, err := n.Bind(env); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s binds %+v (%v), want %+v", doc, got, err, want)
		}
	}
	// the worst case of a save keeps the NULLs of a group, so a not of a group of NULLs is a node there and a constant in a request
	worst := env
	worst.Worst = true
	for doc, want := range map[string]model.Cond{
		not(anyOf(N, N)): model.CondNot(model.CondAny(null, null)),
		not(N):           null,
	} {
		n, _ := ParseNode([]byte(doc))
		if got, err := n.Bind(worst); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("worst %s binds %+v (%v), want %+v", doc, got, err, want)
		}
	}
	// a fault of the condition under a not is at its pointer
	n, _ := ParseNode([]byte(not(atom("$request.nope", "eq", `"a"`))))
	if err := n.Check(map[string][]Field{Subject: env.Slots[Subject].Fields, "request": decl, "actor": decl}); err == nil || faultsOf(err)[0].ptr != "/not/field" {
		t.Errorf("a fault under a not: %v", err)
	}
}

// A not of a row compiles into the three-valued conditions of the Plan and never wraps an Unless (the lead's ruling on 18.20, with
// model.TestNotNeverWrapsAnUnless): the grammar has no Unless, so the scope of any bound row has a Not and no Unless in it.
func TestNotNeverReachesTheScopeRule(t *testing.T) {
	t.Parallel()
	e := env(map[string]any{"region": "eu"}, map[string]any{"amount": "5"}, nil)
	var walk func(ws []model.Where, nots, unless *int)
	walk = func(ws []model.Where, nots, unless *int) {
		for _, w := range ws {
			switch w.Cmp {
			case model.Not:
				*nots++
			case model.Unless:
				*unless++
			}
			walk(w.Sub, nots, unless)
		}
	}
	for _, doc := range []string{
		`{"not":{"field":"count","gt":1}}`,
		`{"all":[{"not":{"any":[{"field":"count","gt":1},{"not":{"field":"flag","eq":true}}]}},{"field":"count","lt":9}]}`,
		`{"any":[{"not":{"all":[{"field":"count","gt":1},{"field":"flag","eq":null}]}},{"field":"count","eq":2}]}`,
		`{"not":{"field":"region","intersects":{"set":["a"]}}}`,
		`{"all":[{"not":{"field":"region","eq":{"set":[{"ref":"$actor.id"}]}}},{"field":"count","gte":1}]}`,
	} {
		e.Slots["actor"] = Slot{Fields: append([]Field{{Name: "id", Kind: "string"}}, FieldsOf(orders)...), Rec: map[string]any{"id": "u1"}}
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		c, err := n.Bind(e)
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		ws, err := orders.Scope([]model.Cond{c})
		if err != nil {
			t.Fatalf("%s: Scope: %v", doc, err)
		}
		var nots, unless int
		walk(ws, &nots, &unless)
		if nots == 0 || unless != 0 {
			t.Errorf("%s: its scope has %d Not and %d Unless", doc, nots, unless)
		}
	}
}
