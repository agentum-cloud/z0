// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// boundActions are the actions of item: the operations and its move.
var boundActions = []string{"list", "get", "create", "update", "patch", "delete", "restore", "submit"}

// randomRequest is a request of action on item, with a random caller, token and write.
func randomRequest(rng *rand.Rand, action string) (z0.Request, decision.Credential) {
	req := z0.Request{Resource: "item", Op: z0.Op(action), Kind: []z0.Kind{z0.KindPerson, z0.KindAgent, z0.KindService, z0.KindUnknown}[rng.IntN(4)]}
	if action == "submit" {
		req.Op, req.Action = z0.OpPatch, action
	}
	if rng.IntN(5) == 0 {
		req.Anonymous, req.Kind = true, z0.KindUnknown
	} else {
		req.Actor = drawnPeople[rng.IntN(len(drawnPeople))]
	}
	if rng.IntN(2) == 0 {
		req.Writers = []z0.Author{{Actor: drawnPeople[rng.IntN(len(drawnPeople))]}}
	}
	if action == "update" || action == "patch" {
		req.Old, req.New = map[string]any{"id": "x"}, map[string]any{"id": "x"}
		for _, f := range []string{"label", "stage", "amount"} {
			if rng.IntN(2) == 0 {
				req.Old[f], req.New[f] = "a", "b"
			}
		}
	}
	var cr decision.Credential
	if rng.IntN(2) == 0 {
		cr = decision.Credential{Held: true, Scopes: []string{"items:read"}}
	}
	return req, cr
}

// What saves is never refused at run time for its size: on random tables, the count of the save for an action bounds core's count of
// the scope of every request that asks it, in nodes and in correlated reads; and the count of the save for get bounds each condition of
// the field mask of every request (the fields a get of the record shows, whatever the action).
func TestBoundsTheSaveCountBoundsTheRunCountOnRandomTables(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	res := cat.Resources["item"]
	rng := rand.New(rand.NewPCG(157, 8))
	tables, scopes, masks := 0, 0, 0
	for range 400 {
		text := Render(RandomTable(rng))
		d, err := decision.CheckDecisionTable(cat, "item", []byte(text))
		if err != nil {
			continue // a draw that is no valid table
		}
		tables++
		p := decision.Compile(cat, res, d.Table)
		gn, ga, err := p.Worst("get")
		if err != nil {
			t.Fatalf("get: %v\n%s", err, text)
		}
		for _, action := range boundActions {
			wn, wa, err := p.Worst(action)
			if err != nil {
				t.Fatalf("%s: %v\n%s", action, err, text)
			}
			for range 8 {
				req, cr := randomRequest(rng, action)
				f, all, ok, _, err := onPlan(p).Scope(req, cr)
				if err != nil || !ok {
					continue
				}
				if !all {
					scopes++
					n, a, err := res.ScopeCount([]model.Cond{f})
					if err != nil || n > wn || a > wa {
						t.Fatalf("%s %+v: run %d nodes %d reads (%v), save %d nodes %d reads\n%s", action, req, n, a, err, wn, wa, text)
					}
				}
				mask, err := onPlan(p).Mask(req, cr)
				if err != nil {
					t.Fatalf("%s %+v: the mask: %v\n%s", action, req, err, text)
				}
				for name, c := range mask {
					if _, constant := model.ConstOf(c); constant {
						continue // shown on none: no tree to bound
					}
					masks++
					n, a, err := res.ScopeCount([]model.Cond{c})
					if err != nil || n > gn || a > ga {
						t.Fatalf("%s %+v: the mask of %s: run %d nodes %d reads (%v), save of get %d nodes %d reads\n%s", action, req, name, n, a, err, gn, ga, text)
					}
				}
			}
		}
	}
	if tables < 100 || scopes < 1000 || masks < 1000 {
		t.Fatalf("too few draws: %d tables, %d scopes, %d masks", tables, scopes, masks)
	}
}

