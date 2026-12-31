// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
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

func BenchmarkCheckTwoHundredRows(b *testing.B) {
	cat := gridApp()
	var rows []string
	for i := range 200 {
		rows = append(rows, fmt.Sprintf(`{"key":"r%d","when":{"all":[{"field":"$actor.id","eq":"person%d"},{"field":"$request.action","eq":"%s"},{"field":"amount","lte":%d}]},"then":{"effect":"allow"}}`, i, i%10, []string{"approve", "get", "list", "patch"}[i/10%4], i))
	}
	raw := []byte(gridTable + strings.Join(rows, ",") + `]}`)
	for b.Loop() {
		if _, err := CheckDecisionTable(cat, "bill", raw); err != nil {
			b.Fatal(err)
		}
	}
}

func TestIdleAtSave(t *testing.T) {
	t.Parallel()
	d, err := CheckDecisionTable(gridApp(), "bill", []byte(gridTable+`{"key":"all","then":{"effect":"allow"}},{"key":"again","then":{"effect":"allow"}}]}`))
	if err != nil || len(d.Warnings) != 1 || d.Warnings[0].Code != "row_idle" {
		t.Fatalf("duplicate: %v %v", d.Warnings, err)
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
		{empty, plan(absent), "no_actor", "", certainNo, certainYes, 4},
		{empty, plan(except), "others", "", certainNo, certainYes, 8},
		{plan(public), plan(public, denyCarol), "visitor", "", certainYes, certainNo, 16},
		{plan(all), plan(public), "visitor", "", certainNo, certainYes, 16},
		{plan(carol), plan(carol, all), "named", "carol", certainYes, certainYes, 20},
		{empty, plan(strings.Replace(bob, `{"field":"$actor.id","eq":"bob"},`, "", 1)), "others", "", certainNo, uncertain, 12},
		{empty, plan(strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$request.handler","ne":"mail"`, 1)), "others", "", certainNo, uncertain, 12},
		{empty, plan(strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$request.token","eq":null`, 1)), "no_actor", "", certainNo, uncertain, 12},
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
	for _, rows := range []string{strings.Replace(carol, `"eq":"carol"`, `"in":["0","1","2","3","4","5","6","7","8","9","10"]`, 1), strings.Replace(carol, `"$actor.id","eq":"carol"`, `"member","eq":{"ref":"$actor.id"}`, 1)} {
		p := plan(all, rows)
		if touched(empty, p, nil) != nil || len(p.idle()) != 0 {
			t.Fatal("unbounded grid", rows)
		}
	}
	if _, err := CheckDecisionTable(gridApp(), "bill", oneRow(allow, `{"field":"$actor.id","lt":"x"}`)); err == nil {
		t.Error("an order on ids")
	}
	owner := plan(strings.Replace(carol, `"$actor.id","eq":"carol"`, `"$actor.owner","eq":true`, 1))
	if owner.access(Facts{present: true, actor: "bob"}, nil) != uncertain {
		t.Error("unknown owner")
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
		got := c.p.idle()
		if c.key == "" && len(got) != 0 || c.key != "" && (len(got) != 1 || !slices.Equal(got[0].By, []string{c.key})) {
			t.Errorf("%s: %+v", c.key, got)
		}
	}
}

func TestGridAgainstRowJudge(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(71, 43))
	cat := gridApp()
	atoms := []string{`{"field":"$actor.id","eq":"bob"}`, `{"field":"$actor.id","ne":"carol"}`, `{"field":"$actor.present","eq":false}`, `{"field":"$request.token","eq":null}`, `{"field":"$request.action","in":["approve","get"]}`, `{"field":"$actor.owner","eq":true}`, `{"field":"$request.handler","ne":"mail"}`, `{"field":"amount","lte":100}`, `{"field":"$request.anonymous","eq":true}`, `{"field":"$request.kind","eq":"unknown"}`}
	pick := func() string { return atoms[rng.IntN(len(atoms))] }
	for trial := range 1000 {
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
			effect, mark := "allow", ""
			if rng.IntN(3) == 0 {
				effect = "deny"
			} else if rng.IntN(2) == 0 {
				mark = `"anonymous":true,`
			}
			rows = append(rows, fmt.Sprintf(`{"key":"r%d",%s"when":%s,"then":{"effect":"%s"}}`, i, mark, when, effect))
		}
		d, err := CheckDecisionTable(cat, "bill", []byte(gridTable+strings.Join(rows, ",")+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		old := d.Table
		old.Rows = old.Rows[:len(old.Rows)-1]
		a, b := Compile(cat, cat.Resources["bill"], old), Compile(cat, cat.Resources["bill"], d.Table)
		changes := touched(a, b, nil)
		for i, id := range []string{"bob", "carol", "dave", "", ""} {
			owner := id != "" && rng.IntN(2) == 0
			req := model.Request{Actor: id, Kind: model.Kind(Kinds[rng.IntN(len(Kinds))]), Anonymous: i == 3, Op: model.OpGet, At: time.Unix(1, 0)}
			if rng.IntN(2) == 0 {
				req.Action = "approve"
			}
			if rng.IntN(2) == 0 {
				req.Handler = "mail"
			}
			cr := Credential{Owner: &owner, Held: true, Kind: "session"}
			judge, _, err := RowJudge(cat, d.Table, nil, req, cr, model.Record{"amount": rng.IntN(201)})
			if err != nil {
				t.Fatal(err)
			}
			yes, no := 0, 0
			was, idleGave := false, false
			for i, r := range d.Rows {
				if i == len(old.Rows) {
					was = yes > 0 && no == 0
				}
				if req.Anonymous && r.Then.Effect == allow && !r.Anonymous {
					continue
				}
				v, e := judge(r)
				if e != nil {
					t.Fatal(e)
				}
				if r.Then.Effect == deny && v != model.TriFalse {
					no++
				}
				if r.Then.Effect == allow && v == model.TriTrue {
					yes++
					idleGave = idleGave || slices.ContainsFunc(d.Warnings, func(w Warning) bool { return w.Code == "row_idle" && w.Field == fmt.Sprintf("/rows/%d", i) })
				}
			}
			answer := yes > 0 && no == 0
			facts := FactsOf(b.res, req, cr)
			wrong := func(word string, actual bool) bool {
				return word == certainYes && !actual || word == certainNo && actual
			}
			if got := b.access(facts, nil); wrong(got, answer) || answer && yes == 1 && idleGave {
				t.Fatalf("%d %v %v %s %+v", trial, req, rows, got, d.Warnings)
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
			at := slices.IndexFunc(changes, func(c touch) bool {
				return c.Who == who && (who != "named" || c.Actor == id) && c.Owner == owner && c.Kind == facts.kind && slices.Contains(c.Actions, facts.action)
			})
			if at < 0 && was != answer || at >= 0 && (wrong(changes[at].Before, was) || wrong(changes[at].After, answer)) {
				t.Fatalf("%d %v %v %v", trial, req, rows, changes)
			}
		}
	}
}

func TestNestedInputChecks(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`"somebody"`, `{"ref":"$record.member"}`} {
		raw := strings.Replace(gridTable, `"rows"`, `"inputs":[{"name":"rest","value":{"-":[100,{"sum":{"resource":"bill","field":"amount","where":{"field":"member","eq":`+value+`}}}]}}],"rows"`, 1) + `{"key":"test","when":{"field":"$input.rest","gt":0},"then":{"effect":"allow"}}]}`
		d, err := CheckDecisionTable(gridApp(), "bill", []byte(raw))
		if strings.Contains(value, "ref") {
			if err == nil || !strings.Contains(err.Error(), "unindexed_read") {
				t.Error(err)
			}
		} else if err != nil || !slices.Contains(codes(d), "unindexed_read") || !slices.ContainsFunc(d.Warnings, func(w Warning) bool { return w.Code == "null_unguarded" && w.Field == "/inputs/0/value/-/1/sum/where" }) {
			t.Error(err, d.Warnings)
		}
	}
}

func TestRuleCatalogueMatchesSaves(t *testing.T) {
	t.Parallel()
	cat := gridApp()
	r := cat.Resources["bill"]
	r.Fields = append(r.Fields, model.Field{Name: "total", Type: model.Int, Generated: true}, model.Field{Name: "secret", Type: model.String, Secret: true})
	cat.Resources["bill"] = r
	seen := map[string]ruleField{}
	for _, f := range ruleFields(cat, r) {
		seen[f.Name] = f
		for _, op := range condition.Comparisons() {
			for _, a := range actions(r) {
				want := slices.Contains(f.Cmps, string(op)) && !slices.Contains(f.Refused, a)
				if cat.accepts(r.Name, f.Name, string(op), f.sample(op), a) != want {
					t.Errorf("%s %s %s: want %t", f.Name, op, a, want)
				}
			}
		}
	}
	for _, name := range []string{"amount", "$old.member", "$new.total", "$request.approval_request", "$request.kind", "$actor.id", "$request.handler"} {
		if len(seen[name].Cmps) == 0 {
			t.Error("missing", name)
		}
	}
	if !seen["member"].Empty || seen["amount"].Empty || !slices.Contains(seen["total"].Refused, "patch") || slices.Contains(seen["total"].Refused, "get") || !slices.Equal(seen["$request.kind"].Enum, Kinds) {
		t.Fatal(seen)
	}
	for _, name := range []string{"secret", "$new.secret", "$request.handler_ref", "$request.writers", "$actor.nobody"} {
		if _, ok := seen[name]; ok || cat.accepts(r.Name, name, "eq", nil, "get") {
			t.Error(name)
		}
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
