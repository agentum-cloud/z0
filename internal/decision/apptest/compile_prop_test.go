// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/decision/fixture"
)

// rrow is a random row of the one table of a trial, kept apart from its JSON so a trial can write the same rows in another order.
type rrow struct {
	effect, when string
	extra        []string
}

func render(rows []rrow) string {
	var rs []string
	for j, r := range rows {
		rs = append(rs, rowJSON(fmt.Sprintf("r%d", j), r.effect, r.when, r.extra...))
	}
	return tableJSON("", rs...)
}

// shuffled writes the same rows in another order (a key names a row by its position).
func shuffled(rng *rand.Rand, rows []rrow) []rrow {
	out := slices.Clone(rows)
	rng.Shuffle(len(out), func(a, b int) { out[a], out[b] = out[b], out[a] })
	return out
}

func quote(rng *rand.Rand, xs ...string) string { return fmt.Sprintf("%q", xs[rng.IntN(len(xs))]) }

func subset(rng *rand.Rand, most int, xs ...string) string {
	var out []string
	for _, i := range rng.Perm(len(xs))[:1+rng.IntN(min(most, len(xs)))] {
		out = append(out, fmt.Sprintf("%q", xs[i]))
	}
	return "[" + strings.Join(out, ",") + "]"
}

var drawnPeople = []string{"ann", "bob", "cat"}

// cell draws a cell of a column of the fixture's tables; a draw may make an invalid document (an empty complement): the trial is skipped.
func cell(rng *rand.Rand, col string) string {
	switch col {
	case "action":
		if rng.IntN(10) < 7 {
			return fmt.Sprintf(`{"field":"$request.action","in":%s}`, subset(rng, 2, "list", "get"))
		}
		acts := []string{"list", "get", "create", "update", "patch", "delete"}
		switch rng.IntN(3) {
		case 0:
			return fmt.Sprintf(`{"field":"$request.action","eq":%s}`, quote(rng, acts...))
		case 1:
			return fmt.Sprintf(`{"field":"$request.action","ne":%s}`, quote(rng, acts...))
		}
		return fmt.Sprintf(`{"field":"$request.action","not_in":%s}`, subset(rng, 3, acts...))
	case "kind":
		kinds := []string{"person", "agent", "service", "unknown"}
		switch rng.IntN(3) {
		case 0:
			return fmt.Sprintf(`{"field":"$request.kind","eq":%s}`, quote(rng, kinds...))
		case 1:
			return fmt.Sprintf(`{"field":"$request.kind","ne":%s}`, quote(rng, kinds...))
		}
		return fmt.Sprintf(`{"field":"$request.kind","in":%s}`, subset(rng, 3, kinds...))
	case "anon":
		return fmt.Sprintf(`{"field":"$request.anonymous","eq":%v}`, rng.IntN(2) == 0)
	case "actor":
		return fmt.Sprintf(`{"field":"$actor.id","eq":%s}`, quote(rng, "ann", "bob", "cat", "bot"))
	case "writers":
		return `{"any":[{"field":"$request.writers","has":{"ref":"$actor.writer"}},{"field":"$request.writers","has":{"ref":"$actor.writer_via"}}]}`
	case "status":
		vals := []string{"new", "open", "closed"}
		switch rng.IntN(4) {
		case 0:
			return fmt.Sprintf(`{"field":"status","eq":%s}`, quote(rng, vals...))
		case 1:
			return fmt.Sprintf(`{"field":"status","ne":%s}`, quote(rng, vals...))
		case 2:
			return fmt.Sprintf(`{"field":"status","in":%s}`, subset(rng, 3, vals...))
		}
		return fmt.Sprintf(`{"field":"status","not_in":%s}`, subset(rng, 2, vals...))
	case "amount":
		n := rng.IntN(9) + 1
		switch rng.IntN(6) {
		case 0:
			return fmt.Sprintf(`{"field":"amount","eq":%d}`, n)
		case 1:
			return fmt.Sprintf(`{"field":"amount","lt":%d}`, n)
		case 2:
			return fmt.Sprintf(`{"field":"amount","lte":%d}`, n)
		case 3:
			return fmt.Sprintf(`{"field":"amount","gt":%d}`, n)
		case 4:
			return fmt.Sprintf(`{"field":"amount","gte":%d}`, n)
		}
		return fmt.Sprintf(`{"field":"amount","gte":%d},{"field":"amount","lte":%d}`, n, n+rng.IntN(5))
	case "flag":
		return fmt.Sprintf(`{"field":"flag",%q:%v}`, []string{"eq", "ne"}[rng.IntN(2)], rng.IntN(2) == 0)
	case "owner":
		if rng.IntN(2) == 0 {
			return `{"field":"owner","eq":{"ref":"$actor.id"}}`
		}
		return fmt.Sprintf(`{"field":"owner","eq":%s}`, quote(rng, drawnPeople...))
	}
	switch rng.IntN(3) { // by: created_by
	case 0:
		return `{"field":"created_by","eq":{"ref":"$actor.id"}}`
	case 1:
		return fmt.Sprintf(`{"field":"created_by","eq":%s}`, quote(rng, drawnPeople...))
	}
	return fmt.Sprintf(`{"field":"created_by","in":%s}`, subset(rng, 3, "ann", "bob", "cat", "bot"))
}

