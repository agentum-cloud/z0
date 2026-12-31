// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// the four-eyes shape: the ids of the requester and of the agents behind them against every id that wrote the record.
const (
	myIDs    = `{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}`
	byWriter = `{"field":"$request.writers","intersects":` + myIDs + `}`
	onPay    = `{"field":"$request.action","eq":"pay"}`
)

// bothEvaluators asks the request of both evaluators of the table d (the reference Eval and the compiled plan) and fails when they differ; it
// returns the answer, the rows that decided.
func bothEvaluators(t *testing.T, cat decision.App, d decision.Table, c *decision.Plan, name string, r z0.Request) (allow bool, rows []string) {
	t.Helper()
	a, err := onTable(d).Eval(cat, nil, r, decision.Credential{}, nil)
	_, tr, err2 := onPlan(c).Decide(r, decision.Credential{})
	if err != nil || err2 != nil {
		t.Fatalf("%s: %v %v", name, err, err2)
	}
	if got := len(tr.Deny) == 0 && len(tr.Allow) > 0; got != a.Allow {
		t.Fatalf("%s: Eval allows %v (%v), the plan %v (allow %v deny %v)", name, a.Allow, a.Rows, got, tr.Allow, tr.Deny)
	}
	return a.Allow, a.Rows
}

func pay(actor, via string, writers ...z0.Author) z0.Request {
	return z0.Request{Resource: "order", Op: z0.OpUpdate, Action: "pay", Actor: actor, Via: via, Kind: z0.KindPerson, Writers: writers}
}

// A NULL set fires a deny row and closes an allow row, on both evaluators: no recorded writer, no requester (Lean inter_null_iff, null_fires).
// `not intersects` is the disjoint test and NULL stays NULL under it, so it closes an allow row too.
func TestIntersectsNullFires(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	deny := Checked(t, cat, "order", TableJSON("", RowJSON("ok", "allow", `{"field":"$request.action","in":["pay","get"]}`), RowJSON("self", "deny", onPay+","+byWriter)))
	only := Checked(t, cat, "order", TableJSON("", RowJSON("others", "allow", onPay+`,{"not":`+byWriter+`}`)))
	dp, op := decision.Compile(cat, cat.Resources["order"], deny), decision.Compile(cat, cat.Resources["order"], only)
	clara, mona := z0.Author{Actor: "clara"}, z0.Author{Actor: "mona"}
	for _, tc := range []struct {
		name    string
		req     z0.Request
		denyAll bool // the deny table allows
		onlyAll bool // the allow-when-disjoint table allows
	}{
		{"no recorded writer", pay("mona", ""), false, false},
		{"no requester", z0.Request{Resource: "order", Op: z0.OpUpdate, Action: "pay", Writers: []z0.Author{clara}}, false, false},
		{"another wrote it", pay("mona", "", clara), true, true},
		{"the requester wrote it", pay("mona", "", mona), false, false},
		{"the requester and another", pay("mona", "", clara, mona), false, false},
	} {
		if a, _ := bothEvaluators(t, cat, deny, dp, "deny, "+tc.name, tc.req); a != tc.denyAll {
			t.Errorf("deny row, %s: allowed %v, want %v", tc.name, a, tc.denyAll)
		}
		if a, _ := bothEvaluators(t, cat, only, op, "allow, "+tc.name, tc.req); a != tc.onlyAll {
			t.Errorf("allow row on disjoint, %s: allowed %v, want %v", tc.name, a, tc.onlyAll)
		}
	}
}

