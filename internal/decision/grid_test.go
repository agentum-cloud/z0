// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

func gridApp() App {
	return AppOf(model.Link([]model.Resource{{Name: "bill", Plural: "bills", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "stage", Type: model.String}, {Name: "member", Type: model.String, Optional: true}}, Actions: []model.Action{{Name: "approve", Field: "stage", To: "done"}}}}))
}

const gridTable = `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[`

// wideApp is gridApp with a bill of n fields.
func wideApp(n int) App {
	r := gridApp().Resources["bill"]
	for i := len(r.Fields); i < n; i++ {
		r.Fields = append(r.Fields, model.Field{Name: fmt.Sprintf("field_%d", i), Type: model.String})
	}
	return AppOf(model.Link([]model.Resource{r}))
}

// manyRows is a table of 200 rows that name ten people.
func manyRows() []byte {
	var rows []string
	for i := range 200 {
		rows = append(rows, fmt.Sprintf(`{"key":"r%d","when":{"all":[{"field":"$actor.id","eq":"person%d"},{"field":"$request.action","eq":"%s"},{"field":"amount","lte":%d}]},"then":{"effect":"allow"}}`, i, i%10, []string{"approve", "get", "list", "patch"}[i/10%4], i))
	}
	return []byte(gridTable + strings.Join(rows, ",") + `]}`)
}

// idleRows is a table of n rows of which all but the first open nothing.
func idleRows(n int) []byte {
	rows := []string{`{"key":"no","then":{"effect":"deny"}}`}
	for i := 1; i < n; i++ {
		rows = append(rows, fmt.Sprintf(`{"key":"r%d","then":{"effect":"allow"}}`, i))
	}
	return []byte(gridTable + strings.Join(rows, ",") + `]}`)
}

func BenchmarkSave(b *testing.B) {
	for _, c := range []struct {
		name   string
		fields int
		table  []byte
	}{{"200 rows, 3 fields", 3, manyRows()}, {"200 rows, 25 fields", 25, manyRows()}, {"200 rows, 60 fields", 60, manyRows()}, {"1000 idle rows", 3, idleRows(1000)}} {
		cat := wideApp(c.fields)
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				if _, err := CheckDecisionTable(cat, "bill", c.table); err != nil {
					b.Fatal(err)
				}
			}
		})
		p := PlanOf(cat, "bill", c.table)
		b.Run(c.name+", the warning alone", func(b *testing.B) {
			for b.Loop() {
				p.idle(newWork())
			}
		})
	}
}

// The work of the warning is the rows times the cells: a row is looked at
// three times in a cell at most, and a condition is bound once for a value,
// however wide the resource is and however many rows open nothing.
func TestTheWarningLooksAtEachRowOnceACell(t *testing.T) {
	t.Parallel()
	var bound []int
	for _, c := range []struct {
		fields, told int
		table        []byte
	}{{3, 0, manyRows()}, {25, 0, manyRows()}, {60, 0, manyRows()}, {3, idleTold, idleRows(1000)}} {
		p, w, cells := PlanOf(wideApp(c.fields), "bill", c.table), newWork(), 0
		ids, _ := callers(p)
		p.grid(newWork(), ids, func(caller, question) { cells++ })
		if got := p.idle(w); len(got) != c.told {
			t.Errorf("%d rows: %d warnings", len(p.rows), len(got))
		}
		if most := len(p.rows) * cells; w.visited < most || w.visited > 3*most || w.bound > most/10 {
			t.Errorf("%d rows, %d fields, %d cells: %d looks and %d binds", len(p.rows), c.fields, cells, w.visited, w.bound)
		}
		bound = append(bound, w.bound)
	}
	if bound[0] == 0 || bound[0] != bound[1] || bound[1] != bound[2] || bound[3] != 0 {
		t.Errorf("binds: %v", bound)
	}
	p, w := PlanOf(gridApp(), "bill", idleRows(1001)), newWork()
	if p.Closed != "" || p.idle(w) != nil || w.visited != 0 || touched(p, p, nil) != nil {
		t.Error("a table over the bound is compared")
	}
}

