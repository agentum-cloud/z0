// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// A field in or not in a list of 20,000 values that names no record judged is IN (subquery), which PostgreSQL hashes once; the answer is the
// same as when it was written = ANY(ARRAY(...)) (no member is NULL: the query says IS NOT NULL).
func TestAListOfValuesNamingNoRecordIsAnINSubquery(t *testing.T) {
	t.Parallel()
	rs := GuardResources()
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

// A list that names no record judged is asked once by a List and its members are bound as the values of the `in` (RT89 Q1), whatever it holds or
// however often it is read: a list read twice, a path from a literal (down or up), a list whose where reads such a path. No read of it is a
// lateral, which PostgreSQL would run again for each record (15.B S2, F1). The answers are the walks'. (Past MaxIn members the subquery stays
// and is hashed once: TestAListOfValuesNamingNoRecordIsAnINSubquery.)
func TestAReadNamingNoRecordIsComputedOncePerStatement(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	folder.Peers = map[string]model.Resource{"folder": folder}
	s := newStore(t, []model.Resource{folder}).(*postgres.Store)
	var chain []string // root, mid, leaf
	for i := range 3 {
		rec := model.NewRecord(model.Record{}, model.Stamp{})
		if i > 0 {
			rec["parent"] = chain[i-1]
		}
		chain = append(chain, rec["id"].(string))
		if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("folder", rec) }); err != nil {
			t.Fatal(err)
		}
	}
	path := func(down bool, from string) *model.Expr {
		return &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent", Down: down,
			Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: from}}}
	}
	scope := func(cs ...model.Cond) []model.Where {
		ws, err := folder.Scope(cs)
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	// (a where on parent cannot be computed on the root, whose parent is NULL: id is never NULL)
	mid := &model.Expr{Op: model.ExprValues, Resource: "folder", Field: "id", Conds: []model.Cond{model.CondEq("id", chain[1])}}
	above := &model.Expr{Op: model.ExprValues, Resource: "folder", Field: "id", Conds: []model.Cond{model.CondExpr("id", nil, model.In, path(false, chain[1]))}}
	for _, c := range []struct {
		name string
		fs   []model.Where
		want []string
	}{
		{"a list read twice", scope(model.CondExpr("id", nil, model.In, mid), model.CondExpr("id", nil, model.In, mid)), chain[1:2]},
		{"in a path down from a literal", []model.Where{{Field: "id", Cmp: model.In, Value: path(true, chain[1])}}, chain[1:]},
		{"not in a path down from a literal", []model.Where{{Field: "id", Cmp: model.NotIn, Value: path(true, chain[1])}}, chain[:1]},
		{"a list whose where reads a path", scope(model.CondExpr("parent", nil, model.In, above)), chain[1:]},
	} {
		var sql, plan string
		var got []string
		err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			var args []any
			var err error
			if sql, args, err = s.ListSQLForTest(t.Context(), tx, "folder", model.Query{Filters: c.fs, SortField: "created_at", SortType: model.Time, Limit: 100}); err != nil {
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
				recs, err := tx.List("folder", model.Query{Filters: c.fs, SortField: "created_at", SortType: model.Time, Limit: 100})
				for _, r := range recs {
					got = append(got, r["id"].(string))
				}
				return err
			})
		}
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, sql)
		}
		// a List asks each such read once and binds its members (RT89 Q1): the statement holds no subquery, no CTE, no lateral
		if strings.Contains(sql, "(SELECT") || strings.Contains(sql, "WITH ") || strings.Contains(sql, "LATERAL") || !strings.Contains(sql, " IN ($") {
			t.Errorf("%s: the read is not bound as values:\n%s\n%s", c.name, sql, plan)
		}
		slices.Sort(got)
		if want := slices.Sorted(slices.Values(c.want)); !slices.Equal(got, want) {
			t.Errorf("%s: the list is %v, want %v", c.name, got, c.want)
		}
	}
}

