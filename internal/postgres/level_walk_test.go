// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// What Path.lean assumes of PostgreSQL 18 for the level walk (levelCTE_agrees), one case for each line of its header.
func TestTheLevelWalkAssumptionsOfPostgreSQL(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	s := newStore(t, []model.Resource{folder}).(*postgres.Store)
	for _, c := range []struct{ name, sql, want string }{
		// over every row so far a round would make 1, 2, 4, 8 rows: 15, not 4
		{"UNION ALL runs the recursive term on the last round's rows only",
			`WITH RECURSIVE c(d) AS (SELECT 0 UNION ALL SELECT d + 1 FROM c WHERE d < 3) SELECT count(*)::text FROM c`, "4"},
		{"EXCEPT is set difference without duplicates",
			`SELECT array_agg(y ORDER BY y)::text FROM (SELECT * FROM (VALUES (1), (1), (2), (3)) v(y) EXCEPT SELECT unnest('{2}'::int[])) z(y)`, "{1,3}"},
		{"EXCEPT ALL keeps a duplicate (the control)",
			`SELECT array_agg(y ORDER BY y)::text FROM (SELECT * FROM (VALUES (1), (1), (2), (3)) v(y) EXCEPT ALL SELECT unnest('{2}'::int[])) z(y)`, "{1,1,3}"},
		{"array_agg over no row is NULL",
			`SELECT (array_agg(y) IS NULL)::text FROM (SELECT 1 WHERE FALSE) z(y)`, "true"},
		{"the anchor with no seed is one row, never NULL",
			`SELECT count(*) || ' ' || bool_and(a = '{}') FROM (SELECT coalesce(array_agg(DISTINCT x), '{}') FROM (SELECT NULL::uuid) t(x) WHERE x IS NOT NULL) s(a)`, "1 true"},
		{"array order is irrelevant to = ANY and unnest",
			`SELECT ((2 = ANY('{3,2,1}'::int[])) = (2 = ANY('{1,2,3}'::int[])) AND (SELECT array_agg(u ORDER BY u) FROM unnest('{3,1,2}'::int[]) u) = '{1,2,3}')::text`, "true"},
		{"|| appends the right array to the left, the empty one too",
			`SELECT ('{1,2}'::int[] || '{3,1}'::int[])::text || ' ' || ('{}'::int[] || '{4}'::int[])::text || ' ' || ('{5}'::int[] || '{}'::int[])::text`, "{1,2,3,1} {4} {5}"},
		{"ORDER BY d DESC LIMIT 1 is the greatest level, one row per level",
			`WITH RECURSIVE c(d) AS (SELECT 0 UNION ALL SELECT d + 1 FROM c WHERE d < 5) SELECT ((SELECT d FROM c ORDER BY d DESC LIMIT 1) = max(d) AND count(*) = count(DISTINCT d))::text FROM c`, "true"},
	} {
		var got string
		if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error { return tx.QueryRow(t.Context(), c.sql).Scan(&got) }); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// complete is a store with n nodes, each linked to every other by a live link row (child, parent), and the path up the links from the first.
func complete(t *testing.T, n int) (*postgres.Store, *model.Expr) {
	t.Helper()
	node := model.Resource{Name: "node", Plural: "nodes"}
	link := model.Resource{Name: "link", Plural: "links", Fields: []model.Field{
		{Name: "child", Type: model.Ref, Target: "node", Inverse: "ups"}, {Name: "parent", Type: model.Ref, Target: "node", Inverse: "downs"}}}
	s := newStore(t, []model.Resource{node, link}).(*postgres.Store)
	ids := make([]string, n)
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for i := range ids {
			rec := model.NewRecord(model.Record{}, model.Stamp{})
			ids[i] = rec["id"].(string)
			if err := tx.Insert("node", rec); err != nil {
				return err
			}
		}
		for _, c := range ids {
			for _, p := range ids {
				if c != p {
					if err := tx.Insert("link", model.NewRecord(model.Record{"child": c, "parent": p}, model.Stamp{})); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s, &model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "link", Key: "child", Field: "parent",
		Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: ids[0]}}}
}

// The frontier of a round subtracts the ids met as a set: on three nodes linked both ways, K = 1, the walk ends at round 1 (each other
// node is met there) and computes. With EXCEPT ALL the seed, reached twice in round 2 and met once, comes back and the walk is refused
// (Path.level_except_breaks).
func TestTheLevelWalkSubtractsTheIdsMetAsASet(t *testing.T) {
	t.Parallel()
	s, path := complete(t, 3)
	s.PathDepth = func(context.Context) int { return 1 }
	var sql string
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) (err error) { sql, err = s.ReadSQLForTest(t.Context(), tx, path); return err }); err != nil {
		t.Fatal(err)
	}
	if strings.Count(sql, " EXCEPT SELECT") != 1 || strings.Contains(sql, "$2") {
		t.Fatalf("not one walk from $1:\n%s", sql)
	}
	for q, want := range map[string]int{sql: 3, strings.Replace(sql, " EXCEPT SELECT", " EXCEPT ALL SELECT", 1): -1} {
		var out []any // nil: the list cannot be computed
		if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error { return tx.QueryRow(t.Context(), q, path.Args[0].Value).Scan(&out) }); err != nil {
			t.Fatal(err)
		}
		if got := map[bool]int{true: -1, false: len(out)}[out == nil]; got != want {
			t.Errorf("%d members (-1: not computable), want %d:\n%s", got, want, q)
		}
	}
}

// Each id is extended once: on the verdict's dense graph (100 nodes, 9,900 links, K = 64) the walk reads each link once, 9,900 rows, where
// the walk over (id, d) read them again at every depth (92 ms; this one about 2 ms). The answer: every node, computable.
func TestTheLevelWalkReadsEachLinkOnceOnADenseGraph(t *testing.T) {
	t.Parallel()
	const n = 100
	s, path := complete(t, n)
	var out []any
	ok := false
	if err := s.View(t.Context(), func(tx model.Tx) (err error) { out, ok, err = tx.Members(path); return err }); err != nil {
		t.Fatal(err)
	}
	if !ok || len(out) != n {
		t.Fatalf("%d members, computable %v; want %d, true", len(out), ok, n)
	}
	var lines []string
	err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		sql, err := s.ReadSQLForTest(t.Context(), tx, path)
		if err != nil {
			return err
		}
		rows, err := tx.Query(t.Context(), "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) "+sql, path.Args[0].Value)
		if err != nil {
			return err
		}
		lines, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	actual := regexp.MustCompile(`actual rows=([0-9.]+) loops=([0-9]+)`)
	read := 0.0
	for _, l := range lines {
		if m := actual.FindStringSubmatch(l); m != nil && strings.Contains(l, " on links ") {
			r, _ := strconv.ParseFloat(m[1], 64)
			loops, _ := strconv.Atoi(m[2])
			read += r * float64(loops)
		}
	}
	t.Logf("%v link rows read, %s", read, lines[len(lines)-1]) // the last line: Execution Time
	if read == 0 || read > n*(n-1) {
		t.Errorf("the walk read %v link rows, want at most %d:\n%s", read, n*(n-1), strings.Join(lines, "\n"))
	}
}
