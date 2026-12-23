// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// setEnv is an environment whose request holds the set writers (nil: NULL) and the number n, and whose actor holds the id and the chain via.
func setEnv(writers, via any) Env {
	req := map[string]any{"n": 2}
	if writers != nil {
		req["writers"] = writers
	}
	act := map[string]any{"id": "u1"}
	if via != nil {
		act["via"] = via
	}
	return Env{At: at, Slots: map[string]Slot{
		Subject:   {Fields: FieldsOf(orders)},
		"request": {Rec: req, Fields: []Field{{Name: "writers", Kind: "[]string"}, {Name: "n", Kind: "int"}}},
		"actor":   {Rec: act, Fields: []Field{{Name: "id", Kind: "string"}, {Name: "via", Kind: "[]string"}}},
	}}
}

// tri is the constant a condition binds to, or false when it is not one.
func tri3(t *testing.T, doc string, e Env) (model.Tri, bool) {
	t.Helper()
	n, err := ParseNode([]byte(doc))
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	if err := n.Check(decl(e)); err != nil {
		t.Fatalf("%s: Check: %v", doc, err)
	}
	c, err := n.Bind(e)
	if err != nil {
		t.Fatalf("%s: Bind: %v", doc, err)
	}
	return model.ConstOf(c)
}

func setAtomDoc(field, op, v string) string {
	return `{"field":"` + field + `","` + op + `":` + v + `}`
}

func ofSet(ids ...string) string {
	b, _ := json.Marshal(append([]string{}, ids...)) // never null: no member is the empty set
	return `{"set":` + string(b) + `}`
}

// intersects is the OR of has over the members (Lean Intersects inter_true_iff, inter_false_iff, inter_is_any_has), and NULL when the set
// is NULL (inter_null_iff), on every set the request can hold.
func TestIntersectsIsTheOrOfHas(t *testing.T) {
	t.Parallel()
	sets := map[string]any{"null": nil, "empty": []string{}, "a": []string{"a"}, "ab": []string{"a", "b"}, "c": []string{"c"}, "cc": []string{"c", "c"}}
	for name, a := range sets {
		for _, b := range [][]string{{"a"}, {"a", "b"}, {"z"}, {"c", "z"}} {
			or := make([]string, len(b))
			for i, m := range b {
				or[i] = setAtomDoc("$request.writers", "has", `"`+m+`"`)
			}
			inter := setAtomDoc("$request.writers", "intersects", ofSet(b...))
			want, wantOK := tri3(t, `{"any":[`+strings.Join(or, ",")+`]}`, setEnv(a, nil))
			got, gotOK := tri3(t, inter, setEnv(a, nil))
			if !gotOK || !wantOK || got != want {
				t.Errorf("writers %s intersects %v: %v (%v), the OR of has gives %v", name, b, got, gotOK, want)
			}
			if name == "null" && got != model.TriUnknown {
				t.Errorf("a NULL set intersects %v: %v, want NULL", b, got)
			}
		}
	}
}

// An empty chain does not intersect itself, so `not (via intersects via)` says "no agent in between"; a request with no chain at all is the
// empty set, never a NULL, and no actor is a NULL (Lean empty_is_not_self_intersect; review L2).
func TestEmptyIsNotSelfIntersect(t *testing.T) {
	t.Parallel()
	self := setAtomDoc("$actor.via", "intersects", `{"ref":"$actor.via"}`)
	for name, tc := range map[string]struct {
		via  any
		want model.Tri
	}{
		"empty":     {[]string{}, model.TriFalse},
		"nil slice": {[]string(nil), model.TriFalse}, // a login: the Facts leave via a typed nil
		"one":       {[]string{"agent"}, model.TriTrue},
		"absent":    {nil, model.TriUnknown},
	} {
		if got, ok := tri3(t, self, setEnv(nil, tc.via)); !ok || got != tc.want {
			t.Errorf("%s: via intersects via is %v (%v), want %v", name, got, ok, tc.want)
		}
		if got, _ := tri3(t, `{"not":`+self+`}`, setEnv(nil, tc.via)); got != model.TriTrue-tc.want {
			t.Errorf("%s: not (via intersects via) is %v", name, got)
		}
	}
}

