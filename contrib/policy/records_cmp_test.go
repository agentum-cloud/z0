// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

const cmpCols = `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"member","title":"M","source":"exists","field":"seat"},
{"key":"direct","title":"D","source":"$actor","field":"direct"}]`

// mine is the exists of the actor's own seat in the record's team that satisfies more.
func mine(more string) string {
	return `"member":{"exists":[{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":{"ref":"$actor.id"}},` + more + `]}`
}

func (w *world) rows(res, cols string, rows ...string) {
	w.t.Helper()
	d, err := ParseDocument([]byte(itemDoc(tableJSON(res, "t", "", cols, rows...))))
	if err != nil {
		w.t.Fatal(err)
	}
	c := Compile(d, w.cat, "")
	if len(c.Health) != 0 {
		w.t.Fatalf("health: %v", c.Health)
	}
	recRules.Store(res, c.Rules[res])
}

// sorted is what tok lists, by title in order of title.
func (w *world) sorted(tok string) string {
	w.t.Helper()
	ls := w.titles(tok, "")
	slices.Sort(ls)
	return fmt.Sprint(ls)
}

// the rule of the spike: a manager approves up to the limit of their own seat. The limit has no digit after the point and the amount two.
func TestRecordsAnOrderedReferenceIsAnApprovalLimit(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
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
			w.rows("note", cmpCols, rowJSON("see", "allow", `"action":{"in":["get","list","publish"]},"direct":{"eq":true},`+limit))
			if got := w.sorted("mona"); got != "[a500 a500c a750]" {
				t.Fatalf("mona lists %s", got)
			}
			for title, want := range map[string]int{"a500": 200, "a500c": 200, "a750": 200, "a750c": 404, "a1000": 404, "anull": 404, "b1": 404} {
				if code, _ := w.call("mona", "GET", "/notes/"+ids[title], ""); code != want {
					t.Fatalf("get %s: %d, want %d", title, code, want)
				}
			}
			// the reference evaluator, with the record in hand, answers the same: a value read from a record is not refused for its scale
			see := rowJSON("see", "allow", `"action":{"in":["get","list","publish"]},"direct":{"eq":true},`+limit)
			d, err := ParseDocument([]byte(itemDoc(tableJSON("note", "t", "", cmpCols, see))))
			if err != nil {
				t.Fatal(err)
			}
			evals := map[string]bool{}
			recRules.Store("note", z0.Rule(func(_ context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
				if req.Op == z0.OpPatch {
					r := req
					r.Op = z0.OpGet
					a, err := d.Eval(w.cat, rd, r, req.Old)
					if err != nil || a.Closed != "" {
						return z0.Deny(), fmt.Errorf("eval: %v %s", err, a.Closed)
					}
					evals[req.Old["title"].(string)] = a.Allow
				}
				return z0.Allow(), nil
			}))
			for title, want := range map[string]bool{"a500": true, "a500c": true, "a750": true, "a750c": false, "a1000": false, "anull": false, "b1": false} {
				if code := w.write("mona", "PATCH", "/notes/"+ids[title], `{"title":"`+title+`"}`); code != 200 {
					t.Fatalf("patch %s: %d", title, code)
				}
				if evals[title] != want {
					t.Fatalf("Eval of %s: %v, want %v", title, evals[title], want)
				}
			}
			w.rows("note", cmpCols, rowJSON("read", "allow", `"action":{"in":["get","list"]}`),
				rowJSON("approve", "allow", `"action":{"eq":"publish"},"direct":{"eq":true},`+limit))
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
func TestRecordsAnOrderedReferenceAgreesAtTheBoundary(t *testing.T) {
	const edge = "2030-01-01T00:00:00Z"
	for _, store := range stores() {
		for _, op := range []string{"gte", "gt", "lte", "lt"} {
			t.Run(store+"/"+op, func(t *testing.T) {
				w := newRecWorld(t, store)
				w.make("seats", `{"team_id":"A","user":"mona","active":true,"valid_until":"`+edge+`"}`)
				cell := mine(`{"field":"valid_until","` + op + `":{"ref":"$record.due"}}`)
				w.rows("note", cmpCols, rowJSON("r", "allow", `"action":{"in":["create","get","list"]},`+cell))
				var want []string
				for title, due := range map[string]string{
					"before": "2029-12-31T23:59:59.999999Z", "under": "2029-12-31T23:59:59.9999995Z", "equal": edge,
					"over": "2030-01-01T00:00:00.0000005Z", "after": "2030-01-01T00:00:00.000001Z",
				} {
					// what the stored value of due, cut to a microsecond, answers against the seat's valid_until
					sign := map[string]int{"before": 1, "under": 1, "equal": 0, "over": 0, "after": -1}[title]
					holds := map[string]bool{"gte": sign >= 0, "gt": sign > 0, "lte": sign <= 0, "lt": sign < 0}[op]
					code, body := w.call("mona", "POST", "/notes", `{"title":"`+title+`","team_id":"A","due":"`+due+`"}`)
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
			w := newRecWorld(t, store)
			w.make("seats", `{"team_id":"A","user":"mona","active":true,"approval_limit":"750"}`)
			w.rows("note", cmpCols, rowJSON("r", "allow", `"action":{"in":["create","get","list"]},`+mine(`{"field":"approval_limit","gte":{"ref":"$record.amount"}}`)))
			if code, body := w.call("mona", "POST", "/notes", `{"title":"x","team_id":"A","amount":"750.001"}`); code == 201 || code >= 500 {
				t.Fatalf("an amount of three digits: %d %s", code, body)
			}
			if got := w.sorted("mona"); got != "[]" {
				t.Fatalf("mona lists %s", got)
			}
		})
	}
}

func TestRecordsAnOrderedReferenceIsRefusedWhereItCannotBeJudged(t *testing.T) {
	w := newRecWorld(t, "memory")
	refuse := func(name, effect, cond, want string) {
		t.Helper()
		d, err := ParseDocument([]byte(itemDoc(tableJSON("note", "t", "", cmpCols, rowJSON("r", effect, `"action":{"eq":"get"},"member":{"exists":[`+cond+`]}`)))))
		if err == nil {
			err = d.Validate(w.cat)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ordered := `{"field":"approval_limit","gte":{"ref":"$record.amount"}}`
	refuse("an order on a string", "allow", `{"field":"team_id","gte":{"ref":"$record.team_id"}}`, "kind_mismatch")
	refuse("a decimal against a time", "allow", `{"field":"approval_limit","gte":{"ref":"$record.due"}}`, "kind_mismatch")
	refuse("in with a reference", "allow", `{"field":"approval_limit","in":[{"ref":"$record.amount"}]}`, "/exists/where/0/in")
	refuse("under an any", "allow", `{"any":[`+ordered+`]}`, "not read under an any")
	refuse("in a nested exists", "allow", `{"exists":{"resource":"seat","where":[`+ordered+`]}}`, "exists")
	refuse("on a deny row", "deny", ordered, "deny row")
}

// record.id eq $actor.id: the record the actor is. An actor id that is no UUID names none: it lists nothing, and does not open a deny.
func TestRecordsTheIDOfARecordIsTheActor(t *testing.T) {
	const seatCols = `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"id","title":"I","source":"record","field":"id"}]`
	const noteCols = `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"o","title":"O","source":"record","field":"owner_id"}]`
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			one := w.make("seats", `{"user":"one"}`)
			two := w.make("seats", `{"user":"two"}`)
			none := w.make("notes", `{"title":"none"}`)
			own := w.make("notes", `{"title":"own","owner_id":"`+one+`"}`)
			other := w.make("notes", `{"title":"other","owner_id":"`+two+`"}`)
			if code, body := w.call("ann", "POST", "/notes", `{"title":"nil","owner_id":"00000000-0000-0000-0000-000000000000"}`); code == 201 || code >= 500 {
				t.Fatalf("a record holds the nil UUID: %d %s", code, body)
			}
			w.rows("seat", seatCols, rowJSON("own", "allow", `"action":{"in":["get","list"]},"id":{"eq":{"ref":"$actor.id"}}`))
			list := func(tok, path string) []string {
				t.Helper()
				code, out := w.call(tok, "GET", path, "")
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
					if code, _ := w.call(tok, "GET", "/seats/"+id, ""); code != want {
						t.Fatalf("%s gets %s: %d, want %d", tok, id, code, want)
					}
				}
				if code, _ := w.call("mona", "GET", "/seats/"+id, ""); code != 404 {
					t.Fatalf("mona gets %s: %d", id, code)
				}
			}
			if got := list("mona", "/seats"); len(got) != 0 {
				t.Fatalf("mona lists %v", got)
			}
			// a deny row on an optional reference: a NULL one is denied, whoever the actor is
			recRules.Store("seat", z0.Rule(recAllow)) // a patch checks the owner it keeps as the actor sees it
			tags := map[string]string{none: w.tag("ann", "/notes/"+none), own: w.tag("ann", "/notes/"+own), other: w.tag("ann", "/notes/"+other)}
			w.rows("note", noteCols, rowJSON("all", "allow", `"action":{"in":["get","list","patch"]}`),
				rowJSON("mine", "deny", `"action":{"in":["get","list","patch"]},"o":{"eq":{"ref":"$actor.id"}}`))
			for tok, want := range map[string]string{"mona": "[other own]", one: "[other]", upper: "[other]", two: "[own]"} {
				if got := w.sorted(tok); got != want {
					t.Fatalf("%s lists %s, want %s", tok, got, want)
				}
			}
			for tok, codes := range map[string]map[string]bool{"mona": {none: false, own: true, other: true}, one: {none: false, own: false, other: true}, upper: {none: false, own: false, other: true}} {
				for id, allowed := range codes {
					c, _ := w.call(tok, "PATCH", "/notes/"+id, `{"title":"p"}`, "If-Match", tags[id])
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
