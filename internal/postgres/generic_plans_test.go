// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A read plans for the values of its own request (plan_cache_mode force_custom_plan): after ten lists of a scope with an in over one
// connection, no statement of that connection has been planned generically. Without the setting PostgreSQL switches to a generic plan after
// five executions when it looks no dearer, and that plan misjudges a list bound to one actor.
func TestTenListsOfAScopeWithAnInPlanNoGenericPlan(t *testing.T) {
	rs := storetest.GuardResources()
	doc := rs[1]
	doc.Peers = map[string]model.Resource{"doc": doc}
	cfg := newDB(t, rs).Config()
	cfg.MaxConns = 1 // one session, so the statements the lists prepared are the ones read below
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	ids := &model.Expr{Op: model.ExprValues, Resource: "doc", Field: "id", Conds: []model.Cond{model.CondEq("owner", "a")}}
	ws, err := doc.Scope([]model.Cond{model.CondExpr("id", nil, model.In, ids)})
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if err := s.View(t.Context(), func(tx model.Tx) error {
			_, err := tx.List("doc", model.Query{Filters: ws, SortField: "created_at", SortType: model.Time, Limit: 20})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	var statements, generic int64
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), `SELECT count(*), coalesce(sum(generic_plans), 0) FROM pg_prepared_statements WHERE statement LIKE '%created_at%' AND statement NOT LIKE '%pg_prepared_statements%'`).Scan(&statements, &generic)
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d prepared list statements, %d generic plans", statements, generic)
	if statements == 0 {
		t.Fatal("the lists prepared no statement on the connection: the test looks at nothing")
	}
	if generic != 0 {
		t.Errorf("%d generic plans after ten lists, want 0", generic)
	}
}