func TestIdleAtSave(t *testing.T) {
	t.Parallel()
	d, err := CheckDecisionTable(gridApp(), "bill", []byte(gridTable+`{"key":"all","then":{"effect":"allow"}},{"key":"again","then":{"effect":"allow"}}]}`))
	if err != nil || len(d.Warnings) != 1 || d.Warnings[0].Code != "row_idle" {
		t.Fatalf("duplicate: %v %v", d.Warnings, err)
	}
}

// A version keeps the keys of the rows that are why a row is idle, an empty
// list too. Another warning has no such member.
func TestAVersionKeepsWhyARowIsIdle(t *testing.T) {
	t.Parallel()
	var rs []model.Resource
	for _, r := range gridApp().Resources {
		rs = append(rs, r)
	}
	var table any
	if err := json.Unmarshal([]byte(gridTable+`{"key":"no","when":{"field":"member","eq":"x"},"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}},{"key":"again","then":{"effect":"allow"}},`+
		`{"key":"nobody","when":{"field":"$request.action","ne":{"ref":"$request.action"}},"then":{"effect":"allow"}}]}`), &table); err != nil {
		t.Fatal(err)
	}
	set, err := New(rs, nil, Options{}).spec().Check(t.Context(), model.Request{Op: model.OpCreate}, map[string]any{"resource": "bill"}, map[string]any{"table": table})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]any{}
	for _, w := range set["warnings"].([]any) {
		w := w.(map[string]any)
		if keys, has := w["by"]; has != (w["code"] == "row_idle") {
			t.Errorf("%v", w)
		} else if has {
			by[w["field"].(string)] = keys
		}
	}
	if fmt.Sprint(by) != "map[/rows/2:[all] /rows/3:[]]" {
		t.Error(by)
	}
}

func gridPlan(t *testing.T, rows string) *Plan {
	t.Helper()
	p := PlanOf(gridApp(), "bill", []byte(gridTable+rows+`]}`))
	if p.Closed != "" {
		t.Fatal(rows, p.Closed)
	}
	return p
}

