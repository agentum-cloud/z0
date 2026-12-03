// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

var runMoves = []string{"policy.approve", "policy.activate"}

// runMeta is meta rows whose widening class needs `need` approvers (apart from the writers when apart), and every other class one.
func runMeta(need int, apart bool, who, personOnly []string) lifecycle.Meta {
	one := lifecycle.ClassRule{Need: 1, Moves: runMoves}
	return lifecycle.Meta{Who: who, PersonOnly: personOnly, Classes: map[lifecycle.Class]lifecycle.ClassRule{
		lifecycle.ClassOrdinary: one, lifecycle.ClassNarrows: one, lifecycle.ClassMeta: one,
		lifecycle.ClassWidens: {Need: need, Apart: apart, Moves: runMoves},
	}}
}

func person(a string) lifecycle.Present { return lifecycle.Present{Actor: a, Kind: z0.KindPerson} }

func codesOf(fs []finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

func TestCheckRunLockOutIsFoundThroughViaChains(t *testing.T) {
	ann := person("ann")
	four := runMeta(2, true, nil, nil)
	for name, people := range map[string][]lifecycle.Present{
		"Ana alone":                     {ann},
		"Ana and her AI via Ana":        {ann, {Actor: "bot", Via: "ann", Kind: z0.KindAgent}},
		"Ana and Ana through her agent": {ann, {Actor: "ann", Via: "bot", Kind: z0.KindPerson}},
	} {
		fs := lockOutFindings(four, people)
		if got := codesOf(fs); !reflect.DeepEqual(got, []string{"lock_out"}) || fs[0].Severity != sevRefuses {
			t.Fatalf("%s: %v", name, fs)
		}
	}
	// the same document, a second person present: no lock-out of this change (and none that one more writer causes, with three)
	if fs := lockOutFindings(four, []lifecycle.Present{ann, person("bob"), person("cat"), person("dan")}); fs != nil {
		t.Fatalf("four persons: %v", fs)
	}
}

func TestCheckRunLockOutKinds(t *testing.T) {
	bot := lifecycle.Present{Actor: "bot", Kind: z0.KindAgent}
	cases := map[string]struct {
		m      lifecycle.Meta
		people []lifecycle.Present
	}{
		"only AIs, persons only":          {runMeta(1, false, nil, runMoves), []lifecycle.Present{bot}},
		"only unknown and system":         {runMeta(1, false, nil, nil), []lifecycle.Present{{Actor: "u", Kind: z0.KindUnknown}, {Actor: "s", Kind: z0.KindSystem}}},
		"need above the persons":          {runMeta(3, false, nil, nil), []lifecycle.Present{person("ann"), person("bob")}},
		"who names an absent person":      {runMeta(1, false, []string{"zed"}, nil), []lifecycle.Present{person("ann"), person("bob")}},
		"nobody present at all":           {runMeta(1, false, nil, nil), nil},
		"who empty: no one may":           {runMeta(1, false, []string{}, nil), []lifecycle.Present{person("ann")}},
		"a class with no activator":       {lifecycle.Meta{Classes: map[lifecycle.Class]lifecycle.ClassRule{"ordinary": {Need: 1, Moves: []string{"policy.approve"}}, "narrows": {Need: 1, Moves: runMoves}, "widens": {Need: 1, Moves: runMoves}, "meta": {Need: 1, Moves: runMoves}}}, []lifecycle.Present{person("ann")}},
		"a class missing altogether":      {lifecycle.Meta{Classes: map[lifecycle.Class]lifecycle.ClassRule{"ordinary": {Need: 1, Moves: runMoves}}}, []lifecycle.Present{person("ann")}},
		"composition: apart + one writer": {runMeta(2, true, nil, nil), []lifecycle.Present{person("ann"), person("bob")}},
	}
	for name, c := range cases {
		fs := lockOutFindings(c.m, c.people)
		if got := codesOf(fs); !reflect.DeepEqual(got, []string{"lock_out"}) {
			t.Fatalf("%s: %v", name, fs)
		}
	}
	// the rows of every class pass alone (need at most the persons present); only the composition locks out
	m := runMeta(2, true, nil, nil)
	if err := lifecycle.Completable(m, module, []lifecycle.Present{person("ann"), person("bob")}, nil); err != nil {
		t.Fatalf("without a writer the same rows complete: %v", err)
	}
}

func TestCheckRunMayLockOutBlocksUntilAcknowledged(t *testing.T) {
	m := runMeta(3, true, nil, nil)
	// if Ann writes the next change, her AI goes with her and two approvers are left of three needed; if Bob does, three are left
	people := []lifecycle.Present{person("ann"), {Actor: "bot", Via: "ann", Kind: z0.KindAgent}, person("bob"), person("cat")}
	fs := lockOutFindings(m, people)
	if len(fs) != 1 || fs[0].Code != "may_lock_out" || fs[0].Severity != sevBlocks {
		t.Fatalf("one more writer would lock the next change out: %v", fs)
	}
	if len(refusals(fs)) != 0 {
		t.Fatal("may_lock_out refuses; it blocks")
	}
}

func TestCheckRunAcknowledgeIsOnlyForAcknowledgeableCodesAndOnlyAtActivation(t *testing.T) {
	act := z0.Request{Move: "activate"}
	got, err := ackGuard(act, map[string]any{"acknowledge": []any{"widens", "may_lock_out", "may_lock_out", "case_failed", "lock_out", "null_denies"}})
	if err != nil || !reflect.DeepEqual(got, []string{"may_lock_out", "widens"}) {
		t.Fatalf("only the acknowledgeable codes are kept: %v %v", got, err)
	}
	if got, _ := ackGuard(act, map[string]any{"acknowledge": []any{"case_failed", "lock_out"}}); len(got) != 0 {
		t.Fatalf("a refusal is never acknowledgeable: %v", got)
	}
	for name, v := range map[string]any{"a string": "may_lock_out", "a number": 1.0, "a list of numbers": []any{1.0}, "too many": make([]any, maxAcknowledge+1), "too long": []any{strings.Repeat("x", 65)}} {
		if _, err := ackGuard(act, map[string]any{"acknowledge": v}); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// no other move writes it; a check clears it
	for _, mv := range []string{"", "discard", "retire"} {
		if _, err := ackGuard(z0.Request{Move: mv, Old: map[string]any{}}, map[string]any{"acknowledge": []any{"may_lock_out"}}); err == nil {
			t.Fatalf("move %q wrote an acknowledgement", mv)
		}
	}
	if _, err := ackGuard(z0.Request{}, map[string]any{"acknowledge": []any{"may_lock_out"}}); err == nil {
		t.Fatal("a create wrote an acknowledgement")
	}
	rec := map[string]any{"acknowledge": []any{"may_lock_out"}}
	if _, err := ackGuard(z0.Request{Move: "check", Old: map[string]any{}}, rec); err != nil || rec["acknowledge"] != nil {
		t.Fatalf("a check keeps the old acknowledgement: %v %v", rec, err)
	}
}

func TestCheckRunTheGateNamesEveryBlockingFindingItDoesNotAcknowledge(t *testing.T) {
	st := &state{meta: toMeta(Meta{})}
	f := func(code, sev string) any { return map[string]any{"code": code, "severity": sev, "pointer": "/x"} }
	rep := map[string]any{"widening": "widens", "findings": []any{f("widens", sevBlocks), f("may_lock_out", sevBlocks), f("narrows", sevInforms)}}
	err := gate(st, z0.Request{}, nil, rep, []string{"may_lock_out"})
	if err == nil || !strings.Contains(err.Error(), "widens") || strings.Contains(err.Error(), "may_lock_out at") {
		t.Fatalf("only the unacknowledged one is named: %v", err)
	}
	only := map[string]any{"widening": "pass", "findings": []any{f("may_lock_out", sevBlocks)}}
	if err := gate(st, z0.Request{}, nil, only, nil); err == nil {
		t.Fatal("a may_lock_out passed with no acknowledgement")
	}
	err = gate(st, z0.Request{}, nil, only, []string{"may_lock_out"})
	if err == nil || !strings.Contains(err.Error(), "lists policy.acknowledge") {
		t.Fatalf("acknowledged, with no class listing the move: the acknowledgement is refused: %v", err)
	}
}

func withCases(doc, cases string) string {
	return strings.TrimSuffix(doc, "}") + `,"cases":[` + cases + `]}`
}

func TestCheckRunACaseThatDisagreesWithTheCompiledRuleFails(t *testing.T) {
	cat := catalogue(t)
	doc := withCases(orderDoc(rowL("r", `{"action":{"eq":"read"}}`, "allow")),
		`{"key":"ok","title":"t","resource":"order","action":"read","kind":"person","expect":"allow"},
		 {"key":"wrong","title":"t","resource":"order","action":"read","kind":"person","expect":"deny"},
		 {"key":"closed","title":"t","resource":"order","action":"delete","kind":"person","expect":"deny"}`)
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	fs, res := caseFindings(cat, d, nil)
	if len(fs) != 1 || fs[0].Code != "case_failed" || fs[0].Rows[0] != "wrong" || fs[0].Severity != sevRefuses {
		t.Fatalf("findings: %+v", fs)
	}
	if len(res) != 3 || res[0].(map[string]any)["result"] != "pass" || res[1].(map[string]any)["result"] != "fail" {
		t.Fatalf("results: %v", res)
	}
	// a case whose answer rests on a record, with no record to judge it on, cannot be judged: it fails and says why
	d.Cases = d.Cases[:0]
	rec := orderDoc(rowL("r", `{"amount":{"between":[0,500]}}`, "allow"))
	d, _ = ParseDocument([]byte(withCases(rec, `{"key":"rc","title":"t","resource":"order","action":"read","kind":"person","expect":"allow"}`)))
	if fs, _ := caseFindings(cat, d, nil); len(fs) != 1 || !strings.Contains(fs[0].Detail, "cannot be judged") {
		t.Fatalf("a record case with no record: %+v", fs)
	}
}

func TestCheckRunTheGridIsCutAtItsBoundAndEmptyWhenThereIsNothing(t *testing.T) {
	cat := Catalogue{}
	var tables []string
	for i := 0; i < 80; i++ {
		r := catalogue(t)["order"]
		r.Name = fmt.Sprintf("r%d", i)
		cat[r.Name] = r
		tables = append(tables, tbl(fmt.Sprintf("t%d", i), r.Name, colsL, "[]"))
	}
	d, err := ParseDocument([]byte(lintDoc(tables...)))
	if err != nil {
		t.Fatal(err)
	}
	g := gridOf(cat, d, nil)
	last, _ := g[len(g)-1].(map[string]any)
	if len(g) != maxGrid+1 || last["truncated"] != "true" {
		t.Fatalf("a grid of %d cells is cut at %d and says so: %d, %v", 80*len(cat["r0"].Actions)*(len(Kinds)+1), maxGrid, len(g), last)
	}
	if g2 := gridOf(cat, d, nil); !reflect.DeepEqual(g, g2) {
		t.Fatal("the grid is not the same twice")
	}
	empty, _ := ParseDocument([]byte(lintDoc()))
	if g := gridOf(cat, empty, nil); len(g) != 0 {
		t.Fatalf("a document with no table has an empty grid: %v", g)
	}
}

func TestCheckRunWithNoPopulationTheLockOutIsNotTestedAndSaysSo(t *testing.T) {
	cat := catalogue(t)
	doc := []byte(orderDoc(rowL("r", `{"action":{"eq":"read"}}`, "allow")))
	fs, r := checkRun(cat, nil, doc, nil, nil, false)
	if len(fs) != 0 || r.LockOut["tested"] != false {
		t.Fatalf("%v %v", fs, r.LockOut)
	}
	// an empty population that was given is a lock-out: nobody is present to change anything
	fs, r = checkRun(cat, nil, doc, nil, nil, true)
	if got := codesOf(fs); !reflect.DeepEqual(got, []string{"lock_out"}) || r.LockOut["tested"] != true {
		t.Fatalf("%v %v", fs, r.LockOut)
	}
	again, r2 := checkRun(cat, nil, doc, nil, nil, true)
	if !reflect.DeepEqual(fs, again) || !reflect.DeepEqual(r, r2) {
		t.Fatal("the run is not deterministic")
	}
}

// ---- over PostgreSQL

const mvAck = `["policy.approve","policy.activate","policy.acknowledge"]`

// ackMeta is meta rows with the acknowledge move listed, kept to persons, and a widening class that needs `need` approvers apart from the writers.
func ackMeta(need int, apart bool) string {
	cl := func(name string, n int, a bool) string {
		return fmt.Sprintf(`"%s":{"need":%d,"apart":%t,"moves":%s}`, name, n, a, mvAck)
	}
	return `{"classes":{` + strings.Join([]string{cl("ordinary", 1, false), cl("narrows", 1, false), cl("widens", need, apart), cl("meta", 1, false)}, ",") + `},"person_only":["policy.acknowledge"]}`
}

func (l *lc) moveWith(tok, id, name, body string) (int, string) {
	l.t.Helper()
	_, _, etag := l.get("ann", "/policy_versions/"+id)
	return l.do(tok, "POST", "/policy_versions/"+id+"/"+name, body, "If-Match", etag)
}

func (l *lc) acknowledged() []string {
	l.t.Helper()
	rows, err := l.db.Query(context.Background(), `SELECT acknowledged FROM policy_activations ORDER BY seq`)
	if err != nil {
		l.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a *string
		if err := rows.Scan(&a); err != nil {
			l.t.Fatal(err)
		}
		if a == nil {
			out = append(out, "")
		} else {
			out = append(out, *a)
		}
	}
	return out
}

func TestCheckRunMayLockOutNeedsAnAcknowledgementJudgedByTheMetaRows(t *testing.T) {
	l := newLC(t, docOf(ackMeta(1, false), `[`+rowA+`]`))
	// four principals are present, one of them an AI that acts for Ann: a widening that needs three apart from its writer completes whoever
	// writes it, but if Ann wrote it her AI would go with her and two approvers would be left
	setPopulation(t, func(context.Context) ([]lifecycle.Present, error) {
		return []lifecycle.Present{person("ann"), {Actor: "bot", Via: "ann", Kind: z0.KindAgent}, person("bob"), person("cat")}, nil
	})
	v2 := l.propose("ann", docOf(ackMeta(3, true), `[`+rowA+`]`))
	if code, out := l.move("ann", v2, "check"); code != 200 || !strings.Contains(out, "may_lock_out") {
		t.Fatalf("check: %d %s", code, out[strings.Index(out, `"report"`):])
	}
	if l.approve("ann", v2) != 201 {
		t.Fatal("approve")
	}
	if code, out := l.move("ann", v2, "activate"); code != 422 || !strings.Contains(out, "may_lock_out") {
		t.Fatalf("activated with no acknowledgement: %d %s", code, out)
	}
	// an acknowledgement of a code that is not acknowledgeable is ignored: it does not clear the block
	if code, _ := l.moveWith("ann", v2, "activate", `{"acknowledge":["widens"]}`); code != 422 {
		t.Fatalf("an acknowledgement of another code cleared the block: %d", code)
	}
	// the meta rows keep acknowledging to persons: the agent may activate, and may not acknowledge
	if code, out := l.moveWith("bot", v2, "activate", `{"acknowledge":["may_lock_out"]}`); code != 422 || !strings.Contains(out, "may not acknowledge") {
		t.Fatalf("an agent acknowledged: %d %s", code, out)
	}
	if l.status(v2) != StatusChecked {
		t.Fatalf("a refused activation changed the version: %s", l.status(v2))
	}
	if code, out := l.moveWith("ann", v2, "activate", `{"acknowledge":["widens","may_lock_out","may_lock_out"]}`); code != 200 {
		t.Fatalf("acknowledged by a person: %d %s", code, out)
	}
	if got := l.acknowledged(); !reflect.DeepEqual(got, []string{"", "may_lock_out"}) {
		t.Fatalf("the trail records what was acknowledged: %v", got)
	}
	// the acknowledgement of one version is not the next one's: a second version with the same finding is blocked again
	v3 := l.propose("bob", docOf(ackMeta(3, true), `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("bob", v3, "check"); code != 200 {
		t.Fatalf("check v3: %d %s", code, out)
	}
	for _, a := range []string{"ann", "cat", "bot"} {
		if l.approve(a, v3) != 201 {
			t.Fatalf("approve by %s", a)
		}
	}
	if code, out := l.move("ann", v3, "activate"); code != 422 || !strings.Contains(out, "may_lock_out") {
		t.Fatalf("the acknowledgement of v2 carried to v3: %d %s", code, out)
	}
	// an acknowledgement is made with the activation: a re-check clears one, a create or an edit may not carry one
	if code, _ := l.do("bob", "POST", "/policy_versions", `{"title":"v","reason":"why","acknowledge":["may_lock_out"],"document":`+docOf(ackMeta(1, false), `[`+rowA+`]`)+`}`); code != 422 {
		t.Fatalf("a create with an acknowledgement: %d", code)
	}
}

func TestCheckRunACaseThatDisagreesFailsTheCheckAndStoresNothing(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	bad := withCases(docOf(metaOne, `[`+rowA+`]`), `{"key":"x","title":"t","resource":"order","action":"read","kind":"person","expect":"deny"}`)
	v := l.propose("ann", bad)
	if code, out := l.move("ann", v, "check"); code != 422 || !strings.Contains(out, "case_failed") {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.status(v) != StatusDraft || l.reportOf(v) != "" && l.reportOf(v) != "null" {
		t.Fatalf("a refused check stored something: %s", l.status(v))
	}
	good := withCases(docOf(metaOne, `[`+rowA+`]`), `{"key":"x","title":"t","resource":"order","action":"read","kind":"person","expect":"allow"}`)
	if _, code := l.ship("ann", good, "ann"); code != 200 {
		t.Fatalf("a case that agrees: %d", code)
	}
}

func TestCheckRunNoPopulationChecksWithoutALockOutTestAndActivatesNothing(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	setPopulation(t, nil)
	v := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v, "check"); code != 200 || !strings.Contains(out, `"tested":false`) {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("ann", v) != 201 {
		t.Fatal("approve")
	}
	if code, _ := l.move("ann", v, "activate"); code == 200 {
		t.Fatal("activated with no population")
	}
}

func TestCheckRunTheSeedRefusesADocumentAWriterOfItsNextChangeWouldLockOut(t *testing.T) {
	l := newLC(t, "")
	_ = l
	people := []lifecycle.Present{person("ann"), person("bob")}
	m := runMeta(2, true, nil, nil)
	if fs := lockOutFindings(m, people); len(fs) != 1 || fs[0].Code != "lock_out" {
		t.Fatalf("whoever of the two writes the next change, the other cannot approve it alone: %v", fs)
	}
	setPopulation(t, func(context.Context) ([]lifecycle.Present, error) { return people, nil })
	tx, err := l.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := Seed(seedCtx(context.Background()), tx, []byte(docOf(`{"classes":{"ordinary":{"need":1,"moves":["policy.approve","policy.activate"]},"narrows":{"need":1,"moves":["policy.approve","policy.activate"]},"widens":{"need":2,"apart":true,"moves":["policy.approve","policy.activate"]},"meta":{"need":1,"moves":["policy.approve","policy.activate"]}}}`, `[`+rowA+`]`)), "first"); err == nil {
		t.Fatal("seeded a document a writer of its next change would lock out")
	}
}
