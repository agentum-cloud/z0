// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// mine is the exists of the actor's own seat in the record's team that satisfies more.
func mine(more string) string {
	return `{"exists":"seat","where":[{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":{"ref":"$actor.id"}},` + more + `]}`
}

func (w *World) rows(res string, rows ...string) {
	w.T.Helper()
	doc := TableJSON("", rows...)
	if c := decision.PlanOf(w.Cat, res, []byte(doc)); len(HealthOf(c)) != 0 {
		w.T.Fatalf("health: %v", HealthOf(c))
	}
	w.Spy(res, nil)
	w.Put(res, doc)
}

// sorted is what tok lists, by title in order of title.
func (w *World) sorted(tok string) string {
	w.T.Helper()
	ls := w.titles(tok, "")
	slices.Sort(ls)
	return fmt.Sprint(ls)
}

// the rule of the spike: a manager approves up to the limit of their own seat. The limit has no digit after the point and the amount two.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestRecordsAnOrderedReferenceIsAnApprovalLimit(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			w.make("seats", `{"team_id":"A","user":"mona","active":true,"role":"manager","approval_limit":"750"}`)
			w.make("seats", `{"team_id":"B","user":"mona","active":true,"role":"manager"}`) // a NULL limit
			ids := map[string]string{}
			for title, rest := range map[string]string{
				"a500": `"team_id":"A","amount":"500"`, "a500c": `"team_id":"A","amount":"500.50"`, "a750": `"team_id":"A","amount":"750.00"`,
				"a750c": `"team_id":"A","amount":"750.01"`, "a1000": `"team_id":"A","amount":"1000"`, "anull": `"team_id":"A"`,
				"b1": `"team_id":"B","amount":"1"`,
			} {
				ids[title] = w.make("notes", `{"title":"`+title+`",`+rest+`}`)
			}
			limit := mine(`{"field":"active","eq":true},{"field":"role","eq":"manager"},{"field":"approval_limit","gte":{"ref":"$record.amount"}}`)
			// the list and the get answer as the write does
			w.rows("note", RowJSON("see", "allow", `{"field":"$request.action","in":["get","list","publish"]},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},`+limit))
			if got := w.sorted("mona"); got != "[a500 a500c a750]" {
				t.Fatalf("mona lists %s", got)
			}
			for title, want := range map[string]int{"a500": 200, "a500c": 200, "a750": 200, "a750c": 404, "a1000": 404, "anull": 404, "b1": 404} {
				if code, _ := w.Call("mona", "GET", "/notes/"+ids[title], ""); code != want {
					t.Fatalf("get %s: %d, want %d", title, code, want)
				}
			}
			// the reference evaluator, with the record in hand, answers the same: a value read from a record is not refused for its scale
			see := RowJSON("see", "allow", `{"field":"$request.action","in":["get","list","publish"]},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},`+limit)
			d := Checked(t, w.Cat, "note", TableJSON("", see))
			evals := map[string]bool{}
			w.Spy("note", func(model.JudgeFunc) model.JudgeFunc { // the spy answers in place of the table: a patch is allowed after the evaluator is asked
				return func(_ context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
					if req.Op == z0.OpPatch {
						r := req
						r.Op = z0.OpGet
						a, err := Eval(d, w.Cat, rd, r, decision.Credential{Held: true, Kind: "access"}, req.Old) // a login: only a login's kind is direct
						if err != nil {
							return model.Deny(), fmt.Errorf("eval: %v", err)
						}
						evals[req.Old["title"].(string)] = a.Allow
					}
					return model.Allow(), nil
				}
			})
			for title, want := range map[string]bool{"a500": true, "a500c": true, "a750": true, "a750c": false, "a1000": false, "anull": false, "b1": false} {
				if code := w.write("mona", "PATCH", "/notes/"+ids[title], `{"title":"`+title+`"}`); code != 200 {
					t.Fatalf("patch %s: %d", title, code)
				}
				if evals[title] != want {
					t.Fatalf("Eval of %s: %v, want %v", title, evals[title], want)
				}
			}
			w.rows("note", RowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`),
				RowJSON("approve", "allow", `{"field":"$request.action","eq":"publish"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},`+limit))
			for title, want := range map[string]int{"a500": 200, "a500c": 200, "a750": 200, "a750c": 403, "a1000": 403, "anull": 403, "b1": 403} {
				if code := w.write("mona", "POST", "/notes/"+ids[title]+"/publish", ""); code != want {
					t.Fatalf("publish %s: %d, want %d", title, code, want)
				}
			}
		})
	}
}

// the write judges the record in hand and the list the stored one: they agree at the boundary, because the record in hand is in the stored precision
// (a time is cut to a microsecond) or is refused (a decimal of more digits than the column is never stored).
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestRecordsAnOrderedReferenceAgreesAtTheBoundary(t *testing.T) {
	const edge = "2030-01-01T00:00:00Z"
	for _, store := range stores() {
		for _, op := range []string{"gte", "gt", "lte", "lt"} {
			t.Run(store+"/"+op, func(t *testing.T) {
				w := newRecWorld(t)
				w.make("seats", `{"team_id":"A","user":"mona","active":true,"valid_until":"`+edge+`"}`)
				cell := mine(`{"field":"valid_until","` + op + `":{"ref":"$record.due"}}`)
				w.rows("note", RowJSON("r", "allow", `{"field":"$request.action","in":["create","get","list"]},`+cell))
				var want []string
				for title, due := range map[string]string{
					"before": "2029-12-31T23:59:59.999999Z", "under": "2029-12-31T23:59:59.9999995Z", "equal": edge,
					"over": "2030-01-01T00:00:00.0000005Z", "after": "2030-01-01T00:00:00.000001Z",
				} {
					// what the stored value of due, cut to a microsecond, answers against the seat's valid_until
					sign := map[string]int{"before": 1, "under": 1, "equal": 0, "over": 0, "after": -1}[title]
					holds := map[string]bool{"gte": sign >= 0, "gt": sign > 0, "lte": sign <= 0, "lt": sign < 0}[op]
					code, body := w.Call("mona", "POST", "/notes", `{"title":"`+title+`","team_id":"A","due":"`+due+`"}`)
					if holds != (code == 201) || !holds && code != 403 {
						t.Fatalf("create %s: %d %s, holds %v", title, code, body, holds)
					}
					if holds {
						want = append(want, title)
					}
				}
				slices.Sort(want)
				if got := w.sorted("mona"); got != fmt.Sprint(want) {
					t.Fatalf("mona lists %s, wrote %v", got, want)
				}
			})
		}
		t.Run(store+"/digits", func(t *testing.T) {
			w := newRecWorld(t)
			w.make("seats", `{"team_id":"A","user":"mona","active":true,"approval_limit":"750"}`)
			w.rows("note", RowJSON("r", "allow", `{"field":"$request.action","in":["create","get","list"]},`+mine(`{"field":"approval_limit","gte":{"ref":"$record.amount"}}`)))
			if code, body := w.Call("mona", "POST", "/notes", `{"title":"x","team_id":"A","amount":"750.001"}`); code == 201 || code >= 500 {
				t.Fatalf("an amount of three digits: %d %s", code, body)
			}
			if got := w.sorted("mona"); got != "[]" {
				t.Fatalf("mona lists %s", got)
			}
		})
	}
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestRecordsAnOrderedReferenceIsRefusedWhereItCannotBeJudged(t *testing.T) {
	w := newRecWorld(t)
	refuse := func(name, effect, cond, want string) {
		t.Helper()
		err := CheckOnly(w.Cat, "note", TableJSON("", RowJSON("r", effect, `{"field":"$request.action","eq":"get"},{"exists":"seat","where":[`+cond+`]}`)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	refuse("an order on a string", "allow", `{"field":"team_id","gte":{"ref":"$record.team_id"}}`, "kind_mismatch")
	refuse("a decimal against a time", "allow", `{"field":"approval_limit","gte":{"ref":"$record.due"}}`, "kind_mismatch")
	refuse("in with a reference", "allow", `{"field":"approval_limit","in":[{"ref":"$record.amount"}]}`, "/where/in")
}

// record.id eq $actor.id: the record the actor is. An actor id that is no UUID names none: it lists nothing, and does not open a deny.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestRecordsTheIDOfARecordIsTheActor(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			one := w.make("seats", `{"user":"one"}`)
			two := w.make("seats", `{"user":"two"}`)
			none := w.make("notes", `{"title":"none"}`)
			own := w.make("notes", `{"title":"own","owner_id":"`+one+`"}`)
			other := w.make("notes", `{"title":"other","owner_id":"`+two+`"}`)
			if code, body := w.Call("ann", "POST", "/notes", `{"title":"nil","owner_id":"00000000-0000-0000-0000-000000000000"}`); code == 201 || code >= 500 {
				t.Fatalf("a record holds the nil UUID: %d %s", code, body)
			}
			w.rows("seat", RowJSON("own", "allow", `{"field":"$request.action","in":["get","list"]},{"field":"id","eq":{"ref":"$actor.id"}}`))
			list := func(tok, path string) []string {
				t.Helper()
				code, out := w.Call(tok, "GET", path, "")
				if code != 200 {
					t.Fatalf("list %s as %s: %d %s", path, tok, code, out)
				}
				var page struct{ Items []struct{ ID string } }
				_ = json.Unmarshal(out, &page)
				ids := []string{}
				for _, it := range page.Items {
					ids = append(ids, it.ID)
				}
				return ids
			}
			if got := list(one, "/seats"); fmt.Sprint(got) != fmt.Sprint([]string{one}) {
				t.Fatalf("one lists %v, want %s", got, one)
			}
			upper := strings.ToUpper(one) // a UUID in upper case is the same actor id
			for id, want := range map[string]int{one: 200, two: 404} {
				for _, tok := range []string{one, upper} {
					if code, _ := w.Call(tok, "GET", "/seats/"+id, ""); code != want {
						t.Fatalf("%s gets %s: %d, want %d", tok, id, code, want)
					}
				}
				if code, _ := w.Call("mona", "GET", "/seats/"+id, ""); code != 404 {
					t.Fatalf("mona gets %s: %d", id, code)
				}
			}
			if got := list("mona", "/seats"); len(got) != 0 {
				t.Fatalf("mona lists %v", got)
			}
			// a deny row on an optional reference: a NULL one is denied, whoever the actor is
			w.Put("seat", allowAllTable) // a patch checks the owner it keeps as the actor sees it
			tags := map[string]string{none: w.tag("ann", "/notes/"+none), own: w.tag("ann", "/notes/"+own), other: w.tag("ann", "/notes/"+other)}
			w.rows("note", RowJSON("all", "allow", `{"field":"$request.action","in":["get","list","patch"]}`),
				RowJSON("mine", "deny", `{"field":"$request.action","in":["get","list","patch"]},{"field":"owner_id","eq":{"ref":"$actor.id"}}`))
			for tok, want := range map[string]string{"mona": "[other own]", one: "[other]", upper: "[other]", two: "[own]"} {
				if got := w.sorted(tok); got != want {
					t.Fatalf("%s lists %s, want %s", tok, got, want)
				}
			}
			for tok, codes := range map[string]map[string]bool{"mona": {none: false, own: true, other: true}, one: {none: false, own: false, other: true}, upper: {none: false, own: false, other: true}} {
				for id, allowed := range codes {
					c, _ := w.Call(tok, "PATCH", "/notes/"+id, `{"title":"p"}`, "If-Match", tags[id])
					if c == 200 {
						tags[id] = w.tag("mona", "/notes/"+id)
					}
					if allowed != (c == 200) || c >= 500 {
						t.Fatalf("%s patches %s: %d, allowed %v", tok, id, c, allowed)
					}
				}
			}
		})
	}
}

// A record at the ceiling is visible, one past it stays out of the list even
// when a division would reduce the product back into range.
// Law: Expression.every_intermediate
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheIntermediateBoundAtListGetAndWrite(t *testing.T) {
	w := newRecWorld(t)
	at := w.make("notes", `{"title":"small","amount":"1"}`)
	over := w.make("notes", `{"title":"large","amount":"10"}`)
	tag := w.tag("ann", "/notes/"+over)
	if tag == "" {
		t.Fatal("missing initial revision")
	}
	unit := "1" + strings.Repeat("0", 501)
	inputs := `"inputs":[{"name":"result","value":{"/":[{"*":[{"*":[{"ref":"$record.amount"},` + unit + `]},` + unit + `]},` + unit + `]}}],`
	row := RowJSON("bounded", "allow", `{"field":"$request.action","in":["list","get","publish"]},{"field":"$input.result","gt":0}`)
	w.Put("note", TableJSON(inputs, row))
	if got := w.sorted("mona"); got != "[small]" {
		t.Errorf("list %s", got)
	}
	for id, want := range map[string]int{at: 200, over: 404} {
		if code, _ := w.Call("mona", "GET", "/notes/"+id, ""); code != want {
			t.Errorf("get %s gave %d, want %d", id, code, want)
		}
	}
	if code := w.write("mona", "POST", "/notes/"+at+"/publish", ""); code != 200 {
		t.Errorf("publish at limit: %d", code)
	}
	if code, msg := w.Call("mona", "POST", "/notes/"+over+"/publish", "", "If-Match", tag); code != 404 {
		t.Errorf("publish hidden: %d %s", code, msg)
	}
	// Give a separate read right to test the write guard independently.
	w.Put("note", TableJSON(inputs, row, RowJSON("read", "allow", `{"field":"$request.action","eq":"get"}`)))
	if code := w.write("mona", "POST", "/notes/"+over+"/publish", ""); code != 403 {
		t.Errorf("publish visible over limit: %d", code)
	}
}