// randomTable draws the 1 to 12 rows of one table (a resource has one).
func randomTable(rng *rand.Rand) []rrow {
	cols := []string{"action", "action", "action", "kind", "anon", "actor", "status", "status", "amount", "flag", "owner", "by", "by", "writers"}
	var rows []rrow
	for range 1 + rng.IntN(12) {
		r := rrow{effect: "deny"}
		if rng.IntN(100) < 55 {
			r.effect = "allow"
		}
		var when, drawn []string
		want := rng.IntN(4)
		for _, i := range rng.Perm(len(cols)) { // a column once
			if len(when) == want {
				break
			}
			if c := cols[i]; !slices.Contains(drawn, c) {
				drawn = append(drawn, c)
				when = append(when, cell(rng, c))
			}
		}
		if slices.Contains(drawn, "writers") { // the writers cell is for writes
			when = slices.DeleteFunc(when, func(w string) bool { return strings.HasPrefix(w, `{"field":"$request.action"`) })
			when = append(when, fmt.Sprintf(`{"field":"$request.action","in":%s}`, subset(rng, 3, "patch", "delete", "submit", "update")))
		}
		r.when = strings.Join(when, ",")
		switch n := rng.IntN(100); {
		case n < 32 && r.effect == "allow":
			r.extra = []string{fmt.Sprintf(`"fields":[%q]`, []string{"label", "stage", "amount"}[rng.IntN(3)])}
		}
		rows = append(rows, r)
	}
	return rows
}

func randomRecords(rng *rand.Rand, n int) (creators, bodies []string) {
	for i := range n {
		b := map[string]any{"label": fmt.Sprintf("r%d", i)}
		if rng.IntN(5) > 0 { // one in five is NULL
			b["status"] = []string{"new", "open", "closed"}[rng.IntN(3)]
		}
		if rng.IntN(5) > 0 {
			b["amount"] = rng.IntN(12)
		}
		if rng.IntN(5) > 0 {
			b["flag"] = rng.IntN(2) == 0
		}
		if rng.IntN(5) > 0 {
			b["owner"] = drawnPeople[rng.IntN(3)]
		}
		j, _ := json.Marshal(b)
		bodies = append(bodies, string(j))
		creators = append(creators, []string{"ann", "bob", "cat", "bot"}[rng.IntN(4)])
	}
	return
}

var kinds = map[string]z0.Kind{"ann": z0.KindPerson, "bob": z0.KindPerson, "cat": z0.KindPerson, "bot": z0.KindAgent, "svc": z0.KindService, "": z0.KindUnknown}

// listIDs are the ids a caller lists; a refused list (403, or 401 for a visitor) is none.
func (w *world) listIDs(tok string) []string {
	w.t.Helper()
	code, out := w.call(tok, "GET", "/items?limit=200", "")
	if code == 403 || code == 401 && tok == "" {
		return nil
	}
	if code != 200 {
		w.t.Fatalf("list as %q: %d %s", tok, code, out)
	}
	var page struct {
		Items []struct{ ID string } `json:"items"`
	}
	if err := json.Unmarshal(out, &page); err != nil {
		w.t.Fatal(err)
	}
	var ids []string
	for _, it := range page.Items {
		ids = append(ids, it.ID)
	}
	slices.Sort(ids)
	return ids
}