// Four eyes through a chain (Lean no_laundering, four_eyes_admits_other, joined_misses_middle, endpoints_miss_middle): the ids of
// the requester and every agent behind them against every id of every writer's chain. An agent at the start, the middle or the end of the
// writer's chain, or of the approver's, is refused; a stranger is not.
func TestFourEyesThroughAChain(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	d := Checked(t, cat, "order", TableJSON("", RowJSON("ok", "allow", `{"field":"$request.action","in":["pay","get"]}`), RowJSON("self", "deny", onPay+","+byWriter)))
	c := decision.Compile(cat, cat.Resources["order"], d)
	const sep = "\x1e"
	wrote := z0.Author{Actor: "clara", Via: "a1" + sep + "mid" + sep + "z1"} // a run's chain: the agents and the person it acted for
	for name, tc := range map[string]struct {
		req  z0.Request
		want bool
	}{
		"the writer":                                {pay("clara", "", wrote), false},
		"the start of the writer chain":             {pay("a1", "", wrote), false},
		"the middle of the chain":                   {pay("mid", "", wrote), false},
		"the end of the chain":                      {pay("z1", "", wrote), false},
		"the approver's chain starts at the writer": {pay("pat", "clara"+sep+"q", wrote), false},
		"the approver's chain meets a middle agent": {pay("pat", "q"+sep+"mid"+sep+"p", wrote), false},
		"the approver's chain ends at the end":      {pay("pat", "q"+sep+"z1", wrote), false},
		"the approver acts through the first":       {pay("pat", "a1", wrote), false},
		"a stranger":                                {pay("pat", "", wrote), true},
		"a stranger behind an agent":                {pay("pat", "q"+sep+"p", wrote), true},
		"a stranger, two writers":                   {pay("pat", "", wrote, z0.Author{Actor: "dan", Via: "b1" + sep + "b2"}), true},
		"the middle of the second writer's chain":   {pay("b2", "", wrote, z0.Author{Actor: "dan", Via: "b1" + sep + "b2" + sep + "b3"}), false},
	} {
		if got, rows := bothEvaluators(t, cat, d, c, name, tc.req); got != tc.want {
			t.Errorf("%s: allowed %v (%v), want %v", name, got, rows, tc.want)
		}
	}
}

// A chain field is a set too: created_via read as its ids (the settings row on proposed_via has the same shape). The agent in the middle of
// the proposer's chain is refused.
func TestFourEyesOnAChainField(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	const sep = "\x1e"
	d := Checked(t, cat, "order", TableJSON("", RowJSON("ok", "allow", `{"field":"$request.action","in":["pay","get"]}`),
		RowJSON("own-chain", "deny", onPay+`,{"field":"created_via","intersects":`+myIDs+`}`)))
	for name, tc := range map[string]struct {
		req  z0.Request
		rec  map[string]any
		want bool
	}{
		"the proposer":              {pay("mona", ""), map[string]any{"created_via": "mona" + sep + "bot"}, false},
		"an agent in the middle":    {pay("mid", ""), map[string]any{"created_via": "a1" + sep + "mid" + sep + "z1"}, false},
		"behind a proposer's agent": {pay("pat", "z1"), map[string]any{"created_via": "a1" + sep + "mid" + sep + "z1"}, false},
		"a stranger":                {pay("pat", "q"), map[string]any{"created_via": "a1" + sep + "mid"}, true},
		"no chain at all":           {pay("pat", ""), map[string]any{"created_via": ""}, true},
		"a NULL chain":              {pay("pat", ""), map[string]any{"created_via": nil}, false},
	} {
		a, err := onTable(d).Eval(cat, nil, tc.req, decision.Credential{}, tc.rec)
		if err != nil || a.Allow != tc.want {
			t.Errorf("%s: allowed %v (%v), want %v", name, a.Allow, err, tc.want)
		}
	}
}

// Scalar atoms and set predicates under not all[...] (on the SQL list and the Go reference): the list a request makes
// has no writers, so the set is NULL, and `not all[...]` holds only where a scalar atom is FALSE.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestMixedScalarAndSetUnderNotAll(t *testing.T) {
	w := seeded(t) // a: new 1; b: open 5; c: closed 9; d: nothing
	row := func(cells string) string { return TableJSON("", RowJSON("r", "allow", listAll+","+cells)) }
	notAll := `{"not":{"all":[{"field":"amount","gte":3},` + byWriter + `,{"field":"status","ne":"closed"}]}}`
	same(t, "not all with a NULL set", w.listAgrees(row(notAll)), "a", "c") // a: amount < 3, c: closed; b and d: NULL
	same(t, "not any with a NULL set", w.listAgrees(row(`{"not":{"any":[{"field":"amount","lt":3},`+byWriter+`]}}`)))
	same(t, "not all of a NULL set alone", w.listAgrees(row(`{"not":{"all":[`+byWriter+`]}}`)))
	same(t, "a double not", w.listAgrees(row(`{"not":{"not":{"field":"amount","gte":3}}}`)), "b", "c")
}