// The five comparisons and the four values, as sets: order and repeats never count; a NULL on either side is NULL (Lean subset_iff, eq_iff,
// eq_empty_iff, mem_union, mem_meet, mem_diff, size_twin, witness).
func TestSetTheoryWitness(t *testing.T) {
	t.Parallel()
	T, F, N := model.TriTrue, model.TriFalse, model.TriUnknown
	ab, a := []string{"a", "b"}, []string{"a"}
	for _, tc := range []struct {
		doc     string
		writers any
		want    model.Tri
	}{
		{setAtomDoc("$request.writers", "subset", ofSet("a", "b")), a, T},
		{setAtomDoc("$request.writers", "subset", ofSet("b", "c")), a, F},
		{setAtomDoc("$request.writers", "subset", ofSet("b")), []string{}, T}, // the empty set is within every set
		{setAtomDoc("$request.writers", "subset", ofSet()), nil, N},
		{setAtomDoc("$request.writers", "superset", ofSet("a")), ab, T},
		{setAtomDoc("$request.writers", "superset", ofSet("a", "b")), a, F},
		{setAtomDoc("$request.writers", "superset", ofSet()), a, T},
		{setAtomDoc("$request.writers", "eq", ofSet("b", "a", "a")), ab, T}, // order and repeats do not count
		{setAtomDoc("$request.writers", "eq", ofSet("a", "b")), []string{"b", "a", "a"}, T},
		{setAtomDoc("$request.writers", "eq", ofSet("a", "b")), a, F},
		{setAtomDoc("$request.writers", "eq", ofSet()), []string{}, T}, // eq [] is TRUE for a known empty set only
		{setAtomDoc("$request.writers", "eq", ofSet()), nil, N},
		{setAtomDoc("$request.writers", "eq", ofSet()), a, F},
		{setAtomDoc("$request.writers", "ne", ofSet("a", "b")), a, T},
		{setAtomDoc("$request.writers", "ne", ofSet("b", "a")), ab, F},
		{setAtomDoc("$request.writers", "ne", ofSet()), nil, N},
		{setAtomDoc("$request.writers", "eq", `{"union":[`+ofSet("a")+`,`+ofSet("b")+`]}`), ab, T},
		{setAtomDoc("$request.writers", "eq", `{"union":[`+ofSet("a")+`,`+ofSet("b")+`]}`), a, F},
		{setAtomDoc("$request.writers", "eq", `{"intersection":[`+ofSet("a", "b")+`,`+ofSet("b", "c")+`]}`), []string{"b"}, T},
		{setAtomDoc("$request.writers", "eq", `{"intersection":[`+ofSet("a")+`,`+ofSet("b")+`]}`), []string{}, T},
		{setAtomDoc("$request.writers", "eq", `{"difference":[`+ofSet("a", "b")+`,`+ofSet("b")+`]}`), a, T},
		{setAtomDoc("$request.writers", "eq", `{"difference":[`+ofSet("a", "b")+`,`+ofSet("a", "b")+`]}`), []string{}, T},
		// the members of a set are refs too, and a ref to a set is flattened into it
		{setAtomDoc("$request.writers", "eq", `{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}`), []string{"u1", "agent"}, T},
		{setAtomDoc("$request.writers", "intersects", `{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}`), []string{"agent"}, T},
		{setAtomDoc("$request.writers", "intersects", `{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}`), []string{"other"}, F},
	} {
		if got, ok := tri3(t, tc.doc, setEnv(tc.writers, []string{"agent"})); !ok || got != tc.want {
			t.Errorf("%s on writers %v: %v (%v), want %v", tc.doc, tc.writers, got, ok, tc.want)
		}
	}
	// a NULL member makes the whole value NULL: of a set, a union, a size (Lean same_sv, value_null_iff)
	for _, doc := range []string{
		setAtomDoc("$request.writers", "intersects", `{"set":["a",{"ref":"$actor.nope"}]}`), // unknown path: a fault, not a NULL (below)
	} {
		n, _ := ParseNode([]byte(doc))
		if err := n.Check(decl(setEnv(nil, nil))); err == nil {
			t.Errorf("%s: no fault for an unknown ref", doc)
		}
	}
	nullMember := Env{At: at, Slots: setEnv(nil, nil).Slots}
	nullMember.Slots["actor"] = Slot{Rec: map[string]any{"via": []string{"agent"}}, Fields: nullMember.Slots["actor"].Fields} // no id: a NULL
	for _, doc := range []string{
		setAtomDoc("$request.writers", "intersects", `{"set":["u1",{"ref":"$actor.id"}]}`),
		setAtomDoc("$request.writers", "intersects", `{"union":[`+ofSet("u1")+`,{"set":[{"ref":"$actor.id"}]}]}`),
		setAtomDoc("$request.writers", "intersects", `{"intersection":[`+ofSet("u1")+`,{"set":[{"ref":"$actor.id"}]}]}`),
		setAtomDoc("$request.writers", "intersects", `{"difference":[`+ofSet("u1")+`,{"set":[{"ref":"$actor.id"}]}]}`),
	} {
		e := nullMember
		e.Slots["request"] = Slot{Rec: map[string]any{"writers": []string{"u1"}}, Fields: e.Slots["request"].Fields}
		if got, ok := tri3(t, doc, e); !ok || got != N {
			t.Errorf("%s with a NULL member: %v (%v), want NULL", doc, got, ok)
		}
	}
	// size counts the distinct members (Lean size_twin, size_dups_breaks) and is NULL for a NULL set; it compares as a number
	for _, tc := range []struct {
		op, set string
		writers any
		want    model.Tri
	}{
		{"eq", `{"size":` + ofSet("a", "a", "b") + `}`, nil, T}, // n is 2, the set has two distinct members
		{"gte", `{"size":{"ref":"$request.writers"}}`, nil, N},
		{"gte", `{"size":{"ref":"$request.writers"}}`, []string{"a", "a"}, T}, // 2 >= 1, not >= 2 repeated
		{"gt", `{"size":{"ref":"$request.writers"}}`, []string{"a", "a"}, T},  // 2 > 1: a size counting repeats would say 2 > 2
		{"gte", `{"size":{"ref":"$request.writers"}}`, []string{}, T},
		{"lt", `{"size":{"ref":"$request.writers"}}`, []string{}, F},
	} {
		doc := setAtomDoc("$request.n", tc.op, tc.set)
		if got, ok := tri3(t, doc, setEnv(tc.writers, nil)); !ok || got != tc.want {
			t.Errorf("%s on writers %v: %v (%v), want %v", doc, tc.writers, got, ok, tc.want)
		}
	}
}

