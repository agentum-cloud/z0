// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package prop holds the property tests of the decision tables (random tables against Eval, on memory and on PostgreSQL), a package of
// their own so they run beside the rest of apptest.
package prop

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
	"github.com/agentum-cloud/z0/internal/decision/apptest"
	"github.com/agentum-cloud/z0/internal/model"
)

// shuffled writes the same rows in another order (a key names a row by its position).
func shuffled(rng *rand.Rand, rows []apptest.RandomRow) []apptest.RandomRow {
	out := slices.Clone(rows)
	rng.Shuffle(len(out), func(a, b int) { out[a], out[b] = out[b], out[a] })
	return out
}

var kinds = map[string]z0.Kind{"ann": z0.KindPerson, "bob": z0.KindPerson, "cat": z0.KindPerson, "bot": z0.KindAgent, "svc": z0.KindService, "": z0.KindUnknown}

// The compiled rule and the direct evaluation of the rows agree on every request and record: random tables (in two orders), requests of
// persons, an agent, a service and a visitor, and records with NULLs, on the store: a list keeps the records Eval allows, and so does a get.
//
// Two worlds on the one store kind: w holds the 24 seeded records and is only read (a list is compared with Eval on all of them, whole);
// ww is where the writes make and delete records of their own. The draws of rng go in the same order as when the two were one.
func propAgrees(t *testing.T, store string, trials int) {
	t.Parallel() // the worlds are the test's own: an app, a pool and a database each
	const seed = 20261202
	at := func(trial int) string { return fmt.Sprintf("[%s seed %d,%d trial %d]", store, seed, trials, trial) } // where a failure happened
	w := apptest.NewPooledWorld(t, store)
	ww := apptest.NewPooledWorld(t, store)
	rng := rand.New(rand.NewPCG(seed, uint64(trials)))
	creators, bodies := apptest.RandomRecords(rng, 24)
	w.Seed(creators, bodies)
	used, mixed := 0, 0
	skipped := map[string]int{}
	wr := &writeTally{}
	allText := apptest.TableJSON("", apptest.RowJSON("all", "allow", ""))
	ww.Install(allText)
	allDoc := apptest.Checked(t, ww.Cat, "item", allText)
	writesAgree(ww, rng, allDoc, wr, at(-1), "")
	if wr.denied != 0 || wr.allowed == 0 {
		t.Fatalf("a document that allows every request: %d writes allowed, %d denied", wr.allowed, wr.denied)
	}
	wr.allowed = 0
	for trial := range trials {
		ts := apptest.RandomTable(rng)
		doc := apptest.Render(ts)
		if err := apptest.CheckOnly(w.Cat, "item", doc); err != nil { // the save would refuse it: counted, with the first fault, never silent
			var e *condition.Error
			errors.As(err, &e)
			skipped[e.Faults[0].Code+" at "+e.Faults[0].Field[strings.LastIndex(e.Faults[0].Field, "/")+1:]]++
			continue
		}
		used++
		for order, text := range []string{doc, apptest.Render(shuffled(rng, ts))} {
			c := w.Install(text)
			if len(apptest.HealthOf(c)) != 0 {
				t.Fatalf("%s: closed: %v\n%s", at(trial), apptest.HealthOf(c), text)
			}
			ed := apptest.Checked(t, w.Cat, "item", text)
			if order == 0 && trial%2 == 0 {
				ww.Install(text)
				writesAgree(ww, rng, ed, wr, at(trial), text)
			}
			for _, tok := range []string{"ann", "bob", "cat", "bot", "svc", ""} {
				var want []string
				for _, rec := range w.Recs {
					req := z0.Request{Resource: "item", Op: z0.OpList, Actor: tok, Kind: kinds[tok], Anonymous: tok == "", At: time.Now()}
					a, err := ed.Eval(w.Cat, nil, req, decision.Credential{}, rec)
					if err != nil {
						t.Fatalf("%s: %v", at(trial), err)
					}
					if a.Allow {
						want = append(want, rec["id"].(string))
					}
					// evaluate's answer is Eval's: allow when it allows, by one of the rows that decided
					effect, row, determined, err := decision.Permission(w.Cat, ed, req, decision.Credential{}, rec)
					if err != nil || (effect == "allow") != a.Allow || determined != (effect != "") || len(a.Rows) > 0 && !slices.Contains(a.Rows, row) {
						t.Fatalf("%s: %q, record %v: evaluate answers %q by row %q (determined %v, %v), Eval %+v\n%s", at(trial), tok, rec["label"], effect, row, determined, err, a, text)
					}
				}
				slices.Sort(want)
				got := w.ListIDs(tok) // every record this world holds, on the one page
				if !slices.Equal(got, want) {
					t.Fatalf("%s, order %d, %q lists %d records, Eval allows %d\n got  %v\n want %v\n%s", at(trial), order, tok, len(got), len(want), got, want, text)
				}
				if len(want) > 0 && len(want) < len(w.Recs) {
					mixed++
				}
				if trial%5 == 0 && order == 0 {
					for _, rec := range w.Recs {
						req := z0.Request{Resource: "item", Op: z0.OpGet, Actor: tok, Kind: kinds[tok], Anonymous: tok == "", At: time.Now()}
						a, _ := ed.Eval(w.Cat, nil, req, decision.Credential{}, rec)
						if code, _ := w.Call(tok, "GET", "/items/"+rec["id"].(string), ""); (code == 200) != a.Allow {
							t.Fatalf("%s: a get of %v as %q answers %d, Eval allows %v\n%s", at(trial), rec["label"], tok, code, a.Allow, text)
						}
					}
				}
			}
		}
	}
	if n := trials - used; n > trials/10 {
		t.Fatalf("%s: %d of %d documents were skipped as invalid: %v", at(trials), n, trials, skipped)
	}
	if used < trials/2 || mixed < trials || wr.allowed < trials || wr.denied < trials {
		t.Fatalf("%s: the draw is too thin: %d of %d documents valid, %d mixed answers, %d writes allowed and %d denied", at(trials), used, trials, mixed, wr.allowed, wr.denied)
	}
	t.Logf("%s: %d documents, %d answers that keep some records and drop others, %d writes allowed and %d denied; skipped as invalid: %v", store, used, mixed, wr.allowed, wr.denied, skipped)
}

