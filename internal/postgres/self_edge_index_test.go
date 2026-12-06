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

// A join resource with a unique pair of two edges to one resource has an index on each: its walks, and the depth check of a write, read
// the live links by either edge, and the unique index leads with the first only (15.B sec D1).
func TestAWalkOverEitherEdgeOfAJoinPairReadsAnIndex(t *testing.T) {
	node := model.Resource{Name: "node", Plural: "nodes"}
	link := model.Resource{Name: "link", Plural: "links", Uniques: []model.Unique{{Names: []string{"child", "parent"}}}, Fields: []model.Field{
		{Name: "child", Type: model.Ref, Target: "node", Inverse: "ups"}, {Name: "parent", Type: model.Ref, Target: "node", Inverse: "downs"}}}
	s := newStore(t, []model.Resource{node, link}).(*postgres.Store)
	ids := make([]string, 1000)
	if err := s.Do(t.Context(), func(tx model.Tx) error { // each node links to the next two: 2,000 links
		for i := range ids {
			rec := model.NewRecord(model.Record{}, model.Stamp{})
			ids[i] = rec["id"].(string)
			if err := tx.Insert("node", rec); err != nil {
				return err
			}
		}
		for i, c := range ids {
			for _, j := range []int{1, 2} {
				if err := tx.Insert("link", model.NewRecord(model.Record{"child": c, "parent": ids[(i+j)%len(ids)]}, model.Stamp{})); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), "ANALYZE links"); return err }); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"child": "links_child_parent_key", "parent": "links_parent_idx"} {
		to := map[string]string{"child": "parent", "parent": "child"}[key]
		path := &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "link", Key: key, Field: to,
			Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: ids[0]}}}
		q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 100, Filters: []model.Where{{Field: "id", Cmp: model.In, Value: path}}}
		err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			sql, args, err := s.ListSQLForTest(t.Context(), tx, "node", q)
			if err != nil {
				return err
			}
			rows, err := tx.Query(t.Context(), "EXPLAIN "+sql, args...)
			if err != nil {
				return err
			}
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if plan := strings.Join(lines, "\n"); err == nil && (!strings.Contains(plan, want) || strings.Contains(plan, "Seq Scan on links")) {
				t.Errorf("the walk by %s does not read %s:\n%s", key, want, plan)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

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