// The grammar writes and reads back: the canonical form of every set document parses to the same tree.
func TestSetGrammarRoundTrips(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		`{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"},"x"]}}`,
		`{"field":"created_via","subset":{"union":[{"set":[]},{"ref":"$actor.via"}]}}`,
		`{"field":"$old.proposed_via","superset":{"intersection":[{"set":["a"]},{"difference":[{"ref":"$request.writers"},{"set":["b"]}]}]}}`,
		`{"field":"$request.n","gte":{"size":{"ref":"$actor.via"}}}`,
		`{"not":{"field":"$actor.via","eq":{"set":[]}}}`,
		`{"field":"$actor.via","ne":{"ref":"$request.writers"}}`,
	} {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		canon, _ := json.Marshal(n)
		if string(canon) != doc {
			t.Errorf("%s is written as %s", doc, canon)
		}
		if again, err := ParseNode(canon); err != nil || !reflect.DeepEqual(again, n) {
			t.Errorf("%s does not parse back (%v)", canon, err)
		}
	}
}

// What a set document may not say, each at its pointer.
func TestSetFaults(t *testing.T) {
	t.Parallel()
	e := setEnv([]string{"a"}, []string{"b"})
	parse := func(doc string) []string {
		_, err := ParseNode([]byte(doc))
		return codes(err)
	}
	check := func(doc string) []string {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		return codes(n.Check(decl(e)))
	}
	for doc, want := range map[string][]string{
		`{"field":"a","intersects":{"union":[{"set":[]}]}}`:         {"/intersects/union wrong_type"},
		`{"field":"a","intersects":{"set":"a"}}`:                    {"/intersects/set wrong_type"},
		`{"field":"a","intersects":{"size":{"set":[]},"set":[]}}`:   {"/intersects value_not_scalar"},
		`{"field":"a","intersects":null}`:                           {"/intersects value_not_scalar"},
		`{"field":"a","intersects":[{"set":[]}]}`:                   {"/intersects value_not_scalar"},
		`{"field":"a","intersects":{"set":[null]}}`:                 {"/intersects/set/0 value_not_scalar"},
		`{"field":"a","intersects":{"set":[]},"subset":{"set":[]}}`: {" two_operators"},
		`{"field":"a","neq":1}`:                                     {"/neq unknown_key", " missing_operator"},
		`{"not":[{"field":"a","eq":1}]}`:                            {"/not wrong_type"},
	} {
		if got := parse(doc); !reflect.DeepEqual(got, want) {
			t.Errorf("parse %s: %q, want %q", doc, got, want)
		}
	}
	for doc, want := range map[string][]string{
		`{"field":"$request.writers","intersects":{"set":[1]}}`:                    {"/intersects/set/0 kind_mismatch"},
		`{"field":"$request.writers","intersects":{"set":[true]}}`:                 {"/intersects/set/0 kind_mismatch"},
		`{"field":"$request.writers","intersects":{"set":[{"ref":"$request.n"}]}}`: {"/intersects/set/0/ref kind_mismatch"},
		`{"field":"$request.writers","intersects":{"ref":"$actor.id"}}`:            {"/intersects/ref kind_mismatch"},
		`{"field":"$request.writers","intersects":"a"}`:                            {"/intersects kind_mismatch"},
		`{"field":"$request.writers","intersects":{"size":{"set":[]}}}`:            {"/intersects kind_mismatch"},
		`{"field":"$request.writers","intersects":{"union":[{"set":[]},"a"]}}`:     {"/intersects/union/1 kind_mismatch"},
		`{"field":"$request.n","intersects":{"set":[]}}`:                           {"/intersects kind_mismatch"},
		`{"field":"$request.n","gte":{"set":[]}}`:                                  {"/gte value_not_scalar"},
		`{"field":"$request.n","gte":{"union":[{"set":[]},{"set":[]}]}}`:           {"/gte value_not_scalar"},
		`{"field":"$request.writers","has":{"set":[]}}`:                            {"/has value_not_scalar"},
		`{"field":"$request.writers","intersects":{"ref":"$request.nope"}}`:        {"/intersects/ref/field unknown_path"},
		`{"field":"$request.writers","intersects":{"set":[{"ref":"$steps.s.x"}]}}`: {"/intersects/set/0/ref/field unknown_path"},
	} {
		got := check(doc)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("check %s: %q, want %q", doc, got, want)
		}
	}
	if got := check(`{"field":"$request.writers","intersects":{"set":[]}}`); got != nil {
		t.Errorf("the empty set is a set: %q", got)
	}
}

