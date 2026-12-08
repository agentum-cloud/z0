// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// A list page of a partitioned resource whose list names several partitions is read as the merge of one index scan for each partition, so a
// page reads at most one page of rows for each partition of the list, whatever the shape of the data: never the table, however few rows the
// companies of the list hold. These tests keep the bound (the rows the scans of the table read, in EXPLAIN ANALYZE), and that the pages are
// the rows, in the order, of the query that reads the list as one filter.

// lateralResources are a company and its invoices, partitioned by the edge to the company or (plain) not declared, which reads the list of
// the request as one filter.
func lateralResources(partitioned bool) []model.Resource {
	company := model.Resource{Name: "company", Plural: "companies", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}}
	invoice := model.Resource{Name: "invoice", Plural: "invoices", Fields: []model.Field{
		{Name: "company_id", Type: model.Ref, Target: "company", Immutable: true},
		{Name: "number", Type: model.Int, Sort: true},
	}}
	if partitioned {
		invoice.Partition = model.Partition{Kind: model.PartitionPath, Path: "company"}
	}
	peers := map[string]model.Resource{"company": company, "invoice": invoice}
	company.Peers, invoice.Peers = peers, peers
	return []model.Resource{company, invoice}
}

// listQuery is the query of a page of the invoices that the scope of a list of partitions makes: a deny of the ids outside the list.
func listQuery(t *testing.T, ids []any, sortField string, desc bool, after *model.Position, limit int) model.Query {
	t.Helper()
	invoice := lateralResources(true)[1]
	ws, err := invoice.Scope([]model.Cond{model.CondUnless(model.CondAll(), model.CondNotInArray("company_id", ids))})
	if err != nil {
		t.Fatal(err)
	}
	sortType := model.Time
	if sortField == "number" {
		sortType = model.Int
	}
	return model.Query{Filters: ws, SortField: sortField, SortType: sortType, Desc: desc, After: after, Limit: limit}
}

// explain is the statement of q, its plan with the counts of the rows (EXPLAIN ANALYZE), and the rows the scans of a table read in it: the
// rows each scan returned and the rows it removed by a filter, for every loop.
func explain(t *testing.T, s *postgres.Store, q model.Query) (sql string, read int) {
	t.Helper()
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		var args []any
		var err error
		if sql, args, err = s.ListSQLForTest(t.Context(), tx, "invoice", q); err != nil {
			return err
		}
		read, err = scanned(t, tx, sql, args)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return sql, read
}

// explainAll is every statement the page of q runs (a page of a list of several partitions runs one or two) and the rows their scans of the
// table read together.
func explainAll(t *testing.T, s *postgres.Store, q model.Query) (sqls []string, read int) {
	t.Helper()
	if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		var argss [][]any
		var err error
		if _, sqls, argss, err = s.ListStatementsForTest(t.Context(), tx, "invoice", q); err != nil {
			return err
		}
		for i, sql := range sqls {
			n, err := scanned(t, tx, sql, argss[i])
			if err != nil {
				return err
			}
			read += n
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return sqls, read
}

// scanned is the rows the scans of a table read in the plan of sql (EXPLAIN ANALYZE).
func scanned(t *testing.T, tx pgx.Tx, sql string, args []any) (int, error) {
	t.Helper()
	var raw []byte
	if err := tx.QueryRow(t.Context(), "EXPLAIN (ANALYZE, FORMAT JSON) "+sql, args...).Scan(&raw); err != nil {
		return 0, err
	}
	var top []struct{ Plan map[string]any }
	if err := json.Unmarshal(raw, &top); err != nil {
		return 0, err
	}
	// the rows of a scan are the average of its loops, printed to two decimals: each loop may be 0.005 of a row off
	var walk func(n map[string]any) (sum, slack float64)
	walk = func(n map[string]any) (sum, slack float64) {
		if _, scan := n["Relation Name"]; scan {
			rows, _ := n["Actual Rows"].(float64)
			removed, _ := n["Rows Removed by Filter"].(float64)
			loops, _ := n["Actual Loops"].(float64)
			sum += (rows + removed) * loops
			slack += 0.005 * loops
		}
		kids, _ := n["Plans"].([]any)
		for _, k := range kids {
			s, sl := walk(k.(map[string]any))
			sum, slack = sum+s, slack+sl
		}
		return sum, slack
	}
	sum, slack := walk(top[0].Plan)
	return int(math.Max(0, math.Ceil(sum-slack))), nil
}

func unknownIDs(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = model.NewID()
	}
	return out
}

