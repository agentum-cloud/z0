// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// A list of several partitions with include_deleted (open to any reader) is bounded too: it reads at most a page of the live rows and a page
// of the deleted rows of each partition, in one statement, never the table; and its pages are the rows, in the order, of the query that reads
// every row of the partitions of the list.
func TestAListPageWithIncludeDeletedReadsAtMostAPageOfEachPartition(t *testing.T) {
	s, tiny := skewedTable(t)
	var hundred string
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(t.Context(), `SELECT company_id::text FROM invoices GROUP BY company_id HAVING count(*) = 100 LIMIT 1`).Scan(&hundred); err != nil {
			return err
		}
		for _, q := range []string{ // 60 of the 100 rows of one company and two of the five companies of one row are deleted
			`UPDATE invoices SET deleted_at = now() WHERE id IN (SELECT id FROM invoices WHERE company_id = '` + hundred + `' ORDER BY number LIMIT 60)`,
			`UPDATE invoices SET deleted_at = now() WHERE company_id = ANY(ARRAY['` + tiny[0].(string) + `', '` + tiny[1].(string) + `']::uuid[])`,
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
	ids := append(append(unknownIDs(25), tiny...), hundred)
	const limit = 50
	var bound int // a page of the live rows and a page of the deleted rows of each partition of the list
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), `SELECT coalesce(sum(least(live, $2) + least(dead, $2)), 0)::int FROM (SELECT count(*) FILTER (WHERE deleted_at IS NULL) AS live, count(*) FILTER (WHERE deleted_at IS NOT NULL) AS dead FROM invoices WHERE company_id = ANY($1::uuid[]) GROUP BY company_id) c`, ids, limit).Scan(&bound)
	}); err != nil {
		t.Fatal(err)
	}
	for _, sortField := range []string{"created_at", "updated_at", "number"} {
		for _, desc := range []bool{false, true} {
			var after *model.Position
			for page := range 3 {
				q := listQuery(t, ids, sortField, desc, after, limit)
				q.IncludeDeleted = true
				sqls, read := explainAll(t, s, q)
				if read > bound {
					t.Errorf("by %s desc=%v, page %d, include_deleted: a page read %d rows of the table, the bound is %d", sortField, desc, page, read, bound)
				}
				if len(sqls) != 1 || !strings.Contains(sqls[0], "LATERAL") {
					t.Fatalf("by %s desc=%v, include_deleted: want one statement, the merge of the partitions, got %d:\n%s", sortField, desc, len(sqls), strings.Join(sqls, "\n"))
				}
				var recs []model.Record
				if err := s.View(t.Context(), func(tx model.Tx) (err error) { recs, err = tx.List("invoice", q); return err }); err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, r := range recs {
					got = append(got, r["id"].(string))
				}
				dir := map[bool]string{false: "", true: " DESC"}[desc]
				var want []string
				if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
					rows, err := tx.Query(t.Context(), `SELECT id::text FROM invoices WHERE company_id = ANY($1::uuid[]) ORDER BY "`+sortField+`"`+dir+`, id`+dir+` OFFSET $2 LIMIT $3`, ids, page*limit, limit)
					if err != nil {
						return err
					}
					want, err = pgx.CollectRows(rows, pgx.RowTo[string])
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if len(want) == 0 || !slices.Equal(got, want) {
					t.Fatalf("by %s desc=%v, page %d, include_deleted: got %d ids, the query of every row has %d, or their order differs", sortField, desc, page, len(got), len(want))
				}
				last := recs[len(recs)-1]
				after = &model.Position{Value: last[sortField], ID: last["id"].(string)}
			}
		}
	}
}
