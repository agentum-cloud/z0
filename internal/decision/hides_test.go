// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A table core cannot parse (one that names a field the schema dropped) is closed and shows nothing, so it hides every field the mask may
// hide: the audit trail keeps no value of any of them.
func TestAClosedTableHidesEveryField(t *testing.T) {
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "salary", Type: model.Int, Optional: true}}}
	cat := AppOf([]model.Resource{res})
	raw := `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},` +
		`"rows":[{"key":"r","when":{"all":[{"field":"$request.action","in":["get"]},{"field":"dropped","eq":"x"}]},"then":{"effect":"allow"}}]}`
	p := PlanOf(cat, "w", []byte(raw))
	if p.Closed == "" {
		t.Fatal("the table that names a dropped field is not closed")
	}
	if got, want := p.hides(), []string{"created_by", "salary", "title", "updated_by"}; !slices.Equal(got, want) {
		t.Errorf("a closed plan hides %v, want %v", got, want)
	}
}

// W5-RC F1 L1: a resource with no table in force is closed, so it shows nothing and hides every field the mask may hide.
func TestNoTableInForceHidesEveryField(t *testing.T) {
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "salary", Type: model.Int, Optional: true}}}
	j := New([]model.Resource{res}, nil, Options{})
	got, err := j.Hides("w")(t.Context(), noRecords{})
	if want := []string{"created_by", "salary", "title", "updated_by"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("no table in force hides %v (%v), want %v", got, err, want)
	}
}

// noRecords is a Reader of a database with no record.
type noRecords struct{}

func (noRecords) Get(string, string) (map[string]any, bool, error)          { return nil, false, nil }
func (noRecords) List(string, int, ...model.Cond) ([]map[string]any, error) { return nil, nil }

// The names an audit row keeps no value of are the fields some allow get or list row with `fields` leaves out, whatever the row's other
// conditions say: a row for one actor, one that needs a fact, one that reads the record. A row of another action, a deny row and a row with
// no list leave no name.
func TestHidesAreWhatSomeAllowReadRowLeavesOutWhateverItsWhen(t *testing.T) {
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{
		{Name: "title", Type: model.String}, {Name: "salary", Type: model.Int, Optional: true}, {Name: "note", Type: model.String, Optional: true},
	}}
	cat := AppOf([]model.Resource{res})
	hides := func(rows ...string) []string {
		t.Helper()
		raw := `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}`
		checked, err := CheckDecisionTable(cat, "w", []byte(raw))
		if err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		return Compile(cat, res, checked.Table).hides()
	}
	row := func(key, when, then string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{` + then + `}}`
	}
	act := func(a ...string) string { return `{"field":"$request.action","in":["` + strings.Join(a, `","`) + `"]}` }
	allow := `"effect":"allow"`
	for _, c := range []struct {
		name string
		rows []string
		want []string
	}{
		{"a row for one actor still hides", []string{row("r", `{"all":[`+act("get")+`,{"field":"$actor.id","eq":"u1"}]}`, allow+`,"fields":["title"]`)}, []string{"created_by", "note", "salary", "updated_by"}},
		{"a row that needs an actor still hides", []string{row("r", `{"all":[`+act("get")+`,{"field":"$actor.id","ne":null}]}`, allow+`,"fields":["title"]`)}, []string{"created_by", "note", "salary", "updated_by"}},
		{"a row that reads the record", []string{row("r", `{"all":[`+act("list")+`,{"field":"note","eq":"x"}]}`, allow+`,"fields":["title","note","created_by","updated_by"]`)}, []string{"salary"}},
		{"another action's row", []string{row("r", act("update"), allow+`,"fields":["title"]`)}, nil},
		{"not an action", []string{row("r", `{"not":`+act("update")+`}`, allow+`,"fields":["title"]`)}, []string{"created_by", "note", "salary", "updated_by"}},
		{"a row with no list", []string{row("r", act("get"), allow)}, nil},
		{"the union of two rows", []string{row("a", act("get"), allow+`,"fields":["title","salary","created_by","updated_by"]`), row("b", act("list"), allow+`,"fields":["title","note","created_by","updated_by"]`)}, []string{"note", "salary"}},
	} {
		if got := hides(c.rows...); !slices.Equal(got, c.want) {
			t.Errorf("%s: hides %v, want %v", c.name, got, c.want)
		}
	}
}