// x in S and x not_in S with S a set value, on the SQL list and the Go reference: three-valued, so x in {"union": [a, NULL]} is NULL
// (a NULL operand poisons the value).
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestSetValueUnderIn(t *testing.T) {
	w := seeded(t) // a: new; b: open; c: closed; d: no status
	row := func(cell string) string { return TableJSON("", RowJSON("r", "allow", listAll+","+cell)) }
	two := `{"union":[{"set":["new"]},{"set":["open"]}]}`
	same(t, "in a union", w.listAgrees(row(`{"field":"status","in":`+two+`}`)), "a", "b")
	same(t, "not_in a union: the NULL status stays out", w.listAgrees(row(`{"field":"status","not_in":`+two+`}`)), "c")
	same(t, "not_in a difference", w.listAgrees(row(`{"field":"status","not_in":{"difference":[{"set":["new","open","closed"]},{"set":["closed"]}]}}`)), "c")
	same(t, "in an intersection", w.listAgrees(row(`{"field":"status","in":{"intersection":[{"set":["new","open"]},{"set":["open","closed"]}]}}`)), "b")
	same(t, "in the empty set", w.listAgrees(row(`{"field":"status","in":{"set":[]}}`)))
	same(t, "not_in the empty set: only a NULL is out", w.listAgrees(row(`{"field":"status","not_in":{"set":[]}}`)), "a", "b", "c")
	same(t, "in a union with a NULL set", w.listAgrees(row(`{"field":"status","in":{"union":[`+`{"ref":"$request.writers"},{"set":["new"]}]}}`)))
	same(t, "not_in a union with a NULL set", w.listAgrees(row(`{"field":"status","not_in":{"union":[`+`{"ref":"$request.writers"},{"set":["new"]}]}}`)))
	// a ref to the actor inside the set: only the creator's own records, by id
	same(t, "the actor's id in a set", w.listAgrees(row(`{"field":"created_by","in":{"set":[{"ref":"$actor.id"}]}}`)), "a", "d")
}

// listAgrees puts the table doc in force, lists the records as ann (the SQL of the plan) and judges each record by the reference Eval: the two
// name the same records, which are returned (sorted labels; a refused list is none).
func (w *World) listAgrees(doc string) []string {
	w.T.Helper()
	w.Install(doc)
	d := Checked(w.T, w.Cat, "item", doc)
	want := []string{}
	for _, rec := range w.Recs {
		a, err := Eval(d, w.Cat, nil, stamp(z0.Request{Resource: "item", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson}), decision.Credential{}, rec)
		if err != nil {
			w.T.Fatal(err)
		}
		if a.Allow {
			want = append(want, rec["label"].(string))
		}
	}
	slices.Sort(want)
	got := w.visible("ann")
	if len(got) == 1 && got[0] == "403" {
		got = []string{}
	}
	if !slices.Equal(got, want) {
		w.T.Fatalf("the list says %v, Eval says %v\n%s", got, want, doc)
	}
	return got
}

// The save check reads a set value like any other value: a ref inside a set is a ref ($request.writers of a resource that
// keeps none is refused), a literal member is of the domain of the field it is compared with, and a scope or a method is a name of the app.
func TestSetValuesAreCheckedAtSave(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	row := func(cells string) string { return TableJSON("", RowJSON("r", "allow", cells)) }
	get := `{"field":"$request.action","eq":"get"},`
	refusedOn(t, "tag", row(get+`{"field":"label","in":{"set":[{"ref":"$request.writers"}]}}`), cat, decision.FaultUnknownName, "/rows/0/when/all/1/in/set/0/ref")
	refusedOn(t, "tag", row(get+`{"field":"$actor.via","intersects":{"union":[{"set":[]},{"ref":"$request.writers"}]}}`), cat, decision.FaultUnknownName, "/rows/0/when/all/1/intersects/union/1/ref")
	refusedOn(t, "order", row(get+`{"field":"$request.kind","in":{"set":["person","alien"]}}`), cat, decision.FaultBadValue, "/rows/0/when/all/1/in/set/1")
	refusedOn(t, "order", row(get+`{"field":"$request.scopes","intersects":{"set":["no:such"]}}`), cat, decision.FaultUnknownName, "/rows/0/when/all/1/intersects/set/0")
	refusedOn(t, "order", row(get+`{"field":"$request.scopes","subset":{"union":[{"set":["no:such"]},{"set":[]}]}}`), cat, decision.FaultUnknownName, "/rows/0/when/all/1/subset/union/0/set/0")
	for _, ok := range []string{
		get + `{"field":"$request.kind","in":{"set":["person","agent"]}}`,
		get + `{"field":"$request.writers","intersects":` + myIDs + `}`,
		get + `{"field":"$request.scopes","intersects":{"set":[]}}`,
	} {
		if err := CheckOnly(cat, "order", row(ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}
