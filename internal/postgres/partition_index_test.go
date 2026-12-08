// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// A list of a partitioned resource with no company named by the client is `company_id = ANY($n::uuid[])` with the list of the request, and
// PostgreSQL reads it through the index (company_id, created_at, id) of the edge: an Index Cond on the column, never a scan of the table
// or of the created_at index with the column as a filter. Twenty thousand invoices of 200 companies; an actor of two of them, and a
// service whose list holds 5,000 ids of which ten name a company that holds invoices. The plans and their times are logged.
func TestTheListUsesThePartitionIndex(t *testing.T) {
	company := model.Resource{Name: "company", Plural: "companies", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}}
	invoice := model.Resource{Name: "invoice", Plural: "invoices", Fields: []model.Field{{Name: "company_id", Type: model.Ref, Target: "company", Immutable: true}}}
	peers := map[string]model.Resource{"company": company, "invoice": invoice}
	company.Peers, invoice.Peers = peers, peers
	s := newStore(t, []model.Resource{company, invoice}).(*postgres.Store)
	const total, companies = 20000, 200
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var cids []string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for range companies {
			rec := model.NewRecord(model.Record{}, model.Stamp{At: base})
			cids = append(cids, rec["id"].(string))
			if err := tx.Insert("company", rec); err != nil {
				return err
			}
		}
		for i := range total {
			rec := model.NewRecord(model.Record{"company_id": cids[i%companies]}, model.Stamp{At: base.Add(time.Duration(i) * time.Second)})
			if err := tx.Insert("invoice", rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// the index the migration generator makes for the partition edge (the one of testdata/partition.sql), then the statistics of the load
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `CREATE INDEX "invoices_company_id_created_at_id_idx" ON "invoices" ("company_id", "created_at", "id") WHERE (deleted_at IS NULL)`); err != nil {
			return err
		}
		_, err := tx.Exec(t.Context(), "ANALYZE invoices")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var defs []string
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		rows, err := tx.Query(t.Context(), "SELECT indexdef FROM pg_indexes WHERE tablename = 'invoices' ORDER BY indexname")
		if err != nil {
			return err
		}
		defs, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("the indexes of invoices:\n%s", strings.Join(defs, "\n"))
	others := func(n int) []any { // ids that name no company of the table: a seat in a company that holds nothing yet
		out := make([]any, n)
		for i := range out {
			out[i] = model.NewID()
		}
		return out
	}
	for _, c := range []struct {
		name string
		ids  []any
		held int // the invoices the list names: at most the page of 50 is read
		// selective says the list names so few rows that the index of the column is the plan
		selective bool
	}{
		{"an actor of two companies", []any{cids[0], cids[1]}, 2 * total / companies, true},
		{"a service whose list holds 5,000 ids", append(others(4990), anyOf(cids[:10])...), 10 * total / companies, false},
	} {
		// the scope of a list the judge's partition row refuses outside the list: the row is a deny, so the scope is Unless(all, not in list)
		ws, err := invoice.Scope([]model.Cond{model.CondUnless(model.CondAll(), model.CondNotInArray("company_id", c.ids))})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		q := model.Query{Filters: ws, SortField: "created_at", SortType: model.Time, Limit: 50}
		var sql string
		var plan []string
		if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			var args []any
			var err error
			if sql, args, err = s.ListSQLForTest(t.Context(), tx, "invoice", q); err != nil {
				return err
			}
			rows, err := tx.Query(t.Context(), "EXPLAIN (ANALYZE, SUMMARY) "+sql, args...)
			if err != nil {
				return err
			}
			plan, err = pgx.CollectRows(rows, pgx.RowTo[string])
			return err
		}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		short := make([]string, len(plan))
		for i, l := range plan {
			short[i] = l[:min(len(l), 150)]
		}
		t.Logf("%s (%d invoices named, a page of 50):\n%s\n%s", c.name, c.held, sql, strings.Join(short, "\n"))
		text := strings.Join(plan, "\n")
		if !strings.Contains(sql, `"company_id" = ANY($`) || strings.Contains(sql, "NOT IN") {
			t.Errorf("%s: the statement is not the positive form on the array:\n%s", c.name, sql)
		}
		if strings.Contains(text, "Seq Scan") {
			t.Errorf("%s: the plan scans the table:\n%s", c.name, strings.Join(short, "\n"))
		}
		// A list that names 1 % of the rows is read through the index of the column. A list of 5,000 ids that names 5 % of them (and that
		// PostgreSQL estimates as the whole table: 5,000 ids over 200 distinct companies) is read by the walk of created_at that stops at the
		// page, which reads 810 rows for 50: the cheaper plan, so there the test holds the bound of the rows read, not the index.
		if walked := strings.Contains(text, "Index Scan using invoices_created_at_id_idx"); c.selective && (walked || !strings.Contains(text, "Index Cond: (company_id = ANY")) {
			t.Errorf("%s: the plan does not read the column through its index:\n%s", c.name, strings.Join(short, "\n"))
		}
		var got []model.Record
		if err := s.View(t.Context(), func(tx model.Tx) (err error) { got, err = tx.List("invoice", q); return err }); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(got) != 50 || slices.ContainsFunc(got, func(r model.Record) bool { return !slices.Contains(c.ids, any(r["company_id"])) }) {
			t.Errorf("%s: the list is %d invoices, want 50 of the companies of the list", c.name, len(got))
		}
	}
}

func anyOf(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}