// A text read as a chain of ids (Q1): the record's String field holds ids split by ViaSep, in a scope that judges the record.
func TestAChainColumnIsASet(t *testing.T) {
	t.Parallel()
	e := setEnv(nil, []string{"agent"})
	sep := model.ViaSep
	for _, tc := range []struct {
		region string
		doc    string
		want   bool
	}{
		{"a" + sep + "agent", setAtomDoc("region", "intersects", `{"ref":"$actor.via"}`), true},
		{"a" + sep + "b", setAtomDoc("region", "intersects", `{"ref":"$actor.via"}`), false},
		{"", setAtomDoc("region", "intersects", `{"ref":"$actor.via"}`), false},                // the empty text is the empty set
		{"a" + sep + sep + "agent", setAtomDoc("region", "subset", ofSet("a", "agent")), true}, // an empty id is never a member
		{"", setAtomDoc("region", "eq", ofSet()), true},
		{"a" + sep + "a", setAtomDoc("region", "eq", ofSet("a")), true},
		{"a", `{"not":` + setAtomDoc("region", "intersects", ofSet("a")) + `}`, false},
		{"a", `{"not":` + setAtomDoc("region", "intersects", ofSet("z")) + `}`, true},
	} {
		got, err := judge(t, tc.doc, e, map[string]any{"region": tc.region})
		if err != nil || got != tc.want {
			t.Errorf("region %q, %s: %v (%v), want %v", tc.region, tc.doc, got, err, tc.want)
		}
	}
	// a NULL text is a NULL set: neither the atom nor its not holds
	for _, doc := range []string{setAtomDoc("region", "intersects", ofSet("a")), `{"not":` + setAtomDoc("region", "intersects", ofSet("a")) + `}`} {
		if got, err := judge(t, doc, e, map[string]any{"region": nil}); err != nil || got {
			t.Errorf("a NULL region, %s: %v (%v)", doc, got, err)
		}
	}
	// a field that is no text is no chain
	n, _ := ParseNode([]byte(setAtomDoc("count", "intersects", ofSet("a"))))
	wantFault(t, n.Check(decl(e)), "/intersects kind_mismatch")
}

