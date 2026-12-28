// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A table core cannot parse (one that names a field the schema dropped) is closed and shows nothing, so it hides every field the mask may
// hide: the audit trail keeps no value of any of them.
func TestAClosedTableHidesEveryField(t *testing.T) {
	t.Parallel()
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

// A resource with no table in force is closed, so it shows nothing and hides every field the mask may hide.
func TestNoTableInForceHidesEveryField(t *testing.T) {
	t.Parallel()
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

// A write carries the Hides of the plan that judged it only when that plan is the table in force. Judged by the
// platform's first table (shipped) or by a version being activated, the decision names none (HidesKnown false), so the engine reads the table in force
// itself and the audit row keeps no value of a field the table in force hides.
func TestAWriteJudgedByAPlanNotInForceCarriesNoHides(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "salary", Type: model.Int, Optional: true}}}
	j := New([]model.Resource{res}, nil, Options{})
	table := func(fields string) json.RawMessage { // create allowed; the get row lists `fields`, so the others are hidden
		return json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"c","when":{"field":"$request.action","in":["create"]},"then":{"effect":"allow"}},` +
			`{"key":"g","when":{"field":"$request.action","in":["get"]},"then":{"effect":"allow","fields":` + fields + `}}]}`)
	}
	d := map[string]map[string]any{"d": {"id": "d-id", "name": "d", "active_version_id": "v1"}}
	versions := map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table(`["title","created_by","updated_by"]`)}}
	rd := inForceReads{d, versions}
	req := model.Request{Resource: "w", Op: model.OpCreate, Actor: "ana", Kind: "person", At: time.Now()}
	judge := func(ctx context.Context) model.Verdict {
		t.Helper()
		got, err := j.Rules("w")(ctx, rd, req)
		if err != nil || !got.Allowed {
			t.Fatalf("the create was not allowed: %+v %v", got, err)
		}
		return got
	}
	if got := judge(context.Background()); !got.HidesKnown || !slices.Equal(got.Hides, []string{"salary"}) {
		t.Errorf("the table in force: hides %v known %v, want [salary] known", got.Hides, got.HidesKnown)
	}
	other := table(`["title","salary","created_by","updated_by"]`) // the plan that judges hides nothing: its Hides would let the value of salary in
	shipped := context.WithValue(context.Background(), activatingKey{}, shipped{"w": {Name: "seed", Resource: "w", Table: other}})
	activating := context.WithValue(context.Background(), activatingKey{}, activating{resource: "w", in: source{decision: "d", version: "v2"}, table: other})
	for name, ctx := range map[string]context.Context{"shipped": shipped, "activating": activating} {
		if got := judge(ctx); got.HidesKnown || got.Hides != nil {
			t.Errorf("%s: hides %v known %v, want none and not known", name, got.Hides, got.HidesKnown)
		}
	}
}

// The names an audit row keeps no value of are the fields some allow get or list row with `fields` leaves out, whatever the row's other
// conditions say: a row for one actor, one that needs a fact, one that reads the record. A row of another action, a deny row and a row with
// no list leave no name. Where no allow row reads the resource, every field is one.
// Law: MaskWrite.off_the_table_is_the_record
func TestHidesAreWhatSomeAllowReadRowLeavesOutWhateverItsWhen(t *testing.T) {
	t.Parallel()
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
		{"another action's row, and none that reads", []string{row("r", act("update"), allow+`,"fields":["title"]`)}, []string{"created_by", "note", "salary", "title", "updated_by"}},
		{"another action's row beside one that reads", []string{row("r", act("update"), allow+`,"fields":["title"]`), row("g", act("list"), allow)}, nil},
		{"a deny row alone reads", []string{row("r", act("get"), `"effect":"deny"`), row("c", act("create"), allow)}, []string{"created_by", "note", "salary", "title", "updated_by"}},
		{"not an action", []string{row("r", `{"not":`+act("update")+`}`, allow+`,"fields":["title"]`)}, []string{"created_by", "note", "salary", "updated_by"}},
		{"a row with no list", []string{row("r", act("get"), allow)}, nil},
		{"the union of two rows", []string{row("a", act("get"), allow+`,"fields":["title","salary","created_by","updated_by"]`), row("b", act("list"), allow+`,"fields":["title","note","created_by","updated_by"]`)}, []string{"note", "salary"}},
	} {
		if got := hides(c.rows...); !slices.Equal(got, c.want) {
			t.Errorf("%s: hides %v, want %v", c.name, got, c.want)
		}
	}
}

// A table in force that the app cannot read is said once, when it is compiled, and not at each request that asks it.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestATableThatDoesNotFitIsSaidOnce(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	j := New([]model.Resource{{Name: "item", Plural: "items"}}, nil, Options{})
	for range 3 {
		if p := j.compiled("item", map[string]any{"rows": "none"}); p == nil || p.Closed == "" {
			t.Fatalf("the plan: %+v", p)
		}
	}
	if n := strings.Count(logs.String(), "closed, no table: item"); n != 1 {
		t.Errorf("said %d times, want once:\n%s", n, logs.String())
	}
}
