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

// TestWritablePlanAgreesEval: on generated tables and records, the `writable` member the compiled plan gives the probe (the conditions of
// its one Gather, matched on the record) is the member the reference evaluator's rows give: absent exactly when a true allow row of the
// patch and one of the get list no fields, else the declared fields a true allow row of the patch gives and a true allow row of the get
// shows. Only where the reference allows: a probe that does not allow offers no list (engine).
func TestWritablePlanAgreesEval(t *testing.T) {
	names := []string{"title", "amount", "note", "rank"}
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{
		{Name: "title", Type: model.String}, {Name: "amount", Type: model.Int}, {Name: "note", Type: model.String, Optional: true}, {Name: "rank", Type: model.Int},
	}}
	cat := AppOf([]model.Resource{res})
	conds := []string{"", `{"field":"amount","gt":100}`, `{"field":"amount","lte":100}`, `{"field":"title","eq":"a"}`, `{"field":"note","eq":"x"}`, `{"field":"rank","gt":0}`}
	recs := []map[string]any{
		{"id": "1", "title": "a", "amount": json.Number("50"), "rank": json.Number("1"), "note": "x"},
		{"id": "2", "title": "b", "amount": json.Number("150"), "rank": json.Number("0")},
		{"id": "3", "title": "a", "amount": json.Number("50"), "rank": json.Number("0"), "note": "y"},
	}
	rng := rand.New(rand.NewPCG(7, 11))
	at := time.Unix(1700000000, 0)
	var compared, absent, listed, unlisted, shorter int
	for range 600 {
		var rows []string
		getDeny := false // a deny row of the get: the real mask hides what the reference's rows leave shown
		for i := range 2 + rng.IntN(5) {
			effect, action := "allow", []string{"patch", "get", "patch\",\"get"}[rng.IntN(3)]
			if rng.IntN(5) == 0 {
				effect, action = "deny", []string{"patch", "get", "patch\",\"get"}[rng.IntN(3)]
				getDeny = getDeny || strings.Contains(action, "get")
			}
			when := `{"field":"$request.action","in":["` + action + `"]}`
			if c := conds[rng.IntN(len(conds))]; c != "" {
				when = `{"all":[` + when + `,` + c + `]}`
			}
			then := `"effect":"` + effect + `"`
			if effect == "allow" && rng.IntN(2) == 0 {
				var fs []string
				for _, n := range names {
					if rng.IntN(2) == 0 {
						fs = append(fs, `"`+n+`"`)
					}
				}
				if len(fs) > 0 {
					then += `,"fields":[` + strings.Join(fs, ",") + `]`
				}
			}
			rows = append(rows, fmt.Sprintf(`{"key":"r%d","when":%s,"then":{%s}}`, i, when, then))
		}
		raw := `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}`
		checked, err := CheckDecisionTable(cat, "w", []byte(raw))
		if err != nil { // a table the check refuses (a scope nested too deep) has no plan: not a case
			continue
		}
		p := Compile(cat, res, checked.Table)
		for _, rec := range recs {
			req := model.Request{Resource: "w", Op: model.OpPatch, Old: rec, New: rec, At: at, Actor: "a", Kind: "person"}
			effect, _, determined, err := Permission(cat, checked.Table, nil, req, Credential{}, rec)
			if err != nil || effect != allow || !determined {
				continue
			}
			compared++
			// the plan's member: the decision of one answer, its conditions matched on the record
			// (no id on Old: a refusal with one asks the reader, to name the row on the stored record, and this test has none)
			plain := maps.Clone(rec)
			delete(plain, "id")
			planned := req
			planned.Old, planned.New = plain, plain
			d, err := p.answer(nil, source{decision: "w", version: "v"}, planned, Credential{}, true)
			if err != nil {
				t.Fatal(err)
			}
			w := model.WritesOf(d)
			if w == nil {
				t.Fatalf("no writes in the answer: %s", raw)
			}
			holds := func(c model.Cond) (bool, error) {
				fs, err := res.Scope([]model.Cond{c})
				if err != nil {
					return false, err
				}
				return model.Matches(nil, fs, rec)
			}
			got, err := w.Names(names, model.MaskOf(d), holds)
			if err != nil {
				t.Fatalf("%v: %s", err, raw)
			}
			// the reference: sortRows of the rows of the patch and of the get on the record
			sp, sg := sortedOn(t, cat, res, checked.Table, req, rec), sortedOn(t, cat, res, checked.Table, model.Request{Resource: "w", Op: model.OpGet, At: at, Actor: "a", Kind: "person"}, rec)
			var want []string
			if !sp.free || !sg.free {
				want = []string{}
				for _, n := range names {
					if (sp.free || sp.given[n]) && (sg.free || sg.given[n]) {
						want = append(want, n)
					}
				}
			}
			if getDeny {
				// the safe direction: a get deny row true or unknown on the record hides fields the reference's rows leave shown, so the plan
				// may list fewer than the reference, never more (the reference's absent member says every field)
				if want != nil && (got == nil || slices.ContainsFunc(got, func(n string) bool { return !slices.Contains(want, n) })) {
					t.Fatalf("record %v: the plan says %v, beyond the reference %v: %s", rec["id"], got, want, raw)
				}
				every := want
				if every == nil {
					every = names
				}
				if got != nil && len(got) < len(every) { // a list, and shorter than what the reference gives
					shorter++
				}
				continue
			}
			if !slices.Equal(got, want) || (got == nil) != (want == nil) {
				t.Fatalf("record %v: the plan says %v, the reference %v: %s", rec["id"], got, want, raw)
			}
			switch {
			case want == nil:
				absent++
			case len(want) == len(names):
				listed++
			default:
				unlisted++
			}
		}
	}
	if compared < 300 || absent == 0 || listed == 0 || unlisted == 0 || shorter == 0 {
		t.Errorf("the generated cases are too narrow: %d compared, %d absent, %d every field, %d some fields, %d shorter beside a get deny row", compared, absent, listed, unlisted, shorter)
	}
}

// trueAllows is what the allow rows of tb that are true on rec for req give (apptest.Eval's rows, written by value): free when one lists no
// field, and the fields they list.
type trueAllows struct {
	free  bool
	given map[string]bool
}

// sortedOn is the true allow rows of tb for req, each judged on rec.
func sortedOn(t *testing.T, cat App, res model.Resource, tb Table, req model.Request, rec map[string]any) trueAllows {
	t.Helper()
	env := withRelated(FactsOf(res, req, Credential{}).env(res), cat, nil)
	env.Inputs = []condition.Input(nil)
	inHand(env, res, rec)
	s := trueAllows{given: map[string]bool{}}
	for _, r := range tb.Rows {
		v, err := rowTri(env, r.When, res.Name, rec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r.Then.Effect == allow && v == model.TriTrue {
			s.free = s.free || !r.Then.HasFields
			for _, name := range r.Then.Fields {
				s.given[name] = true
			}
		}
	}
	return s
}