// A row binds for an action with the action alone known: one that does not hold for the action is FALSE and adds nothing; one whose
// action sits in an any beside a record atom, or whose action is a not_in, counts for every action it may hold for.
func TestBoundsARowCountsForTheActionsItMayHoldFor(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	count := func(when string) map[string]int {
		doc := Checked(t, cat, "item", TableJSON("", RowJSON("r", "allow", when)))
		p := decision.Compile(cat, cat.Resources["item"], doc)
		out := map[string]int{}
		for _, a := range boundActions {
			n, _, err := p.Worst(a)
			if err != nil {
				t.Fatalf("%s: %v", a, err)
			}
			out[a] = n
		}
		return out
	}
	for _, a := range boundActions {
		if n := count(`{"any":[{"field":"$request.action","eq":"create"},{"field":"amount","gt":0}]}`)[a]; a != "create" && n == 0 {
			t.Fatalf("any[create, amount]: %s counts nothing", a)
		}
	}
	submit := count(`{"field":"$request.action","eq":"submit"},{"field":"amount","gt":0}`)
	notIn := count(`{"field":"$request.action","not_in":["get","list"]},{"field":"amount","gt":0}`)
	for _, a := range boundActions {
		if (submit[a] > 0) != (a == "submit") {
			t.Fatalf("eq submit: %s counts %d", a, submit[a])
		}
		if (notIn[a] > 0) != (a != "get" && a != "list") {
			t.Fatalf("not_in [get, list]: %s counts %d", a, notIn[a])
		}
	}
}

// T1: no table has a row limit (its size is bounded by the bytes of a document, not by the 256 members the reader once took
// of a list): 1,000 rows of a permission table save, and so do 1,000 literal rows of a value table, which read nothing.
// Law: ValueBounds.thousand_literal_rows_save
func TestBoundsATableHasNoRowLimit(t *testing.T) {
	t.Parallel()
	item := itemCatalogue(t)
	var perm []string
	for i := range 1000 {
		perm = append(perm, RowJSON(fmt.Sprintf("r%d", i), "allow", `{"field":"$request.action","eq":"get"}`))
	}
	if doc := TableJSON("", perm...); len(doc) >= condition.MaxBytes {
		t.Fatalf("1,000 small rows take %d bytes", len(doc))
	}
	if err := CheckOnly(item, "item", TableJSON("", perm...)); err != nil {
		t.Fatalf("1,000 rows of a permission table: %v", err)
	}
	if err := CheckOnly(item, "", literalRows(1000)); err != nil {
		t.Fatalf("1,000 literal rows of a value table: %v", err)
	}
}

// literalRows is a value table of n rows that read nothing: each compares a caller input with a literal.
func literalRows(n int) string {
	var rows []string
	for i := range n {
		rows = append(rows, fmt.Sprintf(`{"key":"r%d","when":{"field":"$input.n","eq":%d},"then":{"n":%d}}`, i, i, i))
	}
	return `{"hit":"FIRST","inputs":[{"name":"n","type":"int"}],"outputs":[{"name":"n","type":"int"}],"rows":[` + strings.Join(rows, ",") + `]}`
}

// valueTable is a value table of the refunds with the inputs and the rows given, after the caller inputs p, a and b (ints), and a default.
func valueTable(inputs string, rows []string) string {
	return `{"hit":"FIRST","inputs":[{"name":"p","type":"int"},{"name":"a","type":"int"},{"name":"b","type":"int"}` + inputs + `],` +
		`"outputs":[{"name":"n","type":"int"}],"default":{"n":-1},"rows":[` + strings.Join(rows, ",") + `]}`
}

// repeat is n rows of a value table whose when is when.
func repeat(n int, when string) []string {
	var rows []string
	for i := range n {
		rows = append(rows, fmt.Sprintf(`{"key":"r%d","when":%s,"then":{"n":%d}}`, i, when, i))
	}
	return rows
}

