// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A field of the record an aggregate's where tests (model.ExprRow, 18.21 L3): the writers of a record, a stamp, a chain column. Each case is
// one stored row judged by the compiled where in SQL (the count of an aggregate: 1, 0, or NULL) and by its Go twin (model.Eval on the row),
// which must give the same three values (Lean Intersects agg_chain_twin, agg_approval_twin, null_chain_closes, agg_row_fires).

package postgres_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var rowApprovals = model.Resource{Name: "approval", Plural: "approvals", Writers: true, Fields: []model.Field{
	{Name: "proposed_via", Type: model.String, Optional: true},
}}

const (
	rowSep  = "\x1e"
	rowSet  = `{"set":["p1","a1"]}`
	rowSet2 = `{"set":[{"ref":"$row.created_by"},{"ref":"$row.created_via"}]}` // the maker and every id of the chain of one stored row
)

// rowJudge counts the one stored row that has stamp and writers, under the where doc of the aggregate: sql is the answer of the store, twin that
// of model.Eval on the row itself.
func rowJudge(t *testing.T, doc string, stamp model.Stamp, writers []model.Author) (sql, twin model.Tri) {
	t.Helper()
	text := model.Types[model.String].Name
	fields := []condition.Field{{Name: "proposed_via", Kind: text}, {Name: model.WritersName, Kind: "[]" + text}}
	env := exprEnv(nil)
	env.Slots[condition.ResourceSlot("approval")] = condition.Slot{Fields: fields}
	env.Slots["actor"] = condition.Slot{Fields: []condition.Field{{Name: "id", Kind: text}, {Name: "via", Kind: "[]" + text}}, Rec: map[string]any{"id": "p1", "via": []any{"a1", "p1"}}}
	in, err := condition.ParseInputs([]byte(`[{"name":"x","value":{"count":{"resource":"approval","where":` + doc + `}}}]`))
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	env.Inputs = in
	n, err := condition.ParseNode([]byte(`{"field":"$input.x","eq":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Check(exprDeclOf(env), in...); err != nil {
		t.Fatalf("%s: check: %v", doc, err)
	}
	c, err := n.Bind(env)
	if err != nil {
		t.Fatalf("%s: bind: %v", doc, err)
	}
	rs := model.Link([]model.Resource{rowApprovals, exprRefunds})
	ws, err := rs[1].Scope([]model.Cond{c})
	if err != nil {
		t.Fatalf("%s: scope: %v", doc, err)
	}
	row := model.NewRecord(model.Record{}, stamp)
	for _, w := range writers {
		model.WithWriter(row, row, w)
	}
	twin, err = model.Eval(nil, model.Where{Cmp: model.All, Sub: ws[0].Left.Where}, row)
	if err != nil {
		t.Fatalf("%s: twin: %v", doc, err)
	}
	err = testdb.NewStore(t, rs...).Do(t.Context(), func(tx model.Tx) error {
		if err := tx.Insert("approval", row); err != nil {
			return err
		}
		sql, err = model.Eval(tx, ws[0], exprRec("1.00"))
		return err
	})
	if err != nil {
		t.Fatalf("%s: eval: %v", doc, err)
	}
	return sql, twin
}

func TestRowFieldsOfAnAggregatedRecordTwin(t *testing.T) {
	t.Parallel()
	T, F, N := model.TriTrue, model.TriFalse, model.TriUnknown
	W := func(actor string, via ...string) model.Author {
		return model.Author{Actor: actor, Via: strings.Join(via, rowSep)}
	}
	by := func(by string, via ...string) model.Stamp { return model.Stamp{By: by, Via: strings.Join(via, rowSep)} }
	writers := `{"field":"writers","intersects":` + rowSet + `}`
	for _, tc := range []struct {
		name    string
		doc     string
		stamp   model.Stamp
		writers []model.Author
		want    model.Tri
	}{
		{"writers: the actor", writers, by("x"), []model.Author{W("p1")}, T},
		{"writers: the middle of a chain", writers, by("x"), []model.Author{W("p9", "m", "a1", "z")}, T}, // agg_row_fires: a hit anywhere
		{"writers: one of two", writers, by("x"), []model.Author{W("p9"), W("p1")}, T},
		{"writers: nobody of the set", writers, by("x"), []model.Author{W("p9", "m")}, F},
		{"writers: none recorded is NULL", writers, by("x"), nil, N}, // never FALSE: the count is NULL
		{"stamp chain: the agent", `{"field":"created_via","intersects":` + rowSet + `}`, by("x", "q", "a1"), nil, T},
		{"stamp chain: direct is the empty chain", `{"field":"created_via","intersects":` + rowSet + `}`, by("x"), nil, F}, // COALESCE: never NULL
		{"stamp chain: direct is the empty set", `{"field":"created_via","eq":{"set":[]}}`, by("x"), nil, T},
		{"stamp: no actor is NULL", `{"field":"created_by","intersects":` + rowSet + `}`, model.Stamp{}, nil, N}, // null_chain_closes
		{"stamp: the maker", `{"field":"created_by","intersects":` + rowSet + `}`, by("p1"), nil, T},
		{"the row set: the maker", `{"field":"$actor.via","intersects":` + rowSet2 + `}`, by("p1"), nil, T},
		{"the row set: an id of the chain", `{"field":"$actor.via","intersects":` + rowSet2 + `}`, by("x", "q", "a1"), nil, T},
		{"the row set: direct, another maker", `{"field":"$actor.via","intersects":` + rowSet2 + `}`, by("x"), nil, F},
		{"the row set: no actor closes it", `{"field":"$actor.via","intersects":` + rowSet2 + `}`, model.Stamp{Via: "a1"}, nil, N},
		{"the row set: the empty chain adds none", `{"field":"$actor.via","intersects":{"set":[{"ref":"$row.created_via"}]}}`, by("x"), nil, F},
	} {
		sql, twin := rowJudge(t, tc.doc, tc.stamp, tc.writers)
		if sql != tc.want || twin != tc.want {
			t.Errorf("%s: SQL %v, Go %v, want %v", tc.name, sql, twin, tc.want)
		}
	}
}

// The writers of a resource that keeps none, and a field it has not, are refused when the rule is saved, never read as NULL.
func TestRowFieldsAreCheckedAtSave(t *testing.T) {
	t.Parallel()
	r := specimen
	r.Peers = map[string]model.Resource{"specimen": specimen, "approval": rowApprovals}
	agg := func(where model.Cond) model.Cond {
		return model.CondExpr("", &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "specimen", Conds: []model.Cond{where}}, model.Gte, dec("0"))
	}
	row := func(field string) *model.Expr {
		return &model.Expr{Op: model.ExprRow, Type: model.String, Field: field}
	}
	for name, where := range map[string]model.Cond{
		"writers of a resource that keeps none": model.CondExpr("", row(model.WritersField), model.Intersects, setx(txt("a"))),
		"a field it has not":                    model.CondExpr("", chainx(row("nope")), model.Intersects, setx(txt("a"))),
	} {
		if _, err := r.Scope([]model.Cond{agg(where)}); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	if _, err := r.Scope([]model.Cond{agg(model.CondExpr("", chainx(row("created_via")), model.Intersects, setx(txt("a"))))}); err != nil {
		t.Errorf("a stamp chain of the row: %v", err)
	}
}