// The compiled rule and the direct evaluation of the rows agree on every request and record: random tables (in two orders), requests of
// persons, an agent, a service and a visitor, and records with NULLs, on the store: a list keeps the records Eval allows, and so does a get.
func propAgrees(t *testing.T, store string, trials int) {
	w := newWorld(t, store)
	rng := rand.New(rand.NewPCG(20261202, uint64(trials)))
	creators, bodies := randomRecords(rng, 24)
	w.seed(creators, bodies)
	used, mixed := 0, 0
	skipped := map[string]int{}
	wr := &writeTally{}
	all := w.install(tableJSON("", rowJSON("all", "allow", "")))
	allDoc := checked(t, w.cat, "item", tableJSON("", rowJSON("all", "allow", "")))
	w.writesAgree(rng, allDoc, all, wr, -1, "")
	if wr.denied != 0 || wr.allowed == 0 {
		t.Fatalf("a document that allows every request: %d writes allowed, %d denied", wr.allowed, wr.denied)
	}
	wr.allowed = 0
	for trial := range trials {
		ts := randomTable(rng)
		doc := render(ts)
		if err := checkOnly(w.cat, "item", doc); err != nil { // the save would refuse it: counted, with the first fault, never silent
			var e *condition.Error
			errors.As(err, &e)
			skipped[e.Faults[0].Code+" at "+e.Faults[0].Field[strings.LastIndex(e.Faults[0].Field, "/")+1:]]++
			continue
		}
		used++
		for order, text := range []string{doc, render(shuffled(rng, ts))} {
			c := w.install(text)
			if len(healthOf(c)) != 0 {
				t.Fatalf("trial %d: closed: %v\n%s", trial, healthOf(c), text)
			}
			ed := checked(t, w.cat, "item", text)
			if order == 0 && trial%2 == 0 {
				w.writesAgree(rng, ed, c, wr, trial, text)
			}
			for _, tok := range []string{"ann", "bob", "cat", "bot", "svc", ""} {
				var want []string
				for _, rec := range w.recs {
					req := z0.Request{Resource: "item", Op: z0.OpList, Actor: tok, Kind: kinds[tok], Anonymous: tok == "", At: time.Now()}
					a, err := ed.Eval(w.cat, nil, req, decision.Credential{}, rec)
					if err != nil {
						t.Fatalf("trial %d: %v", trial, err)
					}
					if a.Allow {
						want = append(want, rec["id"].(string))
					}
					// evaluate's answer is Eval's: allow when it allows, by one of the rows that decided
					effect, row, determined, err := decision.Permission(w.cat, ed, req, decision.Credential{}, rec)
					if err != nil || (effect == "allow") != a.Allow || determined != (effect != "") || len(a.Rows) > 0 && !slices.Contains(a.Rows, row) {
						t.Fatalf("trial %d: %q, record %v: evaluate answers %q by row %q (determined %v, %v), Eval %+v\n%s", trial, tok, rec["label"], effect, row, determined, err, a, text)
					}
				}
				slices.Sort(want)
				got := slices.DeleteFunc(w.listIDs(tok), func(id string) bool { // the records the writes made are not the ones listed here
					return !slices.ContainsFunc(w.recs, func(r map[string]any) bool { return r["id"] == id })
				})
				if !slices.Equal(got, want) {
					t.Fatalf("trial %d, order %d, %q lists %d records, Eval allows %d\n got  %v\n want %v\n%s", trial, order, tok, len(got), len(want), got, want, text)
				}
				if len(want) > 0 && len(want) < len(w.recs) {
					mixed++
				}
				if trial%5 == 0 && order == 0 {
					for _, rec := range w.recs {
						req := z0.Request{Resource: "item", Op: z0.OpGet, Actor: tok, Kind: kinds[tok], Anonymous: tok == "", At: time.Now()}
						a, _ := ed.Eval(w.cat, nil, req, decision.Credential{}, rec)
						if code, _ := w.call(tok, "GET", "/items/"+rec["id"].(string), ""); (code == 200) != a.Allow {
							t.Fatalf("trial %d: a get of %v as %q answers %d, Eval allows %v\n%s", trial, rec["label"], tok, code, a.Allow, text)
						}
					}
				}
			}
		}
	}
	if n := trials - used; n > trials/10 {
		t.Fatalf("%d of %d documents were skipped as invalid: %v", n, trials, skipped)
	}
	if used < trials/2 || mixed < trials || wr.allowed < trials || wr.denied < trials {
		t.Fatalf("the draw is too thin: %d of %d documents valid, %d mixed answers", used, trials, mixed)
	}
	t.Logf("%s: %d documents, %d answers that keep some records and drop others, %d writes allowed and %d denied; skipped as invalid: %v", store, used, mixed, wr.allowed, wr.denied, skipped)
}

func TestCompileAgreesWithEvalOnRandomTablesMemory(t *testing.T) { propAgrees(t, "memory", 200) }

