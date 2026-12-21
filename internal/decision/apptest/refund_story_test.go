// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/decision"
)

// refund_story: a row reads an input computed from the data (the draft's approvals of a refund: here, the items of the same owner), and a
// list and a get give the same answer on PostgreSQL (a correlated subquery): a count of 2 or more admits the
// owner's items, a sum is not computed over a NULL (so the records of that owner are hidden, never let in), and one item with no owner
// leaves every count of an owner's items unknown (Cond3 null_field_refuses) unless the where says `owner ne null`. A sum reads the
// records the caller cannot read, and a sum of none is 0 (Cond3 empty_sum_zero).
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestRefundStoryACountAndASumReadOtherRecordsOnBothStores(t *testing.T) {
	sameOwner := `"where":{"field":"owner","eq":{"ref":"$record.owner"}}`
	owned := `"where":{"all":[{"field":"owner","ne":null},{"field":"owner","eq":{"ref":"$record.owner"}}]}` // FALSE on no owner
	doc := func(inputName, agg, op string, n int) string {
		input := fmt.Sprintf(`"inputs":[{"name":%q,"value":{%s}}],`, inputName, agg)
		row := RowJSON("r", "allow", anyList+fmt.Sprintf(`,{"field":"$input.%s","%s":%d}`, inputName, op, n))
		return TableJSON(input, row)
	}
	bare := doc("n", `"count":{"resource":"item",`+sameOwner+`}`, "gte", 2)
	count := doc("n", `"count":{"resource":"item",`+owned+`}`, "gte", 2)
	sum := doc("total", `"sum":{"resource":"item","field":"amount",`+owned+`}`, "gte", 9)
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := NewWorld(t)
			w.Seed([]string{"ann", "ann", "bob", "cat", "ann", "ann"}, []string{
				`{"label":"a","owner":"ann","amount":4}`,
				`{"label":"b","owner":"ann","amount":7}`,
				`{"label":"c","owner":"bob","amount":9}`,
				`{"label":"d"}`,
				`{"label":"f","owner":"cat"}`,
				`{"label":"g","owner":"cat","amount":5}`,
			})
			if c := w.Install(bare); len(HealthOf(c)) != 0 {
				t.Fatal(HealthOf(c))
			}
			same(t, "d has no owner, so no count of an owner's items is known", w.visible("ann"))
			if c := w.Install(count); len(HealthOf(c)) != 0 {
				t.Fatal(HealthOf(c))
			}
			same(t, "count of the owner's items is at least 2", w.visible("ann"), "a", "b", "f", "g")
			if c := w.Install(sum); len(HealthOf(c)) != 0 {
				t.Fatal(HealthOf(c))
			}
			// ann 4+7=11 and bob 9 reach 9; cat's sum meets a NULL amount and is not computed; d has no owner
			same(t, "sum of the owner's amounts is at least 9", w.visible("ann"), "a", "b", "c")
			for _, rec := range w.Recs { // a get agrees with the list on every record
				label, id := fmt.Sprint(rec["label"]), fmt.Sprint(rec["id"])
				code, out := w.Call("ann", "GET", "/items/"+id, "")
				want := 404
				if strings.Contains("a b c", label) {
					want = 200
				}
				if code != want && (want != 404 || code != 403) {
					t.Errorf("get %s: %d %s, want %d", label, code, out, want)
				}
			}
			// The judge's aggregate reads every live record, whatever the caller may read (assumed by Cond3 empty_sum_zero): ann may read her
			// own items alone, and a deny row over the sum of bob's amounts (9) still sees them; over no record (dan's) the sum is 0, no deny.
			for _, c := range []struct {
				owner string
				want  []string
			}{{"bob", nil}, {"dan", []string{"a", "b"}}} {
				total := `"inputs":[{"name":"t","value":{"sum":{"resource":"item","field":"amount","where":{"all":[{"field":"owner","ne":null},{"field":"owner","eq":"` + c.owner + `"}]}}}}],`
				if h := w.Install(TableJSON(total, RowJSON("mine", "allow", anyList+`,{"field":"owner","eq":"ann"}`), RowJSON("over", "deny", `{"field":"$input.t","gt":5}`))); len(HealthOf(h)) != 0 {
					t.Fatal(HealthOf(h))
				}
				same(t, "ann's items under a deny over the sum of "+c.owner+"'s", w.visible("ann"), c.want...)
				for _, rec := range w.Recs {
					if rec["label"] == "a" {
						if code, out := w.Call("ann", "GET", "/items/"+fmt.Sprint(rec["id"]), ""); (code == 200) != (c.want != nil) {
							t.Errorf("get a under a deny over the sum of %s's: %d %s", c.owner, code, out)
						}
					}
				}
			}
		})
	}
}

// The bounds of a table: the conditions (nodes), the aggregates and the nesting are counted once by Check and by compile.
func TestBoundsFaultCountsNodesAggregatesAndDepth(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	count := func(i int) string {
		return fmt.Sprintf(`{"name":"e%d","value":{"count":{"resource":"item","where":{"field":"owner","eq":{"ref":"$record.owner"}}}}}`, i)
	}
	var inputs []string
	for i := range 9 {
		inputs = append(inputs, count(i))
	}
	readAll := func(n int) string { // a row that reads the first n inputs
		var as []string
		for i := range n {
			as = append(as, fmt.Sprintf(`{"field":"$input.e%d","gte":1}`, i))
		}
		return strings.Join(as, ",")
	}
	nest := func(d int) string { // an all of d levels around one atom
		w := `{"field":"amount","gte":1}`
		for range d {
			w = `{"all":[` + w + `]}`
		}
		return w
	}
	for name, c := range map[string]struct {
		doc  string
		want string // "" for a table within the bounds
	}{
		"8 aggregates": {TableJSON(`"inputs":[`+strings.Join(inputs[:8], ",")+`],`, RowJSON("r", "allow", readAll(8))), ""},
		// nine copies of one read are one read of core (15.7 S08): one Canon
		"9 aggregates": {TableJSON(`"inputs":[`+strings.Join(inputs, ",")+`],`, RowJSON("r", "allow", readAll(9))), ""},
		// a deny row is judged by Unless, which is one level more than the groups of its row; with no allow row there is no scope at all
		"depth 4": {TableJSON("", `{"key":"r","when":`+nest(3)+`,"then":{"effect":"deny"}}`), ""},
		"depth 5": {TableJSON("", `{"key":"a","when":`+nest(1)+`,"then":{"effect":"allow"}}`, `{"key":"r","when":`+nest(4)+`,"then":{"effect":"deny"}}`), "nests"},
		"a group over the depth of a scope is refused by the parser": {TableJSON("", `{"key":"r","when":`+nest(5)+`,"then":{"effect":"allow"}}`), "deeper"},
	} {
		err := CheckOnly(cat, "item", c.doc)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want a fault with %q", name, err, c.want)
		}
		if h := HealthOf(decision.PlanOf(cat, "item", []byte(c.doc))); (len(h) == 0) != (c.want == "") {
			t.Errorf("%s: compile health %v disagrees with the check", name, h)
		}
	}
}
