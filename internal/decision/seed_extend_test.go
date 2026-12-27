// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// CheckSeeds of the entries marked extend, and the merge the judge takes.

const (
	baseR   = `{"name":"r","resource":"r","table":{"hit":"PRIORITY","inputs":[{"name":"n","value":1}],"rows":[{"key":"a","then":{"effect":"allow"}}]}}`
	rowB    = `{"key":"b","then":{"effect":"allow"}}`
	extendB = `{"name":"x","resource":"r","extend":true,"table":{"rows":[` + rowB + `]}}`
)

func docs(s ...string) []SeedDoc {
	out := make([]SeedDoc, len(s))
	for i, d := range s {
		out[i].JSON = []byte("[" + d + "]")
	}
	return out
}

// A row key or an input name an extend gives that its base, or an extend of it before, gives too is refused at check, naming both
// sources: an entry with its place, or core's table.
func TestS1bCollidingKeyRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		docs []SeedDoc
		want []string
	}{
		"a row of the base": {docs(baseR, `{"name":"x","resource":"r","extend":true,"table":{"rows":[{"key":"a","then":{"effect":"deny"}}]}}`),
			[]string{`the row "a" of the table of "r"`, `the entry "r" (WithSeed 1, entry 1)`, `the entry "x" (WithSeed 2, entry 1)`}},
		"an input of the base": {docs(baseR, `{"name":"x","resource":"r","extend":true,"table":{"inputs":[{"name":"n","value":2}]}}`),
			[]string{`the input "n" of the table of "r"`, `the entry "r" (WithSeed 1, entry 1)`, `the entry "x" (WithSeed 2, entry 1)`}},
		"two extends": {docs(baseR, extendB, `{"name":"y","resource":"r","extend":true,"table":{"rows":[`+rowB+`]}}`),
			[]string{`the row "b" of the table of "r"`, `the entry "x" (WithSeed 2, entry 1)`, `the entry "y" (WithSeed 3, entry 1)`}},
		"a row of core's table": {docs(`{"name":"x","resource":"flow_run","extend":true,"table":{"rows":[{"key":"owners","then":{"effect":"allow"}}]}}`),
			[]string{`the row "owners" of the table of "flow_run"`, `core's table`, `the entry "x" (WithSeed 1, entry 1)`}},
	} {
		err := CheckSeeds(c.docs)
		for _, w := range c.want {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s: err = %v, want one naming %s", name, err, w)
			}
		}
	}
}