// A value table is refused at save past 16 reads or 327 conditions, counted over all its rows, each row with its computed inputs
// inlined and its caller inputs and facts kept as names: never at run time.
//   - T2, T4: 16 rows that read the same count save, a 17th is refused (a count of the correlated reads, which a value table has none of,
//     or one union over the rows, would pass it);
//   - T3: two counts that differ only by the caller input they compare count 2 (the zero literal Inputs holds would make them one);
//   - T3b: two counts that differ only by the fact they compare count 2 (a NULL fact would make them one);
//   - T4b: a count whose where reads another count counts 2;
//   - T6: one row with one read written five times, 328 conditions in all, is refused; with 327 it saves: the same read counts once, and
//     every condition of each copy counts.
//
// Law: ValueBounds.go_counters_undercount
// Law: ValueBounds.zero_literal_dedup_undercounts
// Law: ValueBounds.null_fact_dedup_undercounts
// Law: ValueBounds.nested_reads_count
// Law: ValueBounds.nodes_clause_needed
func TestBoundsAValueTableCountsItsReadsAtSave(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	count := func(name, where string) string {
		return `,{"name":"` + name + `","value":{"count":{"resource":"refund","where":` + where + `}}}`
	}
	fault := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "the rows and their output terms read core")
	}
	for _, c := range []struct {
		name, inputs, when string
		saves, refused     int // the most rows that save, and the fewest refused
	}{
		{"one count in every row", count("c", `{"field":"amount","gt":0}`), `{"field":"$input.c","gt":0}`, 16, 17},
		{"two counts apart by a caller input", count("ca", `{"field":"amount","gt":{"ref":"$input.a"}}`) + count("cb", `{"field":"amount","gt":{"ref":"$input.b"}}`),
			`{"any":[{"field":"$input.ca","gt":0},{"field":"$input.cb","gt":0}]}`, 8, 9},
		{"two counts apart by a fact", count("ca", `{"field":"created_by","eq":{"ref":"$actor.id"}}`) + count("cb", `{"field":"created_by","eq":{"ref":"$request.kind"}}`),
			`{"any":[{"field":"$input.ca","gt":0},{"field":"$input.cb","gt":0}]}`, 8, 9},
		{"a count that reads a count", count("n", `{"field":"amount","gt":0}`) + count("m", `{"field":"amount","gt":{"ref":"$input.n"}}`), `{"field":"$input.m","gt":0}`, 8, 9},
		{"one count written twice in a row", count("c", `{"field":"amount","gt":0}`), `{"all":[{"field":"$input.c","gt":0},{"field":"$input.c","lt":9}]}`, 16, 17},
	} {
		if err := CheckOnly(cat, "", valueTable(c.inputs, repeat(c.saves, c.when))); err != nil {
			t.Errorf("%s: %d rows: %v", c.name, c.saves, err)
		}
		if err := CheckOnly(cat, "", valueTable(c.inputs, repeat(c.refused, c.when))); !fault(err) {
			t.Errorf("%s: %d rows: %v, want the reads refused", c.name, c.refused, err)
		}
	}
	// T6: c's where is an all of 63 atoms (64 conditions); a row of an all of 5 atoms on c (5 x 65) and k atoms on p has 1 + 325 + k
	var atoms []string
	for i := range 63 {
		atoms = append(atoms, fmt.Sprintf(`{"field":"amount","ne":%d}`, i))
	}
	wide := count("c", `{"all":[`+strings.Join(atoms, ",")+`]}`)
	row := func(k int) []string {
		var as []string
		for i := range 5 {
			as = append(as, fmt.Sprintf(`{"field":"$input.c","ne":%d}`, i))
		}
		for i := range k {
			as = append(as, fmt.Sprintf(`{"field":"$input.p","ne":%d}`, i))
		}
		return repeat(1, `{"all":[`+strings.Join(as, ",")+`]}`)
	}
	if err := CheckOnly(cat, "", valueTable(wide, row(1))); err != nil {
		t.Errorf("one read, 327 conditions: %v", err)
	}
	if err := CheckOnly(cat, "", valueTable(wide, row(2))); !fault(err) || !strings.Contains(err.Error(), "1 times in 328 conditions") {
		t.Errorf("one read, 328 conditions: %v, want refused", err)
	}
	// a row that reads nothing counts no condition, however many it has
	literal := `{"key":"literal","when":{"all":[` + strings.Repeat(`{"field":"$input.p","gt":0},`, 60) + `{"field":"$input.p","gt":0}]},"then":{"n":0}}`
	if err := CheckOnly(cat, "", valueTable(wide, append(row(1), literal))); err != nil {
		t.Errorf("327 conditions of a row that reads, and 62 of one that reads nothing: %v", err)
	}
}

// bigTable is a permission table of item near the bytes of a document: 32 rows, each a list of 200 people and a record atom, which every
// request binds (Gather binds every row before it drops one).
func bigTable(b *testing.B) (decision.App, string) {
	cat := itemCatalogue(b)
	var rows []string
	for r := range 32 {
		ids := make([]string, 200)
		for i := range ids {
			ids[i] = fmt.Sprintf(`"00000000-0000-4000-8000-%012d"`, r*200+i)
		}
		rows = append(rows, RowJSON(fmt.Sprintf("r%d", r), "allow", `{"field":"$actor.id","in":[`+strings.Join(ids, ",")+`]},`+fmt.Sprintf(`{"field":"amount","gt":%d}`, r)))
	}
	return cat, TableJSON("", rows...)
}