// A path writes its recursive walk once, whatever reads it: its members and its condition of being computable come from one query
// (Path.levelCTE_agrees), for a list asked of the database and for one filtering a list, a seed read of the record judged or not.
func TestAPathIsOneWalkInTheStatement(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	s := newStore(t, []model.Resource{folder}).(*postgres.Store)
	var root string
	for i := range 3 {
		rec := model.NewRecord(model.Record{}, model.Stamp{})
		if i > 0 {
			rec["parent"] = root
		}
		root = rec["id"].(string)
		if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("folder", rec) }); err != nil {
			t.Fatal(err)
		}
	}
	up := func(seed *model.Expr) *model.Expr {
		return &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent", Args: []*model.Expr{seed}}
	}
	lit := &model.Expr{Op: model.ExprLit, Type: model.Ref, Value: root}
	outer := &model.Expr{Op: model.ExprOuter, Type: model.Ref, Field: "parent"}
	err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		sql, err := s.ReadSQLForTest(t.Context(), tx, up(lit))
		if err != nil {
			return err
		}
		if n := strings.Count(sql, "WITH RECURSIVE"); n != 1 {
			t.Errorf("the members of a path: %d walks, want 1:\n%s", n, sql)
		}
		// a literal seed names no record: the List asked its walk once on its own and bound the members, so its statement has none (RT89 Q1)
		for name, c := range map[string]struct {
			seed  *model.Expr
			walks int
		}{"literal seed": {lit, 0}, "seed of the record judged": {outer, 1}} {
			seed := c.seed
			for _, cmp := range []model.Cmp{model.In, model.NotIn} {
				sql, _, err := s.ListSQLForTest(t.Context(), tx, "folder", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100,
					Filters: []model.Where{{Field: "id", Cmp: cmp, Value: up(seed)}}})
				if err != nil {
					return err
				}
				if n := strings.Count(sql, "WITH RECURSIVE"); n != c.walks {
					t.Errorf("%s, %v: a list filtered by a path has %d walks, want %d:\n%s", name, cmp, n, c.walks, sql)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The depth cap of a walk is no filter on its work table: with one, PostgreSQL estimates the table at a third of its rows, hashes it, and
// reads the walked table again at every step of every walk (twice the time of the uncapped walk on a list of 10,000 rows, P7). The plan
// hashes the walked table, which a walk reads again as it is.
func TestTheDepthCapOfAWalkLeavesTheJoinToHashTheTable(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	s := newStore(t, []model.Resource{folder}).(*postgres.Store)
	var root string
	for i := range 6 {
		rec := model.NewRecord(model.Record{}, model.Stamp{})
		if i > 0 {
			rec["parent"] = root
		}
		root = rec["id"].(string)
		if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("folder", rec) }); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), "ANALYZE folders"); return err }); err != nil {
		t.Fatal(err)
	}
	walk := &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent",
		Args: []*model.Expr{{Op: model.ExprOuter, Type: model.Ref, Field: "parent"}}}
	err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		sql, args, err := s.ListSQLForTest(t.Context(), tx, "folder", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100,
			Filters: []model.Where{{Field: "id", Cmp: model.In, Value: walk}}})
		if err != nil {
			return err
		}
		rows, err := tx.Query(t.Context(), "EXPLAIN "+sql, args...)
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for i, l := range lines[:len(lines)-1] {
			if strings.Contains(l, "->  Hash ") && strings.Contains(lines[i+1], "WorkTable Scan") {
				t.Errorf("the plan hashes the work table of the walk:\n%s", strings.Join(lines, "\n"))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// K of a path is what PathDepth says for the context of the read: a chain of K steps is computed, one of K + 1 is not, up and down, and a
// cycle within K still is (Path.pathK_exact, pathK_cycle_stops).
func TestAPathWalksKStepsAndNoMore(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	s := newStore(t, []model.Resource{folder}).(*postgres.Store)
	var ids []string
	for i := range 5 {
		rec := model.NewRecord(model.Record{}, model.Stamp{})
		if i > 0 {
			rec["parent"] = ids[i-1]
		}
		ids = append(ids, rec["id"].(string))
		if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("folder", rec) }); err != nil {
			t.Fatal(err)
		}
	}
	walk := func(from string, down bool, k int) bool {
		s.PathDepth = func(context.Context) int { return k }
		var ok bool
		err := s.View(t.Context(), func(tx model.Tx) (err error) {
			_, ok, err = tx.Members(&model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent", Down: down,
				Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: from}}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for _, c := range []struct {
		from string
		down bool
	}{{ids[4], false}, {ids[0], true}} {
		for k, want := range map[int]bool{4: true, 3: false, 64: true} {
			if got := walk(c.from, c.down, k); got != want {
				t.Errorf("down %v, K = %d: computed %v, want %v", c.down, k, got, want)
			}
		}
	}
}