// The skewed shapes of a table of 200,000 invoices of 2,005 companies (2,000 of 100 rows, each in its own block of time, and five of one
// row, the newest): a list of seats in companies that hold nothing or less than a page, a service of 5,000 seats of which a few hold the
// newest rows, and the uniform lists. A page reads, for each partition of the list, at most the rows of a page of it (Rows Removed by Filter
// counts, so a walk of the table with the list as a filter is the whole table).
func TestAListPageReadsAtMostAPageOfEachPartition(t *testing.T) {
	s := newStore(t, lateralResources(true)).(*postgres.Store)
	if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		for _, q := range []string{
			`INSERT INTO companies (id, version, created_at, updated_at) SELECT gen_random_uuid(), 1, '2026-01-01', '2026-01-01' FROM generate_series(1, 2005)`,
			`WITH c AS (SELECT id, row_number() OVER (ORDER BY id) AS k FROM companies)
			 INSERT INTO invoices (id, version, created_at, updated_at, company_id, number)
			 SELECT gen_random_uuid(), 1, timestamptz '2026-01-01' + ((c.k-1)*100 + g) * interval '1 second', '2026-01-01', c.id, g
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
	ids := func(query string) (out []any) {
		if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			rows, err := tx.Query(t.Context(), query)
			if err != nil {
				return err
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[string])
			for _, id := range got {
				out = append(out, id)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	newest10 := ids(`SELECT company_id::text FROM invoices GROUP BY company_id HAVING count(*) = 100 ORDER BY max(created_at) DESC LIMIT 10`)
	tiny5 := ids(`SELECT company_id::text FROM invoices GROUP BY company_id HAVING count(*) = 1`)
	hundreds := ids(`SELECT company_id::text FROM invoices GROUP BY company_id HAVING count(*) = 100`)
	oldest := ids(`SELECT company_id::text FROM invoices ORDER BY created_at LIMIT 1`) // its 100 rows are the oldest of the table
	const limit = 50
	const walkRows = postgres.WalkPagesForTest * limit // what the walk reads at most
	for _, c := range []struct {
		name string
		ids  []any
	}{
		{"30 seats: 25 in empty companies, 5 in companies of one row", append(unknownIDs(25), tiny5...)},
		{"300 seats: 295 in empty companies, 5 in companies of one row", append(unknownIDs(295), tiny5...)},
		{"5,000 seats, 10 of the companies that hold the newest 1,000 rows", append(unknownIDs(4990), newest10...)},
		{"5,000 seats, 5 of them in companies of one row", append(unknownIDs(4995), tiny5...)},
		{"30 seats: 29 in empty companies, one of the oldest 100 rows", append(unknownIDs(29), oldest...)},
		{"2 seats in companies of 100 rows", hundreds[:2]},
		{"40 seats in companies of 100 rows (uniform)", hundreds[:40]},
		{"5,000 seats: every company of 100 rows and the empty ones (uniform)", append(unknownIDs(3000), hundreds...)},
	} {
		for _, sortField := range []string{"created_at", "updated_at", "number"} {
			for _, desc := range []bool{false, true} {
				var want int // the rows of a page of each partition of the list: what the scans read, none more
				if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
					return tx.QueryRow(t.Context(), `SELECT coalesce(sum(least(n, $2)), 0)::int FROM (SELECT count(*) AS n FROM invoices WHERE company_id = ANY($1::uuid[]) GROUP BY company_id) c`, c.ids, limit).Scan(&want)
				}); err != nil {
					t.Fatalf("%s: %v", c.name, err)
				}
				q := listQuery(t, c.ids, sortField, desc, nil, limit)
				sqls, read := explainAll(t, s, q)
				if sortField == "created_at" { // logged: what a page reads and takes
					start := time.Now()
					if err := s.View(t.Context(), func(tx model.Tx) error { _, err := tx.List("invoice", q); return err }); err != nil {
						t.Fatal(err)
					}
					t.Logf("%s, desc=%v: %d rows read in %d statements (bound %d + the walk's %d), the page in %v", c.name, desc, read, len(sqls), want, walkRows, time.Since(start).Round(10*time.Microsecond))
				}
				if bound := want + walkRows; read > bound {
					t.Errorf("%s, by %s desc=%v: a page read %d rows of the table, the bound is %d (the walk's %d and a page of each partition that holds rows)", c.name, sortField, desc, read, bound, walkRows)
				}
				if len(sqls) == 0 || len(sqls) > 2 || !strings.Contains(sqls[0], `(SELECT * FROM "invoices"`) || len(sqls) == 2 && !strings.Contains(sqls[1], "LATERAL") {
					t.Errorf("%s, by %s: want the walk, then the merge of the partitions if the walk is short, got %d statements:\n%s", c.name, sortField, len(sqls), strings.Join(sqls, "\n"))
				}
				if strings.HasPrefix(c.name, "5,000 seats: every") && (len(sqls) != 1 || read > 3*limit) { // uniform: near the old cost, a page
					t.Errorf("%s, by %s desc=%v: uniform data is a page of the walk, got %d statements and %d rows read (a page is %d)", c.name, sortField, desc, len(sqls), read, limit)
				}
			}
		}
	}
}

// One partition (a list of one id, or a client that names the column itself) is the plain query on the index range of the partition.
func TestAPageOfOnePartitionIsOneQuery(t *testing.T) {
	s := newStore(t, lateralResources(true)).(*postgres.Store)
	one := unknownIDs(1)
	q := listQuery(t, one, "created_at", false, nil, 50)
	if sql, _ := explain(t, s, q); strings.Contains(sql, "LATERAL") {
		t.Errorf("a list of one id is merged:\n%s", sql)
	}
	q = listQuery(t, append(one, one[0]), "created_at", false, nil, 50) // duplicates make one
	if sql, _ := explain(t, s, q); strings.Contains(sql, "LATERAL") {
		t.Errorf("a list of two equal ids is merged:\n%s", sql)
	}
	q = listQuery(t, unknownIDs(30), "created_at", false, nil, 50)
	q.Filters = append(q.Filters, model.Where{Field: "company_id", Cmp: model.In, Value: []any{model.NewID()}})
	if sql, _ := explain(t, s, q); strings.Contains(sql, "LATERAL") {
		t.Errorf("a client that names the company is merged:\n%s", sql)
	}
}

// The pages of the merge, followed by their cursor in every sort and both directions, are the pages of the query that reads the list as one
// filter (the resource not declared as partitioned): the same ids in the same order, on random data with many equal sort values.
func TestTheMergedPagesAreThePagesOfTheOneQuery(t *testing.T) {
	rs := lateralResources(true)
	db := newDB(t, rs)
	merged := newStoreOver(t, db, rs...).(*postgres.Store)
	plain := newStoreOver(t, db, lateralResources(false)...).(*postgres.Store)
	rnd := rand.New(rand.NewPCG(7, 11))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var cids []any
	if err := merged.Do(t.Context(), func(tx model.Tx) error {
		for range 40 {
			rec := model.NewRecord(model.Record{}, model.Stamp{At: base})
			cids = append(cids, rec["id"])
			if err := tx.Insert("company", rec); err != nil {
				return err
			}
		}
		for range 3000 {
			c := cids[int(float64(len(cids))*rnd.Float64()*rnd.Float64())] // companies of very different sizes
			at := base.Add(time.Duration(rnd.IntN(300)) * time.Second)     // many equal sort values: the id breaks the tie
			rec := model.NewRecord(model.Record{"company_id": c, "number": json.Number(string(rune('0' + rnd.IntN(10))))}, model.Stamp{At: at})
			if err := tx.Insert("invoice", rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := merged.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), "ANALYZE invoices"); return err }); err != nil {
		t.Fatal(err)
	}
	var byWalk, byMerge, crossed int // the pages the walk answered, the pages the merge answered, and the cursors that went from the first to the second
	walk := func(s *postgres.Store, ids []any, sortField string, desc bool) (out []string) {
		var after *model.Position
		wasWalk := false
		for range 1000 {
			var page []model.Record
			if err := s.ViewForTest(t.Context(), func(tx pgx.Tx) (err error) {
				var sqls []string
				page, sqls, _, err = s.ListStatementsForTest(t.Context(), tx, "invoice", listQuery(t, ids, sortField, desc, after, 7))
				if s == merged {
					isWalk := len(sqls) == 1
					switch {
					case isWalk:
						byWalk++
					case wasWalk:
						byMerge++
						crossed++
					default:
						byMerge++
					}
					wasWalk = isWalk
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for _, r := range page {
				out = append(out, r["id"].(string))
			}
			if len(page) < 7 {
				return out
			}
			last := page[len(page)-1]
			after = &model.Position{Value: last[sortField], ID: last["id"].(string)}
		}
		t.Fatal("a list does not end")
		return nil
	}
	for i := range 12 {
		pick := slices.Clone(cids)
		rnd.Shuffle(len(pick), func(a, b int) { pick[a], pick[b] = pick[b], pick[a] })
		ids := pick[:[]int{2, 3, 5, 9, 17, 40}[i%6]]
		ids = append(ids, unknownIDs(i%4)...)
		ids = append(ids, ids[0]) // a duplicate: one partition once
		for _, sortField := range []string{"created_at", "updated_at", "number"} {
			for _, desc := range []bool{false, true} {
				if sqls, _ := explainAll(t, merged, listQuery(t, ids, sortField, desc, nil, 7)); !strings.Contains(sqls[0], `(SELECT * FROM "invoices"`) {
					t.Fatalf("the list of %d ids is not read by the walk:\n%s", len(ids), sqls[0])
				}
				got, want := walk(merged, ids, sortField, desc), walk(plain, ids, sortField, desc)
				if len(want) == 0 || !slices.Equal(got, want) {
					t.Fatalf("list %d (%d ids) by %s desc=%v: the merged pages are %d rows, the one query's are %d, or their order differs", i, len(ids), sortField, desc, len(got), len(want))
				}
			}
		}
	}
	t.Logf("pages read by the walk %d, by the merge %d, cursors that went from a walk page to a merge page %d", byWalk, byMerge, crossed)
	if byWalk == 0 || byMerge == 0 || crossed == 0 {
		t.Errorf("both plans and the cursor between them are tested: %d pages by the walk, %d by the merge, %d crossings", byWalk, byMerge, crossed)
	}
}
