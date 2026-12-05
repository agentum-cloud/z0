// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// A walk down a self edge and the read of the children of a moved subtree read deleted rows too, so only a full index of the edge serves
// them: with the partial ones every step was a scan of the table, and under SERIALIZABLE a lock on all of it (15.B S4, F2).
func TestAWalkDownAndTheChildrenOfASubtreeReadTheFullIndexOfTheEdge(t *testing.T) {
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	s := newStore(t, []model.Resource{folder}).(*postgres.Store)
	var roots []any
	if err := s.Do(t.Context(), func(tx model.Tx) error { // 300 chains of 10
		for range 300 {
			var parent string
			for i := range 10 {
				rec := model.NewRecord(model.Record{}, model.Stamp{})
				if i > 0 {
					rec["parent"] = parent
				} else {
					roots = append(roots, rec["id"])
				}
				parent = rec["id"].(string)
				if err := tx.Insert("folder", rec); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), "ANALYZE folders"); return err }); err != nil {
		t.Fatal(err)
	}
	down := &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent", Down: true,
		Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: roots[0]}}}
	for name, q := range map[string]model.Query{
		"a walk down": {SortField: "created_at", SortType: model.Time, Limit: 100,
			Filters: []model.Where{{Field: "id", Cmp: model.In, Value: down}}},
		"the children": {SortField: "created_at", SortType: model.Time, Limit: model.MaxLimit, IncludeDeleted: true,
			Filters: []model.Where{{Field: "parent", Type: model.Ref, Cmp: model.In, Value: roots[:3]}}},
	} {
		err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			sql, args, err := s.ListSQLForTest(t.Context(), tx, "folder", q)
			if err != nil {
				return err
			}
			rows, err := tx.Query(t.Context(), "EXPLAIN "+sql, args...)
			if err != nil {
				return err
			}
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if plan := strings.Join(lines, "\n"); err == nil && !strings.Contains(plan, "folders_parent_idx") {
				t.Errorf("%s does not read the index of the edge:\n%s", name, plan)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