func TestCompileAgreesWithEvalOnRandomTablesMemory(t *testing.T) { propAgrees(t, "memory", 200) }

func TestCompileAgreesWithEvalOnRandomTablesPostgreSQL(t *testing.T) { propAgrees(t, "postgres", 100) }

type writeTally struct{ allowed, denied int }

// allowAll lets every request through in place of the table in force: a spy of the world, for the records a trial writes by creators its
// table may refuse (the table itself is put in force through the API, as everywhere).
func allowAll(model.Rule) model.Rule {
	return func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
}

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

// create makes a record with every request allowed (a record of its own, so a write that deletes it spoils no other), then the table in
// force judges again.
func create(w *apptest.World, rng *rand.Rand) *item {
	w.T.Helper()
	_, bodies := apptest.RandomRecords(rng, 1)
	cr := []string{"ann", "bob", "cat", "bot"}[rng.IntN(4)]
	w.Spy("item", allowAll)
	code, out := w.Call(cr, "POST", "/items", bodies[0])
	w.Spy("item", nil)
	if code != 201 {
		w.T.Fatalf("create: %d %s", code, out)
	}
	it := &item{writers: []z0.Author{{Actor: cr}}}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&it.rec); err != nil {
		w.T.Fatal(err)
	}
	return it
}

// writesAgree asks the rule of a patch, a move, a delete and a batch of a patch, as each person, agent and service, on records of their own,
// and compares the answer with Eval: a write is allowed when the rows allow the record before it and the record it leaves.
func writesAgree(w *apptest.World, rng *rand.Rand, ed decision.Table, tally *writeTally, at, text string) {
	w.T.Helper()
	merge := []string{"Content-Type", "application/merge-patch+json"}
	for _, tok := range []string{"ann", "bob", "cat", "bot", "svc"} {
		check := func(what string, code int, op z0.Op, move string, it *item, set map[string]any) {
			w.T.Helper()
			old := maps.Clone(it.rec)
			nw := maps.Clone(it.rec)
			if op == z0.OpDelete {
				nw = nil
			}
			maps.Copy(nw, set)
			req := z0.Request{Resource: "item", Op: op, Action: move, Actor: tok, Kind: kinds[tok], At: time.Now(), Old: old, New: nw, Writers: it.writers}
			want := true
			for _, rec := range []map[string]any{old, nw} {
				if rec == nil {
					continue
				}
				a, err := ed.Eval(w.Cat, nil, req, decision.Credential{}, rec)
				if err != nil {
					w.T.Fatalf("%s: %v", at, err)
				}
				want = want && a.Allow
			}
			if got := code/100 == 2; got != want {
				w.T.Fatalf("%s, %s as %q answers %d, Eval allows %v (writers %v)\n%s", at, what, tok, code, want, it.writers, text)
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
		it := create(w, rng)
		code, _ := w.Call(tok, "PATCH", "/items/"+it.id(), `{"label":"p"}`, append([]string{"If-Match", `"` + it.version() + `"`}, merge...)...)
		check("a patch", code, z0.OpPatch, "", it, map[string]any{"label": "p"})
		code, _ = w.Call(tok, "POST", "/items/"+it.id()+"/submit", `{}`, "If-Match", `"`+it.version()+`"`)
		check("the move submit", code, z0.OpPatch, "submit", it, map[string]any{"stage": "review"})
		code, _ = w.Call(tok, "DELETE", "/items/"+it.id(), "", "If-Match", `"`+it.version()+`"`)
		check("a delete", code, z0.OpDelete, "", it, nil)
		b := create(w, rng)
		code, _ = w.Call(tok, "POST", "/batch", fmt.Sprintf(`{"operations":[{"resource":"items","op":"patch","id":%q,"if_match":%s,"body":{"label":"q"}}]}`, b.id(), b.version()))
		check("a batch of a patch", code, z0.OpPatch, "", b, map[string]any{"label": "q"})
	}
}