func TestCompileAgreesWithEvalOnRandomTablesPostgreSQL(t *testing.T) { propAgrees(t, "postgres", 100) }

type writeTally struct{ allowed, denied int }

var allowAll z0.Rule = func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }

// item is a fresh record of the store and the actors that wrote it, as the rule is asked of it.
type item struct {
	rec     map[string]any
	writers []z0.Author
}

func (it *item) id() string      { return it.rec["id"].(string) }
func (it *item) version() string { return it.rec["version"].(json.Number).String() }

// wrote records a write that went through: the new values, the next version, the actor among the writers.
func (it *item) wrote(tok string, set map[string]any) {
	v, _ := it.rec["version"].(json.Number).Int64()
	it.rec["version"] = json.Number(fmt.Sprint(v + 1))
	for k, x := range set {
		it.rec[k] = x
	}
	if !slices.ContainsFunc(it.writers, func(a z0.Author) bool { return a.Actor == tok }) {
		it.writers = append(it.writers, z0.Author{Actor: tok})
	}
}

// create makes a record with every request allowed (a record of its own, so a write that deletes it spoils no other), then puts the
// compiled rule back.
func (w *world) create(rng *rand.Rand, c *decision.Plan) *item {
	w.t.Helper()
	_, bodies := randomRecords(rng, 1)
	cr := []string{"ann", "bob", "cat", "bot"}[rng.IntN(4)]
	fixture.Set(allowAll)
	code, out := w.call(cr, "POST", "/items", bodies[0])
	fixture.Set(ruleOf(c))
	if code != 201 {
		w.t.Fatalf("create: %d %s", code, out)
	}
	it := &item{writers: []z0.Author{{Actor: cr}}}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&it.rec); err != nil {
		w.t.Fatal(err)
	}
	return it
}

// writesAgree asks the rule of a patch, a move, a delete and a batch of a patch, as each person, agent and service, on records of their own,
// and compares the answer with Eval: a write is allowed when the rows allow the record before it and the record it leaves.
func (w *world) writesAgree(rng *rand.Rand, ed decision.Table, c *decision.Plan, tally *writeTally, trial int, text string) {
	w.t.Helper()
	merge := []string{"Content-Type", "application/merge-patch+json"}
	for _, tok := range []string{"ann", "bob", "cat", "bot", "svc"} {
		check := func(what string, code int, op z0.Op, move string, it *item, set map[string]any) {
			w.t.Helper()
			old := maps.Clone(it.rec)
			nw := maps.Clone(it.rec)
			if op == z0.OpDelete {
				nw = nil
			}
			maps.Copy(nw, set)
			req := z0.Request{Resource: "item", Op: op, Move: move, Actor: tok, Kind: kinds[tok], At: time.Now(), Old: old, New: nw, Writers: it.writers}
			want := true
			for _, rec := range []map[string]any{old, nw} {
				if rec == nil {
					continue
				}
				a, err := ed.Eval(w.cat, nil, req, decision.Credential{}, rec)
				if err != nil {
					w.t.Fatalf("trial %d: %v", trial, err)
				}
				want = want && a.Allow
			}
			if got := code/100 == 2; got != want {
				w.t.Fatalf("trial %d, %s as %q answers %d, Eval allows %v (writers %v)\n%s", trial, what, tok, code, want, it.writers, text)
			}
			if want {
				tally.allowed++
				if op != z0.OpDelete {
					it.wrote(tok, set)
				}
			} else {
				tally.denied++
			}
		}
		it := w.create(rng, c)
		code, _ := w.call(tok, "PATCH", "/items/"+it.id(), `{"label":"p"}`, append([]string{"If-Match", `"` + it.version() + `"`}, merge...)...)
		check("a patch", code, z0.OpPatch, "", it, map[string]any{"label": "p"})
		code, _ = w.call(tok, "POST", "/items/"+it.id()+"/submit", `{}`, "If-Match", `"`+it.version()+`"`)
		check("the move submit", code, z0.OpPatch, "submit", it, map[string]any{"stage": "review"})
		code, _ = w.call(tok, "DELETE", "/items/"+it.id(), "", "If-Match", `"`+it.version()+`"`)
		check("a delete", code, z0.OpDelete, "", it, nil)
		b := w.create(rng, c)
		code, _ = w.call(tok, "POST", "/batch", fmt.Sprintf(`{"operations":[{"resource":"items","op":"patch","id":%q,"if_match":%s,"body":{"label":"q"}}]}`, b.id(), b.version()))
		check("a batch of a patch", code, z0.OpPatch, "", b, map[string]any{"label": "q"})
	}
}
