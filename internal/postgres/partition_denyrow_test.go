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

// skewedTable is a store with 200,000 invoices of 2,005 companies (2,000 of 100 rows, each in its own block of time, five of one row, the
// newest) and the ids of the five companies of one row.
func skewedTable(t *testing.T) (s *postgres.Store, tiny []any) {
	t.Helper()
	s = newStore(t, lateralResources(true)).(*postgres.Store)
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		for _, q := range []string{
			`INSERT INTO companies (id, version, created_at, updated_at) SELECT gen_random_uuid(), 1, '2026-01-01', '2026-01-01' FROM generate_series(1, 2005)`,
			`WITH c AS (SELECT id, row_number() OVER (ORDER BY id) AS k FROM companies)
			 INSERT INTO invoices (id, version, created_at, updated_at, company_id, number)
			 SELECT gen_random_uuid(), 1, timestamptz '2026-01-01' + ((c.k-1)*100 + g) * interval '1 second', timestamptz '2026-01-01' + ((c.k-1)*100 + g) * interval '1 second', c.id, g
			 FROM c, generate_series(1, CASE WHEN c.k <= 2000 THEN 100 ELSE 1 END) g`,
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
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		rows, err := tx.Query(t.Context(), `SELECT company_id::text FROM invoices GROUP BY company_id HAVING count(*) = 1`)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, id := range got {
			tiny = append(tiny, id)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s, tiny
}

// A table whose scope has a deny row of its own beside the list of partitions (the deny side is an Any of the two) is read as the walk and
// the merge too: the list is found inside the Any, so a page reads at most the walk and a page of each partition of the list.
func TestAListPageOfATableWithADenyRowReadsAtMostAPageOfEachPartition(t *testing.T) {
	s, tiny := skewedTable(t)
	ids := append(unknownIDs(25), tiny...)
	invoice := lateralResources(true)[1]
	const limit = 50
	const walkRows = postgres.WalkPagesForTest * limit
	bound := walkRows + len(tiny) // 25 empty companies, five of one row
	for _, sortField := range []string{"created_at", "updated_at", "number"} {
		for _, desc := range []bool{false, true} {
			deny := model.CondAny(model.CondAll(model.CondEq("number", 99999)), model.CondNotInArray("company_id", ids))
			ws, err := invoice.Scope([]model.Cond{model.CondUnless(model.CondAll(), deny)})
			if err != nil {
				t.Fatal(err)
			}
			sortType := model.Time
			if sortField == "number" {
				sortType = model.Int
			}
			q := model.Query{Filters: ws, SortField: sortField, SortType: sortType, Desc: desc, Limit: limit}
			sqls, read := explainAll(t, s, q)
			t.Logf("by %s desc=%v: %d statements, %d rows read (bound %d)", sortField, desc, len(sqls), read, bound)
			if read > bound {
				t.Errorf("by %s desc=%v, with an author deny row: a page read %d rows of the table, the bound is %d", sortField, desc, read, bound)
			}
			if len(sqls) == 0 || !strings.Contains(sqls[0], `(SELECT * FROM "invoices"`) || len(sqls) == 2 && !strings.Contains(sqls[1], "LATERAL") {
				t.Errorf("by %s desc=%v, with an author deny row: want the walk, then the merge, got %d statements:\n%s", sortField, desc, len(sqls), strings.Join(sqls, "\n"))
			}
		}
	}
}