// An extend with no table to extend, an extend that is no table, and an extend's table with more than inputs and rows are refused;
// an unmarked second entry is still refused as seeded twice. An extend of another entry, given before it, or of core's table passes.
func TestS1cExtendWithNoBaseRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		docs []SeedDoc
		want string // "" is accepted
	}{
		"no base":                   {docs(extendB), `WithSeed 1, entry 1 extends the table of "r", which no entry and not core seeds`},
		"a flow":                    {docs(`{"name":"f","extend":true,"definition":{}}`), "only a table extends another"},
		"a record":                  {docs(`{"name":"c","resource":"r","extend":true,"record":{}}`), "only a table extends another"},
		"more than inputs and rows": {docs(baseR, `{"name":"x","resource":"r","extend":true,"table":{"hit":"FIRST","rows":[]}}`), `the table of the entry "x" (WithSeed 2, entry 1) is no table to extend`},
		"a base with no rows list":  {docs(`{"name":"r","resource":"r","table":{"rows":{}}}`, extendB), `the table of the entry "r" (WithSeed 1, entry 1) is no table to extend`},
		"an unmarked second":        {docs(baseR, `{"name":"x","resource":"r","table":{"rows":[]}}`), `the resource "r" is seeded twice`},
		"an extend's name twice":    {docs(baseR, `{"name":"r","resource":"r","extend":true,"table":{"rows":[]}}`), `the name "r" is given twice`},
		// the table reader's grammar, never a looser one: a member given twice (in a base or in an extend) and a name not exact are refused
		"a base's rows twice": {docs(`{"name":"r","resource":"r","table":{"hit":"PRIORITY","rows":[{"key":"no","then":{"effect":"deny"}}],"rows":[`+rowB+`]}}`, `{"name":"x","resource":"r","extend":true,"table":{"rows":[{"key":"c","then":{"effect":"allow"}}]}}`),
			`duplicate object member name "rows"`},
		"an extend's rows twice":    {docs(baseR, `{"name":"x","resource":"r","extend":true,"table":{"rows":[{"key":"d","then":{"effect":"deny"}}],"rows":[]}}`), `duplicate object member name "rows"`},
		"an extend's Rows":          {docs(baseR, `{"name":"x","resource":"r","extend":true,"table":{"Rows":[`+rowB+`]}}`), `the table of the entry "x" (WithSeed 2, entry 1) is no table to extend`},
		"a row's key twice":         {docs(baseR, `{"name":"x","resource":"r","extend":true,"table":{"rows":[{"key":"b","key":"a","then":{"effect":"allow"}}]}}`), `duplicate object member name "key"`},
		"an entry's Extend":         {docs(baseR, `{"name":"x","resource":"r","Extend":true,"table":{"rows":[`+rowB+`]}}`), `unknown object member name "Extend"`},
		"the base after the extend": {docs(extendB, baseR), ""},
		"core's table":              {docs(`{"name":"x","resource":"flow_run","extend":true,"table":{"rows":[` + rowB + `]}}`), ""},
	} {
		err := CheckSeeds(c.docs)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want one with %q", name, err, c.want)
		}
	}
}

// The merge: the judge's seed holds one entry of the resource, the base's rows then each extend's, in the order given, wherever the
// extend stands, its reason naming each extend's rows; an extend of core's table stays apart, marked, for the declaration to merge into core's.
func TestS1aMergedTableNamesItsRows(t *testing.T) {
	t.Parallel()
	seed := seedOf(docs(extendB, baseR, `{"name":"y","resource":"r","extend":true,"table":{"inputs":[{"name":"m","value":3}],"rows":[{"key":"c","then":{"effect":"deny"}}]}}`,
		`{"name":"z","resource":"flow_run","extend":true,"table":{"rows":[`+rowB+`]}}`), nil)
	if len(seed) != 2 || seed[0].Resource != "r" || seed[0].Extend || !seed[1].Extend || seed[1].Resource != "flow_run" {
		t.Fatalf("the seed: %+v", seed)
	}
	got, want := string(seed[0].Table), `{"hit":"PRIORITY","inputs":[{"name":"n","value":1},{"name":"m","value":3}],"rows":[{"key":"a","then":{"effect":"allow"}},{"key":"b","then":{"effect":"allow"}},{"key":"c","then":{"effect":"deny"}}]}`
	if got != want {
		t.Errorf("the merged table:\n%s\nwant\n%s", got, want)
	}
	if from := sources(seed[0].from); from != `; rows added by the seed entries "x" (1 row), "y" (1 row, 1 input)` {
		t.Errorf("the rows' sources: %q", from)
	}
	core, _ := parseSeed(seedTables)
	merged, rest := extended(core, seed)
	if len(rest) != 0 {
		t.Errorf("an extend of core's table no core table took: %+v", rest)
	}
	for _, c := range merged {
		if has := strings.Contains(string(c.Table), `"key":"b"`); has != (c.Resource == "flow_run") {
			t.Errorf("core's table of %s holds the extend's row: %v", c.Resource, has)
		}
	}
	if resourcesOf(seed)["flow_run"].Name != "" {
		t.Errorf("an extend of core's table counts as a table of the app's seed")
	}
}