func TestGridControls(t *testing.T) {
	t.Parallel()
	const (
		all    = `{"key":"all","then":{"effect":"allow"}}`
		public = `{"key":"all","anonymous":true,"then":{"effect":"allow"}}`
		bob    = `{"key":"bob","when":{"all":[{"field":"$actor.id","eq":"bob"},{"field":"$request.action","eq":"approve"},{"field":"amount","lte":100}]},"then":{"effect":"allow"}}`
		carol  = `{"key":"carol","when":{"field":"$actor.id","eq":"carol"},"then":{"effect":"allow"}}`
		except = `{"key":"except","when":{"not":{"field":"$actor.id","eq":"carol"}},"then":{"effect":"allow"}}`
		absent = `{"key":"absent","when":{"field":"$actor.present","eq":false},"then":{"effect":"allow"}}`
	)
	denyCarol := strings.Replace(carol, "allow", "deny", 1)
	plan := func(rows ...string) *Plan { return gridPlan(t, strings.Join(rows, ",")) }
	empty := plan()
	for _, c := range []struct {
		old, next                 *Plan
		who, actor, before, after string
		count                     int
	}{
		{empty, plan(bob), "named", "bob", certainNo, uncertain, 8},
		{plan(bob), plan(strings.Replace(bob, "100", "200", 1)), "named", "bob", uncertain, uncertain, 8},
		{empty, plan(absent), "no_actor", "", certainNo, certainYes, 1},
		{empty, plan(except), "others", "", certainNo, certainYes, 8},
		{plan(public), plan(public, denyCarol), "visitor", "", certainYes, certainNo, 10},
		{plan(all), plan(public), "visitor", "", certainNo, certainYes, 1},
		{plan(carol), plan(carol, all), "others", "", certainNo, certainYes, 9}, // (and carol may do what she could)
		{empty, plan(strings.Replace(bob, `{"field":"$actor.id","eq":"bob"},`, "", 1)), "others", "", certainNo, uncertain, 9},
		{empty, plan(strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$request.handler","ne":"mail"`, 1)), "others", "", certainNo, uncertain, 9},
		{empty, plan(strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$request.token","eq":null`, 1)), "no_actor", "", certainNo, uncertain, 9},
		{empty, plan(strings.Replace(carol, `"carol"},"then"`, `{"ref":"$request.kind"}},"then"`, 1)), "named", "unknown", certainNo, certainYes, 8},
	} {
		got := touched(c.old, c.next, nil)
		if len(got) != c.count || !slices.ContainsFunc(got, func(v touch) bool {
			return v.Who == c.who && v.Actor == c.actor && v.Before == c.before && v.After == c.after && slices.Contains(v.Actions, "approve")
		}) {
			t.Errorf("%+v: %+v", c, got)
		}
		if c.actor == "bob" {
			for _, v := range got {
				if v.Actor != "bob" || !slices.Equal(v.Actions, []string{"approve"}) {
					t.Fatal(v)
				}
			}
		}
	}
	if got := touched(plan(all, carol), plan(strings.Replace(carol, "carol", "new", 1), all), nil); got == nil || len(got) > 0 {
		t.Fatal(got)
	}
	many := func(n int) string {
		return strings.Replace(carol, `"eq":"carol"`, `"in":["`+strings.Join(strings.Split("0123456789A"[:n], ""), `","`)+`"]`, 1)
	}
	for _, rows := range []string{many(11), strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$request.kind","eq":{"ref":"$actor.id"}`, 1), strings.Replace(carol, `"eq":"carol"`, `"eq":{"ref":"$actor.id"}`, 1)} {
		p := plan(all, rows)
		if touched(empty, p, nil) != nil || len(p.idle(newWork())) != 0 {
			t.Fatal("unbounded grid", rows)
		}
	}
	if touched(empty, plan(many(10)), nil) == nil {
		t.Error("ten names are asked")
	}
	// Bob beside a rule by who made the record. For him alone a step opens, and
	// what he could read of his own he may now read of others too.
	mine := `{"key":"mine","when":{"all":[{"field":"$request.kind","in":["person","agent"]},{"field":"$request.action","in":["get","list"]},{"field":"member","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	reads := strings.Replace(bob, `"eq":"approve"`, `"in":["get","list","approve"]`, 1)
	person := `{"key":"persons","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}}`
	for _, v := range touched(plan(person, mine), plan(person, mine, reads), []string{"amount", "stage"}) {
		want := []string{certainNo, uncertain}
		if !slices.Contains(v.Actions, "approve") && (v.Kind == "person" || v.Kind == "agent") {
			want[0] = uncertain
		}
		if v.Actor != "bob" || v.Before != want[0] || v.After != want[1] || len(v.Fields) > 0 || slices.Contains(v.Actions, "approve") && v.Kind != "person" {
			t.Errorf("own and bob: %+v", v)
		}
	}
	// Somebody with no id has no kind, and made nothing.
	byKind := `{"key":"kind","when":{"field":"$request.kind","in":["person","agent"]},"then":{"effect":"allow"}}`
	own := `{"key":"own","anonymous":true,"when":{"any":[{"field":"member","eq":{"ref":"$actor.id"}},{"field":"stage","ne":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	for _, v := range append(touched(empty, plan(byKind), nil), touched(empty, plan(own), nil)...) {
		if v.Who != "named" && v.Who != "others" {
			t.Errorf("no id: %+v", v)
		}
	}
	if got := plan(byKind, strings.Replace(strings.Replace(byKind, `"kind"`, `"visitors"`, 1), `"key"`, `"anonymous":true,"key"`, 1)).idle(newWork()); len(got) != 1 {
		t.Errorf("no visitor has a kind: %+v", got)
	}
	// Who may do all by one row may be told fields apart by another. A field
	// open on both sides may have changed there.
	stage := strings.Replace(all, `"allow"`, `"allow","fields":["stage"]`, 1)
	upTo := func(n string) string {
		return `{"key":"up","when":{"field":"amount","lte":` + n + `},"then":{"effect":"allow"}}`
	}
	for _, v := range touched(plan(stage, upTo("100")), plan(stage, upTo("200")), []string{"stage", "member"}) {
		if v.Before != certainYes || v.After != certainYes || !slices.Equal(v.Fields, []string{"member"}) {
			t.Errorf("a field behind a limit: %+v", v)
		}
	}
	if len(touched(plan(stage, upTo("100")), plan(stage, upTo("200")), []string{"stage", "member"})) == 0 {
		t.Error("a limit lifted beside a list of fields is left out")
	}
	// A changed row that does not give the field tells nothing of it.
	memberOver := strings.Replace(upTo("1"), `"allow"`, `"allow","fields":["member"]`, 1)
	stageOver := strings.Replace(strings.Replace(upTo("3"), `"allow"`, `"allow","fields":["stage"]`, 1), `"up"`, `"more"`, 1)
	if got := touched(plan(stage, memberOver), plan(stage, memberOver, stageOver), []string{"stage", "member"}); got == nil || len(got) > 0 {
		t.Errorf("a field that no changed row gives: %+v", got)
	}
	// Where a step opens for some fields alone, they are named.
	own2 := `{"key":"mine","when":{"field":"member","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}`
	for _, c := range []struct {
		old, next *Plan
		want      []string
	}{{empty, plan(stage), []string{"stage"}}, {plan(own2), plan(own2, stage), []string{"stage"}}, {empty, plan(stageOver), []string{"stage"}}, {empty, plan(all), nil}, {plan(stage), empty, nil}} {
		for _, v := range touched(c.old, c.next, []string{"stage", "member"}) {
			if v.Before != v.After && v.Kind == "person" && !slices.Equal(v.Fields, c.want) {
				t.Errorf("opened for %v: %+v", c.want, v)
			}
		}
	}
	// What a request does not say is no unknown: only what was not asked is.
	noMail := plan(`{"key":"mail","when":{"field":"$request.handler","eq":"mail"},"then":{"effect":"deny"}}`, all)
	if got := noMail.access(FactsOf(noMail.res, model.Request{Actor: "bob", Kind: model.KindPerson, Op: model.OpGet}, Credential{Held: true}), nil); got != certainYes {
		t.Errorf("a request through no module: %s", got)
	}
	if _, err := CheckDecisionTable(gridApp(), "bill", oneRow(allow, `{"field":"$actor.id","lt":"x"}`)); err == nil {
		t.Error("an order on ids")
	}
	owner := plan(strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$actor.owner","eq":true`, 1))
	if owner.access(Facts{present: true, actor: "bob"}, nil) != uncertain {
		t.Error("unknown owner")
	}
	yes := true
	if owner.access(Facts{present: true, actor: "bob", owner: &yes}, nil) != certainYes || owner.access(Facts{actor: ""}, nil) != certainNo {
		t.Error("an owner, and nobody")
	}
	limited := strings.Replace(all, `"allow"`, `"allow","fields":["stage"]`, 1)
	high := `{"key":"high","when":{"field":"amount","gt":80},"then":{"effect":"deny"}}`
	for _, c := range []struct {
		p   *Plan
		key string
	}{
		{plan(all, bob), "all"}, {plan(strings.Replace(all, "allow", "deny", 1), bob), "all"},
		{plan(limited, bob), ""}, {plan(except, all), "all"}, {plan(high, bob), ""}, {plan(all, strings.Replace(public, "all", "public", 1)), "public"},
		{plan(public, denyCarol), ""}, {plan(denyCarol, absent), "carol"}, {plan(high, all), ""},
	} {
		got := c.p.idle(newWork())
		if c.key == "" && len(got) != 0 || c.key != "" && (len(got) != 1 || !slices.Equal(got[0].By, []string{c.key})) {
			t.Errorf("%s: %+v", c.key, got)
		}
	}
}

func TestGridAgainstRowJudge(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(71, 43))
	cat := gridApp()
	atoms := []string{`{"field":"$actor.id","eq":"bob"}`, `{"field":"$actor.id","ne":"carol"}`, `{"field":"$actor.present","eq":false}`, `{"field":"$request.token","eq":null}`, `{"field":"$request.action","in":["approve","get"]}`, `{"field":"$actor.owner","eq":true}`, `{"field":"$request.handler","ne":"mail"}`, `{"field":"amount","lte":100}`, `{"field":"$request.anonymous","eq":true}`, `{"field":"$request.kind","eq":"unknown"}`,
		`{"field":"member","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","ne":{"ref":"$actor.id"}}`, `{"field":"$input.word","eq":"a"}`, `{"field":"$input.me","eq":"bob"}`}
	pick := func() string { return atoms[rng.IntN(len(atoms))] }
	head := strings.Replace(gridTable, `"rows"`, `"inputs":[{"name":"word","value":"a"},{"name":"me","value":{"ref":"$actor.id"}}],"rows"`, 1)
	fields, compared := []string{"amount", "stage", "member"}, 0
	for trial := 0; compared < 1000/raceScale; trial++ { // (one at a time: the detector finds no more in more of them)
		var rows []string
		for i := range 2 + rng.IntN(5) {
			when := pick()
			switch rng.IntN(4) {
			case 1:
				when = `{"not":` + when + `}`
			case 2:
				when = `{"all":[` + when + "," + pick() + `]}`
			case 3:
				when = `{"any":[` + when + "," + pick() + `]}`
			}
			then, mark := `"deny"`, ""
			if rng.IntN(3) > 0 {
				then = []string{`"allow"`, `"allow","fields":["stage"]`, `"allow","fields":["member","amount"]`}[rng.IntN(3)]
				if rng.IntN(2) == 0 {
					mark = `"anonymous":true,`
				}
			}
			rows = append(rows, fmt.Sprintf(`{"key":"r%d",%s"when":%s,"then":{"effect":%s}}`, i, mark, when, then))
		}
		d, err := CheckDecisionTable(cat, "bill", []byte(head+strings.Join(rows, ",")+`]}`))
		if f, _ := faultOf(err); f.Code == FaultTooMany { // three lists of fields join too deep
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		compared++
		// A row more, a row less, or another row in the place of one.
		before, after, kept := d.Table, d.Table, d.Table
		at := rng.IntN(len(d.Rows))
		other := d.Rows[(at+1)%len(d.Rows)]
		other.Key, other.Then, other.Anonymous = "other", Then{Effect: allow}, false
		switch trial % 3 {
		case 0:
			before.Rows = d.Rows[:len(d.Rows)-1]
		case 1:
			after.Rows = slices.Delete(slices.Clone(d.Rows), at, at+1)
		case 2:
			after.Rows = slices.Clone(d.Rows)
			after.Rows[at] = other
		}
		kept.Rows = nil
		for i, r := range d.Rows {
			if !slices.ContainsFunc(d.Warnings, func(w Warning) bool { return w.Code == "row_idle" && w.Field == fmt.Sprintf("/rows/%d", i) }) {
				kept.Rows = append(kept.Rows, r)
			}
		}
		a, b := Compile(cat, cat.Resources["bill"], before), Compile(cat, cat.Resources["bill"], after)
		changes := touched(a, b, fields)
		for i, id := range []string{"bob", "carol", "dave", "", ""} {
			owner := id != "" && rng.IntN(2) == 0
			req := model.Request{Actor: id, Anonymous: i == 3, Op: []model.Op{model.OpGet, model.OpList, model.OpPatch}[rng.IntN(3)], At: time.Unix(1, 0)}
			if id != "" {
				req.Kind = model.Kind(Kinds[rng.IntN(len(Kinds))])
			}
			if rng.IntN(3) == 0 {
				req.Op, req.Action = model.OpPatch, "approve"
			}
			if rng.IntN(2) == 0 {
				req.Handler = "mail"
			}
			cr := Credential{Owner: &owner, Held: true, Kind: []string{"session", ""}[rng.IntN(2)]}
			judge, _, err := RowJudge(cat, d.Table, nil, req, cr, model.Record{"amount": rng.IntN(201), "member": []any{"bob", "erin", nil}[rng.IntN(3)], "created_by": "carol"})
			if err != nil {
				t.Fatal(err)
			}
			values := map[string]model.Tri{}
			for _, r := range append(slices.Clone(d.Rows), other) {
				if values[r.Key], err = judge(r); err != nil {
					t.Fatal(err)
				}
			}
			allows := func(table Table, field string) (yes bool) {
				for _, r := range table.Rows {
					switch v := values[r.Key]; {
					case r.Then.Effect == deny && v != model.TriFalse:
						return false
					case r.Then.Effect == allow && v == model.TriTrue && (!req.Anonymous || r.Anonymous):
						yes = yes || field == "" || !r.Then.HasFields || slices.Contains(r.Then.Fields, field)
					}
				}
				return yes
			}
			facts := FactsOf(b.res, req, cr)
			wrong := func(word string, actual bool) bool {
				return word == certainYes && !actual || word == certainNo && actual
			}
			who := "others"
			ids, _ := callers(a, b)
			if slices.Contains(ids[:len(ids)-1], id) {
				who = "named"
			} else if req.Anonymous {
				who = "visitor"
			} else if id == "" {
				who = "no_actor"
			}
			cell := slices.IndexFunc(changes, func(c touch) bool {
				return c.Who == who && (who != "named" || c.Actor == id) && c.Owner == owner && c.Kind == facts.kind && slices.Contains(c.Actions, facts.action)
			})
			for _, field := range append([]string{""}, fields...) {
				var asked []string
				if field != "" {
					asked = []string{field}
				}
				was, is := allows(before, field), allows(after, field)
				bad := wrong(a.access(facts, asked), was) || wrong(b.access(facts, asked), is) || allows(d.Table, field) != allows(kept, field)
				if cell < 0 {
					bad = bad || was != is
				} else if c := changes[cell]; field == "" {
					bad = bad || wrong(c.Before, was) || wrong(c.After, is)
				} else if c.Before == certainYes && c.After == certainYes && !slices.Contains(c.Fields, field) {
					bad = bad || was != is
				}
				if bad {
					t.Fatalf("%d %q %+v %v\nwarned %+v\ntouched %+v", trial, field, req, rows, d.Warnings, changes)
				}
			}
		}
	}
}

func TestNestedInputChecks(t *testing.T) {
	t.Parallel()
	const sum = `{"sum":{"resource":"bill","field":"amount","where":{"field":"member","eq":%s}}}`
	for _, c := range []struct{ rest, value, refused string }{
		{"100", `"somebody"`, ""},
		{"100", `{"ref":"$record.member"}`, "/inputs/0/value/-/1"},
		// The sum runs once a request, whatever stands beside it.
		{`{"ref":"$record.amount"}`, `{"ref":"$actor.id"}`, ""},
		{`{"min":[` + fmt.Sprintf(sum, `{"ref":"$record.member"}`) + `,1]}`, `"somebody"`, "/inputs/0/value/-/0/min/0"},
	} {
		raw := strings.Replace(gridTable, `"rows"`, `"inputs":[{"name":"rest","value":{"-":[`+c.rest+`,`+fmt.Sprintf(sum, c.value)+`]}}],"rows"`, 1) + `{"key":"test","when":{"field":"$input.rest","gt":0},"then":{"effect":"allow"}}]}`
		d, err := CheckDecisionTable(gridApp(), "bill", []byte(raw))
		if c.refused != "" {
			if f, ok := faultOf(err); !ok || f.Code != "unindexed_read" || f.Field != c.refused {
				t.Errorf("%s: %v", raw, err)
			}
		} else if err != nil || !slices.ContainsFunc(d.Warnings, func(w Warning) bool { return w.Code == "unindexed_read" && w.Field == "/inputs/0/value/-/1" }) ||
			!slices.ContainsFunc(d.Warnings, func(w Warning) bool {
				return w.Code == "null_unguarded" && w.Field == "/inputs/0/value/-/1/sum/where"
			}) {
			t.Error(raw, err, d.Warnings)
		}
	}
}

// What the page of a rule lists is saved, and what it does not is refused, by
// the save itself of a table of one row.
func TestRuleCatalogueMatchesSaves(t *testing.T) {
	t.Parallel()
	// What a field of each kind takes, and what $old and $new take beside it.
	const equal, listed, ordered = "eq ne", "in not_in", "gt gte lt lte"
	kinds := map[string][2]string{
		"string": {equal + " " + listed + " intersects subset superset"}, "email": {equal + " " + listed}, "ref": {equal + " " + listed},
		"int": {equal + " " + ordered, listed}, "decimal": {equal + " " + ordered, listed}, "time": {equal + " " + ordered, listed}, "date": {equal + " " + ordered, listed},
		"text": {equal, listed}, "bool": {equal, listed}, "phone": {equal, listed}, "url": {equal, listed}, "domain": {equal, listed}, "ip": {equal, listed}, "cidr": {equal, listed},
		"json": {}, "file": {}, "strings": {},
	}
	fields := []model.Field{{Name: "total", Type: model.Int, Generated: true}, {Name: "secret", Type: model.String, Secret: true}, {Name: "stage", Type: model.String, Enum: []string{"new", "done"}}}
	for _, kind := range slices.Sorted(maps.Keys(model.Types)) {
		fields = append(fields, model.Field{Name: "of_" + model.Types[kind].Name, Type: kind, Optional: true, Target: "bill"})
	}
	cat := AppOf(model.Link([]model.Resource{{Name: "bill", Plural: "bills", Fields: fields, Actions: []model.Action{{Name: "approve", Field: "stage", To: "done"}}}}))
	r := cat.Resources["bill"]
	saves := func(name, op string, value any, action string) bool {
		when, _ := json.Marshal(model.Record{"all": []any{model.Record{"field": "$request.action", "eq": action}, model.Record{"field": name, op: value}}})
		_, err := saved(CheckDecisionTable(cat, "bill", oneRow(deny, string(when))))
		return err == nil
	}
	seen := map[string]ruleName{}
	for _, n := range ruleNames(cat, r) {
		if _, twice := seen[n.Name]; twice {
			t.Errorf("%s stands twice", n.Name)
		}
		seen[n.Name] = n
		places := n.Places
		if len(places) == 0 {
			places = []string{"bare"}
		}
		asked := []string{"get", "patch"}
		if n.Refused != nil {
			asked = actions(r)
		}
		for _, place := range places {
			for _, op := range condition.Comparisons() {
				for _, a := range asked {
					want := (slices.Contains(n.Cmps, string(op)) || slices.Contains(n.Also[place], string(op))) && !slices.Contains(n.Refused[place], a)
					if saves(fieldPlaces[place]+n.Name, string(op), n.sample(op), a) != want {
						t.Errorf("%s %s %s %s: want %t", place, n.Name, op, a, want)
					}
				}
			}
		}
	}
	for _, one := range model.Types {
		n, want := seen["of_"+one.Name], kinds[one.Name]
		words := func(ops []string) string { return strings.Join(slices.Sorted(slices.Values(ops)), " ") }
		sorted := func(ops string) string { return words(strings.Fields(ops)) }
		if _, known := kinds[one.Name]; !known || n.Kind != "" && n.Kind != one.Name || words(n.Cmps) != sorted(want[0]) || words(n.Also["old"]) != sorted(want[1]) || words(n.Also["new"]) != sorted(want[1]) || n.Also["bare"] != nil {
			t.Errorf("%s: %+v, want %q", one.Name, n, want)
		}
	}
	for _, name := range []string{"created_by", "$actor.id", "$actor.via", "$request.approval_request", "$request.kind", "$request.handler"} {
		if len(seen[name].Cmps) == 0 {
			t.Error("missing", name)
		}
	}
	total := seen["total"]
	if !seen["of_int"].Empty || total.Empty || !slices.Contains(total.Refused["bare"], "patch") || !slices.Contains(total.Refused["new"], "patch") || slices.Contains(total.Refused["bare"], "get") || total.Refused["old"] != nil ||
		!slices.Equal(seen["$request.kind"].Enum, Kinds) || !slices.Equal(seen["stage"].Enum, []string{"new", "done"}) {
		t.Fatal(seen)
	}
	for _, name := range []string{"secret", "$request.handler_ref", "$request.writers", "$actor.nobody"} {
		if _, ok := seen[name]; ok || saves(name, "eq", nil, "get") || saves("$new."+name, "eq", nil, "get") {
			t.Error(name)
		}
	}
}

// A request about a file is judged as the get, the create or the update that it is, so a row that named it would never count: none is offered, and a save says which name is meant.
func TestTheOperationsOfAFileAreNoActionsOfARow(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{{Name: "deed", Plural: "deeds", Fields: []model.Field{{Name: "scan", Type: model.File, Optional: true}}, Actions: []model.Action{{Name: "open_up"}}}})
	deed := cat.Resources["deed"]
	if got := deed.FileOps(); len(got) != 3 {
		t.Errorf("the operations of a file are %v", got)
	}
	offered := ruleNames(cat, deed)
	action := offered[slices.IndexFunc(offered, func(n ruleName) bool { return n.Name == "$request.action" })]
	for name, as := range map[string]string{"upload_scan": "create or update", "download_scan": "get", "open_scan": "get"} {
		if deed.FileOps()[name] == nil || slices.Contains(action.Enum, name) {
			t.Errorf("%s is offered: %v", name, action.Enum)
		}
		_, err := saved(CheckDecisionTable(cat, "deed", oneRow(allow, `{"field":"$request.action","in":["get","`+name+`"]}`)))
		if err == nil || !strings.Contains(err.Error(), "the rules are asked about it as "+as+", name that") {
			t.Errorf("%s: %v", name, err)
		}
		if name != "upload_scan" && !slices.Contains(deed.EvaluateVocab(), name) {
			t.Errorf("%s is tried no more", name)
		}
	}
	for _, when := range []string{`{"field":"$request.action","eq":"download_nothing"}`, `{"field":"$request.kind","eq":"download_scan"}`} { // no such operation, and no kind of caller
		if _, err := saved(CheckDecisionTable(cat, "deed", oneRow(allow, when))); err == nil || !strings.Contains(err.Error(), "is no value of $request.") {
			t.Errorf("%s: %v", when, err)
		}
	}
	if !slices.Contains(action.Enum, "open_up") {
		t.Errorf("an action of the application is not offered: %v", action.Enum)
	}
}

// The rows of a Private resource read who asks and no record, so nothing of a record is listed; and each name that is, a save of its table takes.
func TestThePageOfAPrivateResourceListsNoRecord(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{{Name: "secret_key", Plural: "secret_keys", Private: true, Writers: true, Fields: []model.Field{{Name: "label", Type: model.String}}}})
	names := ruleNames(cat, cat.Resources["secret_key"])
	seen := map[string]bool{}
	for _, n := range names {
		seen[n.Name] = true
		if n.Places != nil || !strings.HasPrefix(n.Name, "$") {
			t.Errorf("%s is of the record", n.Name)
		}
		if _, err := saved(CheckDecisionTable(cat, "secret_key", oneRow(deny, `{"field":"`+n.Name+`","eq":null}`))); err != nil {
			t.Errorf("%s is listed and refused: %v", n.Name, err)
		}
	}
	if !seen["$actor.id"] || !seen["$request.kind"] || seen["$request.writers"] {
		t.Error(names)
	}
	open := cat.Resources["secret_key"]
	open.Private = false // the same with a page of its own is told who wrote a record
	if names = ruleNames(cat, open); !slices.ContainsFunc(names, func(n ruleName) bool { return n.Name == "$request.writers" }) {
		t.Error(names)
	}
}

func TestTableGrammarUsesDeclaredKinds(t *testing.T) {
	t.Parallel()
	var doc struct {
		Table struct {
			Properties struct {
				Inputs struct {
					Items struct {
						OneOf []struct {
							Properties struct{ Type struct{ Enum []string } }
						}
					}
				}
			}
		} `json:"z0_decision_table"`
		Value struct {
			AnyOf []struct {
				Names struct{ Enum []string } `json:"propertyNames"`
			}
		} `json:"z0_input_value"`
	}
	if err := json.Unmarshal(tableSchema, &doc); err != nil {
		t.Fatal(err)
	}
	kinds := doc.Table.Properties.Inputs.Items.OneOf[1].Properties.Type.Enum
	if !slices.Equal(kinds, model.DecisionParams()) {
		t.Fatal(kinds)
	}
	for _, kind := range kinds {
		raw := `{"hit":"FIRST","inputs":[{"name":"x","type":"` + kind + `"}],"outputs":[{"name":"y","type":"bool"}],"rows":[]}`
		if _, err := CheckDecisionTable(gridApp(), "", []byte(raw)); err != nil {
			t.Error(kind, err)
		}
	}
	var calls []string
	for _, form := range doc.Value.AnyOf {
		calls = append(calls, form.Names.Enum...)
	}
	for _, fn := range model.Functions() {
		if !slices.Contains(calls, string(fn)) {
			t.Error(fn)
		}
	}
}