// The save of a table near 256 KiB (the check and the count of every action) and the bind of one request on it.
func BenchmarkBigTableSave(b *testing.B) {
	cat, text := bigTable(b)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		if _, err := decision.CheckDecisionTable(cat, "item", []byte(text)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBigTableBind(b *testing.B) {
	cat, text := bigTable(b)
	d, err := decision.CheckDecisionTable(cat, "item", []byte(text))
	if err != nil {
		b.Fatal(err)
	}
	p := decision.Compile(cat, cat.Resources["item"], d.Table)
	req := z0.Request{Resource: "item", Op: z0.OpList, Actor: "00000000-0000-4000-8000-000000006399", Kind: z0.KindPerson}
	for b.Loop() {
		if _, _, ok, _, err := onPlan(p).Scope(req, decision.Credential{}); err != nil || !ok {
			b.Fatal(ok, err)
		}
	}
}

// A table at core's bounds for an action saves; one condition or one correlated read more is refused, naming the action.
func TestBoundsATableAtTheBoundsOfAnActionSaves(t *testing.T) {
	t.Parallel()
	item := itemCatalogue(t)
	atoms := func(k, from int) string { // an any of k atoms
		var as []string
		for i := range k {
			as = append(as, fmt.Sprintf(`{"field":"amount","gt":%d}`, from+i))
		}
		return `{"any":[` + strings.Join(as, ",") + `]}`
	}
	// list: an any of the rows (1), each an all (1) of an any (1) of k atoms; the action atom folds away. 1 + 5*62 + 16 = 327
	nodes := func(last int) string {
		var rows []string
		for i := range 5 {
			rows = append(rows, RowJSON(fmt.Sprintf("r%d", i), "allow", listAll+","+atoms(60, 100*i)))
		}
		return TableJSON("", append(rows, RowJSON("last", "allow", listAll+","+atoms(last, 1000)))...)
	}
	if err := CheckOnly(item, "item", nodes(14)); err != nil {
		t.Fatalf("327 conditions for list: %v", err)
	}
	if err := CheckOnly(item, "item", nodes(15)); err == nil || !strings.Contains(err.Error(), "the action list:") || !strings.Contains(err.Error(), "327") {
		t.Fatalf("328 conditions for list: %v", err)
	}
	// reads of the record judged: each its own where, so no two are one read
	cat := catalogue(t)
	reads := func(n int) string {
		var rows []string
		for i := range n {
			rows = append(rows, RowJSON(fmt.Sprintf("e%d", i), "allow", fmt.Sprintf(`{"field":"$request.action","eq":"list"},{"exists":"membership.order_id","where":[{"field":"id","ne":"00000000-0000-4000-8000-%012d"}]}`, i)))
		}
		return TableJSON("", rows...)
	}
	if err := CheckOnly(cat, "order", reads(16)); err != nil {
		t.Fatalf("16 correlated reads: %v", err)
	}
	if err := CheckOnly(cat, "order", reads(17)); err == nil || !strings.Contains(err.Error(), "the action list:") || !strings.Contains(err.Error(), "16 aggregates") {
		t.Fatalf("17 correlated reads: %v", err)
	}
	// a read of the actor alone is no read of the record: it adds no read
	uncorrelated := strings.ReplaceAll(reads(17), `"field":"order_id","eq":{"ref":"$record.id"}`, `"field":"id","ne":{"ref":"$actor.id"}`)
	if err := CheckOnly(cat, "order", uncorrelated); err != nil && strings.Contains(err.Error(), "aggregates") {
		t.Fatalf("17 reads of the actor: %v", err)
	}
	// nesting past core's depth for an action is refused too
	own := `{"field":"amount","gt":0}`
	if err := CheckOnly(item, "item", TableJSON("", RowJSON("r1", "allow", listAll+`,{"any":[{"all":[{"any":[`+own+`]}]}]}`), RowJSON("r2", "allow", listAll+","+own))); err == nil || !strings.Contains(err.Error(), `the row "r1" nests 4 deep`) {
		t.Fatalf("five levels: %v", err)
	}
}

// A row that nests too deep is refused with how to write it flatter, and written so it is saved. (The rows of a table are joined under two levels of their own, so
// the four of a tree leave two to each: this row of three is one an AI wrote.)
func TestARowTooDeepSaysHowToWriteItFlatter(t *testing.T) {
	t.Parallel()
	a := newJudged(t)
	var d string
	a.opened(func() { d = a.decision("refunds-access", "refund") })
	save := func(rows ...string) (int, string) {
		t.Helper()
		a.open.Store(true)
		defer a.open.Store(false)
		others := row("stays", "deny", `{"all":[`+actionIn(`"patch","delete"`)+`,{"field":"$old.status","eq":"approved"}]}`) + "," +
			row("over-100", "deny", `{"all":[`+actionIn(`"approve"`)+`,{"field":"amount","gt":100}]}`) + "," + row("owners", "allow", `{"field":"$actor.owner","eq":true}`)
		status, text, _ := send(t, "ann", "POST", a.url+"/decision_versions", `{"decision_id":"`+d+`","table":`+permTable("", strings.Join(rows, ",")+","+others)+`}`)
		return status, text
	}
	const robot, approve = `{"field":"$actor.id","eq":"flow"}`, `{"field":"$request.action","eq":"approve"}`
	status, text := save(row("a-person-decides", "deny", `{"all":[`+actionIn(`"approve","patch"`)+`,{"field":"$request.kind","ne":"person"},{"not":{"all":[`+approve+`,`+robot+`]}}]}`))
	if status != 422 {
		t.Fatalf("%d %s", status, text)
	}
	for _, want := range []string{`at "/rows/0/when"`, `"a-person-decides" nests 3 deep`, "at most 2", "two rows", `{"all": [`} {
		if !strings.Contains(strings.ReplaceAll(text, `\"`, `"`), want) {
			t.Errorf("the refusal lacks %q: %s", want, text)
		}
	}
	// the opposites in an any; and two rows
	for name, rows := range map[string][]string{
		"an any": {row("a-person-decides", "deny", `{"all":[`+actionIn(`"approve","patch"`)+`,{"field":"$request.kind","ne":"person"},{"any":[{"field":"$request.action","ne":"approve"},{"field":"$actor.id","ne":"flow"}]}]}`)},
		"two rows": {row("a-person-patches", "deny", `{"all":[`+actionIn(`"patch"`)+`,{"field":"$request.kind","ne":"person"}]}`),
			row("a-person-or-the-flow-approves", "deny", `{"all":[`+approve+`,{"field":"$request.kind","ne":"person"},{"field":"$actor.id","ne":"flow"}]}`)},
	} {
		if status, text := save(rows...); status != 201 {
			t.Errorf("%s: %d %s", name, status, text)
		}
	}
}

// The refusal names the row or the input that is too deep, wherever it stands, with the bound that holds there: an input has one level more than a row.
func TestWhatIsTooDeepIsNamed(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	nest := func(n int, atom string) string {
		return strings.Repeat(`{"all":[{"field":"id","ne":null},{"any":[`, n/2) + strings.Repeat(`{"any":[`, n%2) + atom + strings.Repeat(`]}`, n%2) + strings.Repeat(`]}]}`, n/2)
	}
	const label = `{"field":"label","eq":"a"},{"field":"label","eq":"b"}`
	flat := RowJSON("flat", "allow", `{"field":"label","eq":"x"}`)
	deny := func(key, when string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"deny"}}`
	}
	lists := func(key, field, when string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"allow","fields":["` + field + `"]}}`
	}
	other := deny("other", `{"field":"label","eq":"y"}`)
	input := func(n int) string {
		return `"inputs":[{"name":"few","value":{"count":{"resource":"item"}}},{"name":"many","value":{"count":{"resource":"item","where":` + nest(n, label) + `}}}],`
	}
	reads := RowJSON("reads", "deny", `{"field":"$input.many","gt":3}`)
	for name, c := range map[string]struct {
		doc  string
		says []string // none: it is saved
	}{
		"a row of 2": {TableJSON("", flat, other, deny("deep", nest(2, label))), nil},
		"a row of 3": {TableJSON("", flat, other, deny("deep", nest(3, label))), []string{`"/rows/2/when"`, `the row "deep" nests 3 deep`, "at most 2"}},
		"the first of the rows that list fields": {`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[` + strings.Join([]string{flat, other,
			lists("one", "label", nest(2, label)), lists("two", "stage", nest(2, label))}, ",") + `]}`, []string{`"/rows/2/when"`, `the row "one", which lists fields, nests 2 deep`, "at most 1"}},
		"the where of an input of 3": {TableJSON(input(3), flat, reads), nil},
		"the where of an input of 4": {TableJSON(input(4), flat, reads), []string{`"/inputs/1/value"`, `the input "many" nests 4 deep`, "at most 3"}},
	} {
		err := CheckOnly(cat, "item", c.doc)
		if (err == nil) != (c.says == nil) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range c.says {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q in it", name, err, want)
			}
		}
	}
}