// x in S and x not_in S take a set value: {x} intersects S, three-valued, so a NULL x, a NULL S or a NULL inside S makes the answer NULL, and
// a not_in of a NULL stays NULL (Lean M1 composition: x in {"union": [a, NULL]} is NULL). eq and ne of two sets are set equality, in the
// grammar's own names; the doc round-trips as written.
func TestSetValueUnderIn(t *testing.T) {
	t.Parallel()
	T, F, N := model.TriTrue, model.TriFalse, model.TriUnknown
	id := "$actor.id"
	union := `{"union":[{"ref":"$request.writers"},{"set":["u1"]}]}`
	diff := `{"difference":[{"set":["u1","b"]},{"ref":"$request.writers"}]}`
	for _, tc := range []struct {
		doc     string
		writers any
		want    model.Tri
	}{
		{setAtomDoc(id, "in", ofSet("u1", "x")), nil, T},
		{setAtomDoc(id, "in", ofSet("x")), nil, F},
		{setAtomDoc(id, "not_in", ofSet("x")), nil, T},
		{setAtomDoc(id, "not_in", ofSet("u1")), nil, F},
		{setAtomDoc(id, "in", ofSet()), nil, F},
		{setAtomDoc(id, "not_in", ofSet()), nil, T},
		{setAtomDoc(id, "in", union), []string{}, T},
		{setAtomDoc(id, "in", union), nil, N}, // a NULL operand poisons the union
		{setAtomDoc(id, "not_in", union), nil, N},
		{setAtomDoc(id, "in", diff), []string{"u1"}, F},
		{setAtomDoc(id, "in", diff), nil, N},
		{setAtomDoc(id, "in", `{"intersection":[{"ref":"$request.writers"},{"ref":"$actor.via"}]}`), []string{"a"}, F},
	} {
		if got, ok := tri3(t, tc.doc, setEnv(tc.writers, []string{"a"})); !ok || got != tc.want {
			t.Errorf("writers %v, %s: %v (%v), want %v", tc.writers, tc.doc, got, ok, tc.want)
		}
		n, _ := ParseNode([]byte(tc.doc))
		if out, _ := json.Marshal(n); string(out) != tc.doc {
			t.Errorf("%s is written back as %s", tc.doc, out)
		}
	}
	// the column of the record: not a constant, so the bind keeps it open
	n, _ := ParseNode([]byte(setAtomDoc("region", "in", ofSet("a"))))
	c, err := n.Bind(setEnv(nil, nil))
	if _, constant := model.ConstOf(c); err != nil || constant {
		t.Errorf("region in {set}: constant %v, %v", constant, err)
	}
	for doc, want := range map[string]string{
		setAtomDoc("$request.n", "in", ofSet("a")):                  "/field kind_mismatch",   // a number is no member of a set
		setAtomDoc("$request.writers", "in", ofSet("a")):            "/field kind_mismatch",   // a set is no element
		setAtomDoc(id, "in", `[`+ofSet("a")+`]`):                    "/in/0 value_not_scalar", // a set is the whole right side, never a member
		setAtomDoc(id, "not_in", `{"size":`+ofSet("a")+`}`):         "/not_in wrong_type",     // a size is a number
		setAtomDoc("$request.writers", "eq", `"a"`):                 "/eq kind_mismatch",      // an eq of a set takes a set
		setAtomDoc("$request.writers", "ne", `{"ref":"$actor.id"}`): "/ne/ref kind_mismatch",
	} {
		n, err := ParseNode([]byte(doc))
		if err == nil {
			err = n.Check(decl(setEnv(nil, nil)))
		}
		wantFault(t, err, want)
	}
}
