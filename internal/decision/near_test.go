// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The candidates: the allow row with the fewest conjuncts that are not true is the nearest, table order breaks a tie, and a row
// that cannot give the fields the write changes is no candidate. The record says nothing (holds judges every condition on it unknown), so
// each conjunct on a field is not true and each conjunct of the request alone is true.
func TestNearestRow(t *testing.T) {
	t.Parallel()
	cat := AppOf([]model.Resource{{Name: "item", Plural: "items", Fields: []model.Field{
		{Name: "title", Type: model.String, Optional: true}, {Name: "note", Type: model.String, Optional: true}}}})
	table := func(rows ...string) *Plan {
		t.Helper()
		body := `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[`
		for i, r := range rows {
			if i > 0 {
				body += ","
			}
			body += r
		}
		p := PlanOf(cat, "item", []byte(body+`]}`))
		if p.Closed != "" {
			t.Fatal(p.Closed)
		}
		return p
	}
	is := func(f, v string) string { return `{"field":"` + f + `","eq":"` + v + `"}` }
	row := func(key, then string, atoms ...string) string {
		all := ""
		for i, a := range atoms {
			if i > 0 {
				all += ","
			}
			all += a
		}
		return `{"key":"` + key + `","when":{"all":[` + all + `]},"then":{"effect":"allow"` + then + `}}`
	}
	list := is("$request.action", "list")
	unknown := func(model.Cond) (bool, error) { return false, nil }
	req := model.Request{Resource: "item", Op: model.OpList, Actor: "ana", Kind: "person", At: time.Now()}
	told := func(*condition.Node, []condition.Input) (bool, error) { return true, nil }
	nearest := func(p *Plan, changed []string) *model.Near {
		t.Helper()
		n, err := p.nearest(req, Credential{}, changed, unknown, told)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	pointers := func(n *model.Near) []string {
		var out []string
		for _, f := range n.Failed {
			out = append(out, f.Pointer)
		}
		return out
	}
	two := row("two", "", is("title", "a"), is("title", "b"), list)
	one := row("one", "", is("title", "c"), list)
	alsoOne := row("also-one", "", is("title", "d"), list)

	if n := nearest(table(two, one), nil); n == nil || n.Row != "one" || !slices.Equal(pointers(n), []string{"/rows/1/when/all/0"}) {
		t.Errorf("fewer failed conjuncts: want the row one at /rows/1/when/all/0, got %+v", n)
	}
	if n := nearest(table(row("gets", "", is("$request.action", "get")), two), nil); n == nil || n.Row != "two" {
		t.Errorf("a row that the action of the request rules out is no candidate, however little of it fails: got %+v", n)
	}
	if n := nearest(table(one, alsoOne), nil); n == nil || n.Row != "one" {
		t.Errorf("a tie goes to the first row of the table: got %+v", n)
	}
	if n := nearest(table(two), nil); n == nil || !slices.Equal(pointers(n), []string{"/rows/0/when/all/0", "/rows/0/when/all/1"}) {
		t.Errorf("every conjunct that is not true is named, in order: got %+v", n)
	}
	if n := nearest(table(`{"key":"solo","when":`+is("title", "a")+`,"then":{"effect":"allow"}}`), nil); n == nil || !slices.Equal(pointers(n), []string{"/rows/0/when"}) {
		t.Errorf("a condition that is one atom is named by the row's when: got %+v", n)
	}
	// a top-level not is one conjunct, named by the row's when (it has no all to split)
	if n := nearest(table(`{"key":"neg","when":{"not":`+is("title", "a")+`},"then":{"effect":"allow"}}`), nil); n == nil || !slices.Equal(pointers(n), []string{"/rows/0/when"}) {
		t.Errorf("a row whose when is a not: want /rows/0/when, got %+v", n)
	}
	// a visitor's refusal names only a row marked anonymous: it is never told of a row that admits signed-in callers
	marked := `{"key":"open","anonymous":true,"when":{"all":[` + is("title", "a") + `,` + list + `]},"then":{"effect":"allow"}}`
	req.Anonymous = true
	if n := nearest(table(one), nil); n != nil {
		t.Errorf("a visitor is told of a row that is not marked anonymous: got %+v", n)
	}
	if n := nearest(table(one, marked), nil); n == nil || n.Row != "open" {
		t.Errorf("a visitor is told of the row marked anonymous: got %+v", n)
	}
	req.Anonymous = false
	// the fields the write changes: a row that lists fields must list each of them
	notes := row("notes", `,"fields":["note"]`, is("title", "a"))
	if n := nearest(table(notes), []string{"title"}); n != nil {
		t.Errorf("a row that does not list the changed field is no candidate: got %+v", n)
	}
	if n := nearest(table(notes, one), []string{"title"}); n == nil || n.Row != "one" {
		t.Errorf("the row with no list is a candidate beside it: got %+v", n)
	}
	if n := nearest(table(notes), []string{"note"}); n == nil || n.Row != "notes" {
		t.Errorf("a row that lists the changed field is a candidate: got %+v", n)
	}
}
