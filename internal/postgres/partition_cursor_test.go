// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"slices"
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// A cursor page of a list of several partitions reads at most a page of each partition, also when the sort column holds the same value in
// many rows (a bulk import, a backfill, one UPDATE of many rows): the cursor is compared as a row of the index of the partition, so the
// planner does not take the index of the sort over the whole table inside each scan of the merge.

// cursorShape is a store of companies partitions of rows invoices each (a fifth of them deleted when deleted): created_at differs for
// every row, updated_at is one value for all, number has seven values. It returns the first five company ids, the list.
func cursorShape(t *testing.T, companies, rows int, deleted bool) (*postgres.Store, []any) {
	t.Helper()
	s := newStore(t, lateralResources(true)).(*postgres.Store)
	del := "NULL"
	if deleted {
		del = "CASE WHEN g % 5 = 0 THEN timestamptz '2026-02-01' END"
	}
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		for _, q := range []string{
			`INSERT INTO companies (id, version, created_at, updated_at) SELECT gen_random_uuid(), 1, '2026-01-01', '2026-01-01' FROM generate_series(1, ` + strconv.Itoa(companies) + `)`,
			`WITH c AS (SELECT id, row_number() OVER (ORDER BY id) AS k FROM companies)
			 INSERT INTO invoices (id, version, created_at, updated_at, deleted_at, company_id, number)
			 SELECT gen_random_uuid(), 1, timestamptz '2026-01-01' + (g * 3000 + c.k) * interval '1 second', '2026-01-01', ` + del + `, c.id, g % 7
			 FROM c, generate_series(1, ` + strconv.Itoa(rows) + `) g`,
			`ANALYZE invoices`,
		} {
			if _, err := tx.Exec(t.Context(), q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var ids []any
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		rs, err := tx.Query(t.Context(), `SELECT id::text FROM companies ORDER BY id LIMIT 5`)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rs, pgx.RowTo[string])
		for _, id := range got {
			ids = append(ids, id)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s, ids
}

// cursorBound is the most rows a page of the list reads: the walk (20 pages of the sort index, none with include_deleted) and, for each
// partition, a page of its live rows (with include_deleted a page of its deleted rows as well); a partition of at most two pages may be
// read whole, because the planner may take its rows and sort them.
func cursorBound(t *testing.T, s *postgres.Store, ids []any, limit int, includeDeleted bool) int {
	t.Helper()
	page := func(n string) string { return "(CASE WHEN " + n + " <= 2 * $2 THEN " + n + " ELSE $2 END)" }
	sum, walk := page("live"), 20*limit
	if includeDeleted {
		sum, walk = page("live")+" + "+page("dead"), 0
	}
	var bound int
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), `SELECT coalesce(sum(`+sum+`), 0)::int FROM (SELECT count(*) FILTER (WHERE deleted_at IS NULL) AS live, count(*) FILTER (WHERE deleted_at IS NOT NULL) AS dead FROM invoices WHERE company_id = ANY($1::uuid[]) GROUP BY company_id) c`, ids, limit).Scan(&bound)
	}); err != nil {
		t.Fatal(err)
	}
	return bound + walk
}

func TestCursorPagesSortedByRepeatedValuesReadAtMostAPageOfEachPartition(t *testing.T) {
	const limit = 50
	for _, shape := range []struct {
		companies, rows int
		deleted         bool
	}{{200, 1000, false}, {2000, 100, true}} {
		s, ids := cursorShape(t, shape.companies, shape.rows, shape.deleted)
		for _, sortField := range []string{"updated_at", "number", "created_at"} {
			for _, inc := range []bool{false, true} {
				bound := cursorBound(t, s, ids, limit, inc)
				live, dir := " AND deleted_at IS NULL", map[bool]string{false: "", true: " DESC"}
				if inc {
					live = ""
				}
				for _, desc := range []bool{false, true} {
					var after *model.Position
					for page := range 4 {
						q := listQuery(t, ids, sortField, desc, after, limit)
						q.IncludeDeleted = inc
						sqls, read := explainAll(t, s, q)
						if read > bound {
							t.Errorf("%d x %d by %s desc=%v include_deleted=%v, page %d: a page read %d rows of the table, the bound is %d", shape.companies, shape.rows, sortField, desc, inc, page, read, bound)
						}
						var recs []model.Record
						if err := s.View(t.Context(), func(tx model.Tx) (err error) { recs, err = tx.List("invoice", q); return err }); err != nil {
							t.Fatal(err)
						}
						var got, want []string
						for _, r := range recs {
							got = append(got, r["id"].(string))
						}
						if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error { // the plain query: the list as one filter
							rs, err := tx.Query(t.Context(), `SELECT id::text FROM invoices WHERE company_id = ANY($1::uuid[])`+live+` ORDER BY "`+sortField+`"`+dir[desc]+`, id`+dir[desc]+` OFFSET $2 LIMIT $3`, ids, page*limit, limit)
							if err != nil {
								return err
							}
							want, err = pgx.CollectRows(rs, pgx.RowTo[string])
							return err
						}); err != nil {
							t.Fatal(err)
						}
						if len(want) == 0 || !slices.Equal(got, want) {
							t.Fatalf("%d x %d by %s desc=%v include_deleted=%v, page %d: got %d ids, the plain query has %d, or their order differs (statements: %d)", shape.companies, shape.rows, sortField, desc, inc, page, len(got), len(want), len(sqls))
						}
						if len(recs) < limit {
							break
						}
						last := recs[len(recs)-1]
						after = &model.Position{Value: last[sortField], ID: last["id"].(string)}
					}
				}
			}
		}
	}
}

// The page after the first of a list of five partitions of a table of 2,000, ordered by a column with one value: 5 x 100 rows.
func TestACursorPageByAConstantColumnDoesNotReadTheTable(t *testing.T) {
	const limit = 50
	s, ids := cursorShape(t, 2000, 100, false)
	q := listQuery(t, ids, "updated_at", false, nil, limit)
	var first []model.Record
	if err := s.View(t.Context(), func(tx model.Tx) (err error) { first, err = tx.List("invoice", q); return err }); err != nil {
		t.Fatal(err)
	}
	last := first[len(first)-1]
	q = listQuery(t, ids, "updated_at", false, &model.Position{Value: last["updated_at"], ID: last["id"].(string)}, limit)
	if _, read := explainAll(t, s, q); read > cursorBound(t, s, ids, limit, false) {
		t.Errorf("the page after the first read %d rows of the table, the bound is %d", read, cursorBound(t, s, ids, limit, false))
	}
}
