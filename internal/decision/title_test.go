// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// titledRow is a row of the grid's bill with the member title as it is written, "" for none.
func titledRow(key, title, effect, when string) string {
	if title != "" {
		title = `"title":` + title + `,`
	}
	return `{"key":"` + key + `",` + title + `"when":` + when + `,"then":{"effect":"` + effect + `"}}`
}

func TestATitleIsATextForAPerson(t *testing.T) {
	t.Parallel()
	quoted := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	for name, c := range map[string]struct{ title, code string }{
		"none":                {"", ""},
		"any language":        {quoted("Hóa đơn trên 500 cần hai người"), ""},
		"120 characters":      {quoted(strings.Repeat("ộ", 120)), ""},
		"121 characters":      {quoted(strings.Repeat("ộ", 121)), FaultTooLong},
		"empty":               {`""`, FaultTooLong},
		"blank":               {quoted(" \u00a0"), FaultBadValue},
		"nothing to be seen":  {quoted("\u200b\u2060"), FaultBadValue},
		"a line break":        {quoted("two\nlines"), FaultBadValue},
		"a line separator":    {quoted("two\u2028lines"), FaultBadValue},
		"a paragraph":         {quoted("two\u2029lines"), FaultBadValue},
		"a control character": {quoted("a\u0007b"), FaultBadValue},
		"no text":             {"7", "wrong_type"},
	} {
		table := []byte(gridTable + titledRow("over", c.title, "deny", `{"field":"amount","gt":500}`) + `]}`)
		_, err := CheckDecisionTable(gridApp(), "bill", table)
		if c.code == "" && err != nil || c.code != "" && (err == nil || !strings.Contains(err.Error(), "/rows/0/title") || !strings.Contains(err.Error(), c.code)) {
			t.Errorf("%s: %v, want the fault %q at /rows/0/title", name, err, c.code)
		}
	}
	values := `{"hit":"FIRST","inputs":[{"name":"n","type":"int"}],"outputs":[{"name":"x","type":"int"}],"rows":[{"key":"a","title":"Một","then":{"x":1}}]}`
	if d, err := CheckDecisionTable(gridApp(), "", []byte(values)); err != nil || d.Rows[0].Title != "Một" {
		t.Errorf("a value table: %v", err)
	}
}

// A title says nothing to the engine: a row with another one is the same row, for whom a change touches and for a row that opens nothing.
func TestATitleSaysNothingToTheEngine(t *testing.T) {
	t.Parallel()
	const bob = `{"all":[{"field":"$actor.id","eq":"bob"},{"field":"amount","lte":100}]}`
	was, will := gridPlan(t, titledRow("bob", "", "allow", bob)), gridPlan(t, titledRow("bob", `"Everybody approves everything"`, "allow", bob))
	if got := touched(was, will, []string{"amount"}); got == nil || len(got) > 0 {
		t.Errorf("another title touches %+v", got)
	}
	// and so is a row whose number is written otherwise, in the row or in what it reads
	const reads = `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"inputs":[{"name":"limit","value":%s}],"rows":[{"key":"bob","when":{"all":[{"field":"$actor.id","eq":"bob"},{"field":"amount","lte":{"ref":"$input.limit"}},{"field":"$input.limit","ne":%s}]},"then":{"effect":"allow"}}]}`
	plan := func(limit, but string) *Plan {
		p := PlanOf(gridApp(), "bill", fmt.Appendf(nil, reads, limit, but))
		if p.Closed != "" {
			t.Fatal(p.Closed)
		}
		return p
	}
	if got := touched(plan("100.50", "7"), plan("100.5", "7.00"), nil); got == nil || len(got) > 0 {
		t.Errorf("a number with zeros at its end touches %+v", got)
	}
	if got := touched(plan("100.50", "7"), plan("100.05", "7"), nil); len(got) == 0 {
		t.Error("another number touches nobody")
	}
	twice, err := CheckDecisionTable(gridApp(), "bill", []byte(gridTable+titledRow("all", `"One"`, "allow", `{"field":"$request.kind","eq":"person"}`)+","+titledRow("again", `"Two"`, "allow", `{"field":"$request.kind","eq":"person"}`)+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	idle := 0
	for _, w := range twice.Warnings {
		if w.Code == "row_idle" && w.Field == "/rows/1" && strings.Join(w.By, " ") == "all" {
			idle++
		}
	}
	if idle != 1 {
		t.Errorf("the second of two rows that differ by their titles is not idle: %+v", twice.Warnings)
	}
}

// The default is no row: a row that is keyed so lends it no title.
func TestTheDefaultHasNoTitle(t *testing.T) {
	t.Parallel()
	p := gridPlan(t, titledRow("default", `"Only on Mondays"`, "allow", `{"field":"$actor.id","eq":"bob"}`))
	row, _, _, _, err := p.refusal(model.Request{Resource: "bill", Op: model.OpGet, Actor: "carol", At: time.Unix(1, 0)}, Credential{}, nil)
	if err != nil || row != defaultRow {
		t.Errorf("%+v, %v, want the default with no title", row, err)
	}
}

// A deny row that is true decides: nothing about the refusal is left open, and it names no row nearest.
func TestADenyRowThatIsTrueDecides(t *testing.T) {
	t.Parallel()
	p := gridPlan(t, titledRow("no-bob", `"Not Bob"`, "deny", `{"field":"$actor.id","eq":"bob"}`)+","+titledRow("all", "", "allow", `{"field":"$request.kind","eq":"person"}`))
	row, code, undecided, nearable, err := p.refusal(model.Request{Resource: "bill", Op: model.OpGet, Actor: "bob", At: time.Unix(1, 0)}, Credential{}, nil)
	if want := (model.RowName{Key: "no-bob", Title: "Not Bob"}); err != nil || row != want || code != model.CodeForbidden || undecided || nearable {
		t.Errorf("%+v %q, undecided %t, nearable %t, %v: want %+v, which decides", row, code, undecided, nearable, err, want)
	}
}