// The reason of a merged table's version names every extend, by its entry and its counts, and is never cut: a base with two extends
// (twelve rows, then one deny row) is named whole within the bound, the longest prefix a declaration gives included; extends whose names do
// not fit are refused at check, each named.
func TestS1ReasonNamesEveryExtend(t *testing.T) {
	t.Parallel()
	rows := make([]string, 12)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"key":"a%d","then":{"effect":"allow"}}`, i)
	}
	two := docs(baseR, `{"name":"module-a","resource":"r","extend":true,"table":{"rows":[`+strings.Join(rows, ",")+`]}}`,
		`{"name":"module-b","resource":"r","extend":true,"table":{"rows":[{"key":"no","then":{"effect":"deny"}}]}}`)
	if err := CheckSeeds(two); err != nil {
		t.Fatal(err)
	}
	from := sources(seedOf(two, nil)[0].from)
	if from != `; rows added by the seed entries "module-a" (12 rows), "module-b" (1 row)` {
		t.Errorf("the sources: %q", from)
	}
	if n := utf8.RuneCountInString(declaredReason(strings.Repeat("0", 64), "00000000-0000-4000-8000-000000000000") + from); n > maxReason {
		t.Errorf("the reason: %d characters", n)
	}
	many := []string{baseR}
	for i := range 8 {
		many = append(many, fmt.Sprintf(`{"name":"a-module-with-a-rather-long-name-%d","resource":"r","extend":true,"table":{"rows":[{"key":"m%d","then":{"effect":"allow"}}]}}`, i, i))
	}
	err := CheckSeeds(docs(many...))
	for _, w := range []string{`the entries that extend the table of "r"`, `"a-module-with-a-rather-long-name-0" (1 row)`, `"a-module-with-a-rather-long-name-7" (1 row)`, "at most 500"} {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("past the bound: %v, want one naming %s", err, w)
		}
	}
}

// A table that a module gives for a resource of core's takes nobody's place: the rows an entry adds go to core's table, whose keys alone they may not repeat,
// and never into the draft. An entry that extends a module's table for any other resource it does not declare is in the draft with it.
// Law: FirstRules.own_only
func TestAForeignTableOfCoreIsNotExtended(t *testing.T) {
	t.Parallel()
	of := func(module string, entries ...string) SeedDoc {
		return SeedDoc{Module: module, JSON: []byte("[" + strings.Join(entries, ",") + "]")}
	}
	table := func(res string) string {
		return `{"name":"their-` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","rows":[{"key":"theirs","then":{"effect":"allow"}}]}}`
	}
	add := func(res, key string) string {
		return `{"name":"more-` + res + `","resource":"` + res + `","extend":true,"table":{"rows":[{"key":"` + key + `","then":{"effect":"allow"}}]}}`
	}
	guests := of("guest", table("flow_run"), table("r"))
	seeds := []SeedDoc{guests, of("", add("flow_run", "theirs"), add("r", "b"))} // the key is the module's, whose table is not extended
	if err := CheckSeeds(seeds); err != nil {
		t.Fatal(err)
	}
	if err := CheckSeeds([]SeedDoc{guests, of("", add("flow_run", "owners"))}); err == nil || !strings.Contains(err.Error(), "core's table") {
		t.Errorf("a key of core's: %v", err)
	}
	seed := seedOf(seeds, map[string]string{"r": "host"})
	for _, e := range seed {
		if !e.Extend && (!e.foreign || strings.Contains(string(e.Table), `"key":"b"`) != (e.Resource == "r")) {
			t.Errorf("the entry of %s: foreign %t, %s", e.Resource, e.foreign, e.Table)
		}
	}
	if len(seed) != 3 || len(resourcesOf(seed)) != 0 {
		t.Errorf("%d entries, %d of them tables that may go in force; want 3 and none", len(seed), len(resourcesOf(seed)))
	}
	core, _ := parseSeed(seedTables)
	merged, _ := extended(core, seed)
	if got := string(resourcesOf(merged)["flow_run"].Table); !strings.Contains(got, `"key":"theirs"`) || !strings.Contains(got, `"key":"owners"`) {
		t.Errorf("core's table with the added row: %s", got)
	}
}
