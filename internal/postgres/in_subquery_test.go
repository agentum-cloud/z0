// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// A field in or not in a list of 20,000 values that names no record judged is IN (subquery), which PostgreSQL hashes once; the answer is the
// same as when it was written = ANY(ARRAY(...)) (no member is NULL: the query says IS NOT NULL).
func TestAListOfValuesNamingNoRecordIsAnINSubquery(t *testing.T) {
	rs := storetest.GuardResources()
	doc := rs[1]
	doc.Peers = map[string]model.Resource{"doc": doc}
	s := newStore(t, rs).(*postgres.Store)
	const total = 20000
	var odd []string // the three records outside the list
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for i := range total {
			owner := "a"
			if i < 3 {
				owner = "b"
			}
			rec := model.NewRecord(model.Record{"owner": owner}, model.Stamp{})
			if i < 3 {
				odd = append(odd, rec["id"].(string))
			}
			if err := tx.Insert("doc", rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(odd)
	ids := &model.Expr{Op: model.ExprValues, Resource: "doc", Field: "id", Conds: []model.Cond{model.CondEq("owner", "a")}}
	for _, c := range []struct {
		cmp model.Cmp
		sql string
	}{{model.In, " IN (SELECT"}, {model.NotIn, " NOT IN (SELECT"}} {
		ws, err := doc.Scope([]model.Cond{model.CondExpr("id", nil, c.cmp, ids)})
		if err != nil {
			t.Fatal(err)
		}
		got, sql, plan := listPlan(t, s, ws)
		if !strings.Contains(sql, c.sql) || strings.Contains(sql, "ARRAY(") {
			t.Errorf("%v: the statement is not IN (subquery):\n%s", c.cmp, sql)
		}
		if !strings.Contains(plan, "hashed SubPlan") {
			t.Errorf("%v: the plan hashes no subquery:\n%s", c.cmp, plan)
		}
		slices.Sort(got)
		if c.cmp == model.In && (len(got) != 100 || slices.ContainsFunc(got, func(id string) bool { return slices.Contains(odd, id) })) ||
			c.cmp == model.NotIn && !slices.Equal(got, odd) {
			t.Errorf("%v: the list is %d records, %v", c.cmp, len(got), got)
		}
	}
}
