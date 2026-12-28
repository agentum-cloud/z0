// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// listPlan is the ids List answers on doc for fs, its statement and PostgreSQL's plan of it.
func listPlan(t *testing.T, s *postgres.Store, fs []model.Where) (ids []string, sql, plan string) {
	t.Helper()
	q := model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100}
	err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		var args []any
		var err error
		if sql, args, err = s.ListSQLForTest(t.Context(), tx, "doc", q); err != nil {
			return err
		}
		rows, err := tx.Query(t.Context(), "EXPLAIN "+sql, args...)
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		plan = strings.Join(lines, "\n")
		return err
	})
	if err == nil {
		err = s.View(t.Context(), func(tx model.Tx) error {
			recs, err := tx.List("doc", q)
			for _, r := range recs {
				ids = append(ids, r["id"].(string))
			}
			return err
		})
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return ids, sql, plan
}

// One input read by ten rows is one lateral, and the plan reads its table no more than for two rows; an input read inside another and
// beside it is the first lateral, which the second reads. The answer is the Go check's.
func TestAnInputReadInSeveralPlacesIsOneLateral(t *testing.T) {
	t.Parallel()
	rs := GuardResources()
	block, doc := rs[0], rs[1]
	doc.Peers = map[string]model.Resource{"block": block}
	s := newStore(t, rs).(*postgres.Store)
	var docs []model.Record
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for _, owner := range []string{"ann", "bob"} {
			docs = append(docs, model.NewRecord(model.Record{"owner": owner}, model.Stamp{}))
			if err := tx.Insert("doc", docs[len(docs)-1]); err != nil {
				return err
			}
		}
		return tx.Insert("block", model.NewRecord(model.Record{"who": "ann"}, model.Stamp{}))
	}); err != nil {
		t.Fatal(err)
	}
	mine := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "block", Conds: []model.Cond{
		model.CondExpr("who", nil, model.Eq, &model.Expr{Op: model.ExprOuter, Field: "owner"})}}
	one := &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1"}
	scope := func(c model.Cond) model.Where {
		ws, err := doc.Scope([]model.Cond{c})
		if err != nil {
			t.Fatal(err)
		}
		return ws[0]
	}
	rows := func(n int) []model.Where {
		var cs []model.Cond
		for i := range n {
			cs = append(cs, model.CondAll(model.CondEq("owner", fmt.Sprint("x", i)), model.CondExpr("", mine, model.Gte, one)))
		}
		return []model.Where{scope(model.CondAny(append(cs, model.CondExpr("", mine, model.Gte, one))...))}
	}
	ids, sql, ten := listPlan(t, s, rows(10))
	_, _, two := listPlan(t, s, rows(2))
	if n := strings.Count(sql, "CROSS JOIN LATERAL"); n != 1 {
		t.Errorf("%d laterals, want 1:\n%s", n, sql)
	}
	if a, b := strings.Count(ten, "on blocks"), strings.Count(two, "on blocks"); a != b || a == 0 {
		t.Errorf("ten rows read blocks %d times, two rows %d:\n%s", a, b, ten)
	}
	if !slices.Equal(ids, []string{docs[0]["id"].(string)}) {
		t.Errorf("the list is %v", ids)
	}

	names := &model.Expr{Op: model.ExprValues, Resource: "block", Field: "id", Conds: []model.Cond{
		model.CondExpr("who", nil, model.Eq, &model.Expr{Op: model.ExprOuter, Field: "owner"})}}
	named := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "block", Conds: []model.Cond{model.CondExpr("id", nil, model.In, names)}}
	f := scope(model.CondAll(model.CondExpr("", named, model.Gte, one), model.CondExpr("id", nil, model.NotIn, names), model.CondExpr("", named, model.Gte, one)))
	ids, sql, _ = listPlan(t, s, []model.Where{f})
	// an empty list is '{}', not NULL: ARRAY, never array_agg
	if n := strings.Count(sql, "CROSS JOIN LATERAL"); n != 2 || !strings.Contains(sql, `(SELECT ARRAY(`) {
		t.Errorf("%d laterals, want 2 with the list as an ARRAY:\n%s", n, sql)
	}
	if !slices.Equal(ids, []string{docs[0]["id"].(string)}) {
		t.Errorf("the nested list is %v", ids)
	}
}

