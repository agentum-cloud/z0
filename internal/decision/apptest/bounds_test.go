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

// 15.7 S10: a permission table has no row limit (its size is bounded per action and by the bytes of a document, not by the 256 members
// the reader once took of a list); a value table keeps 64.
func TestBoundsAPermissionTableHasNoRowLimit(t *testing.T) {
	t.Parallel()
	item := itemCatalogue(t)
	var perm, value []string
	for i := range 1000 {
		perm = append(perm, RowJSON(fmt.Sprintf("r%d", i), "allow", `{"field":"$request.action","eq":"get"}`))
	}
	for i := range 65 {
		value = append(value, fmt.Sprintf(`{"key":"r%d","then":{"n":%d}}`, i, i))
	}
	if doc := TableJSON("", perm...); len(doc) >= condition.MaxBytes {
		t.Fatalf("1,000 small rows take %d bytes", len(doc))
	}
	if err := CheckOnly(item, "item", TableJSON("", perm...)); err != nil {
		t.Fatalf("1,000 rows of a permission table: %v", err)
	}
	_, err := decision.CheckDecisionTable(item, "", []byte(`{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"rows":[`+strings.Join(value, ",")+`]}`))
	if err == nil || !strings.Contains(err.Error(), "at most 64 rows") {
		t.Fatalf("65 rows of a value table: %v", err)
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

// 15.7 S10: the save of a table near 256 KiB (the check and the count of every action) and the bind of one request on it.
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
	if err := CheckOnly(item, "item", TableJSON("", RowJSON("r1", "allow", listAll+`,{"any":[{"all":[{"any":[`+own+`]}]}]}`), RowJSON("r2", "allow", listAll+","+own))); err == nil || !strings.Contains(err.Error(), "the action list:") {
		t.Fatalf("five levels: %v", err)
	}
}