// A tree of the most nodes, each an In of the most values, binds what one statement takes.
func TestTheLargestTreeOfAScopeRunsOnPostgreSQL(t *testing.T) {
	t.Parallel()
	rs := GuardResources()
	doc := rs[1]
	s := newStore(t, rs).(*postgres.Store)
	s.IdleTimeout = time.Minute // under -race on a slow machine the text of so many parameters takes longer than the 5 seconds of a request
	rec := model.NewRecord(model.Record{"owner": "ann"}, model.Stamp{})
	if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("doc", rec) }); err != nil {
		t.Fatal(err)
	}
	ids := make([]any, model.MaxIn)
	for i := range ids {
		ids[i] = rec["id"]
	}
	cs := make([]model.Cond, model.MaxScopeNodes-1) // the Any is one more
	for i := range cs {
		cs[i] = model.CondIn("id", ids...)
	}
	ws, err := doc.Scope([]model.Cond{model.CondAny(cs...)})
	if err != nil {
		t.Fatal(err)
	}
	got, sql, _ := listPlan(t, s, ws)
	if n := strings.Count(sql, "$"); n != (model.MaxScopeNodes-1)*model.MaxIn+1 || len(got) != 1 {
		t.Errorf("%d parameters, %d records", n, len(got))
	}
}

// A chain of inputs that each read the one before twice is counted linearly, so it must compile linearly on every path that asks the
// database: the Aggregate and Members a Store answers (a get, a write, a path's seed) too, not only List. Inlined, each level doubles it.
func TestAChainOfInputsCompilesLinearlyOnEveryPath(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "n", Type: model.Int}}}
	item.Peers = map[string]model.Resource{"item": item}
	s := newStore(t, []model.Resource{item}).(*postgres.Store)
	// level k is the count of the items whose n is level k-1, written as two comparisons that each read it
	chain := func(levels int) *model.Expr {
		e := &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "0"}
		for range levels {
			e = &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "item", Conds: []model.Cond{
				model.CondExpr("n", nil, model.Gte, e), model.CondExpr("n", nil, model.Lte, e)}}
		}
		return e
	}
	check := func(levels int, cond func(*model.Expr) model.Cond) (e *model.Expr, sql string) {
		ws, err := item.Scope([]model.Cond{cond(chain(levels))})
		if err != nil {
			t.Fatal(err) // a chain of 7 is 7 aggregates: within the bound, however many copies it would inline
		}
		if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			e = ws[0].Left
			if e == nil {
				e, _ = ws[0].Value.(*model.Expr)
			}
			sql, err = s.ReadSQLForTest(t.Context(), tx, e)
			return err
		}); err != nil {
			t.Fatalf("%v\n%.300s", err, sql)
		}
		return e, sql
	}
	zero := &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "0"}
	for name, cond := range map[string]func(*model.Expr) model.Cond{
		"Aggregate": func(e *model.Expr) model.Cond { return model.CondExpr("", e, model.Gte, zero) },
		"Members": func(e *model.Expr) model.Cond {
			return model.CondExpr("id", nil, model.In, &model.Expr{Op: model.ExprValues, Resource: "item", Field: "id", Conds: []model.Cond{
				model.CondExpr("n", nil, model.Gte, e), model.CondExpr("n", nil, model.Lte, e)}})
		},
	} {
		_, small := check(3, cond)
		_, large := check(6, cond)
		if len(large) > 3*len(small) || !strings.Contains(large, "AS MATERIALIZED") { // bound: it names no record, a CTE
			t.Errorf("%s: 3 levels are %d bytes of SQL, 6 levels %d: not linear", name, len(small), len(large))
		}
	}
}
