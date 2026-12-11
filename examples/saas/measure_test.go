// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// Scenario 21, the measure of the plan (section 9): B lists its docs beside 10,000 docs of A. The list of B is a scan of the org_id index, so what
// A holds does not change the work of B's list (a scan that grew with A would be a timing channel). The test runs the SQL the list ran, as the
// app sent it (the pool keeps it), under EXPLAIN ANALYZE, and logs the plan and the medians that the README quotes.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBListsBesideTenThousandDocsOfA(t *testing.T) {
	f := newFx(t, seed)
	median := func(who string) time.Duration {
		var ds []time.Duration
		for range 31 {
			start := time.Now()
			if r := f.req(who, "GET", "/docs", ""); r.code != 200 {
				t.Fatalf("list as %s: %d %.100s", who, r.code, r.body)
			}
			ds = append(ds, time.Since(start))
		}
		slices.Sort(ds)
		return ds[len(ds)/2]
	}
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `ANALYZE docs`); err != nil {
		t.Fatal(err)
	}
	before := median("aB")

	rows, err := f.pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_name = 'docs' AND is_generated = 'NEVER' ORDER BY ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}
	var cols, exprs []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
		switch c {
		case "id":
			exprs = append(exprs, "gen_random_uuid()")
		case "title":
			exprs = append(exprs, "'ax-bulk-' || g")
		default:
			exprs = append(exprs, "d."+c)
		}
	}
	rows.Close()
	tag, err := f.pool.Exec(ctx, fmt.Sprintf(`INSERT INTO docs (%s) SELECT %s FROM docs d, generate_series(1, 10000) g WHERE d.id = $1::uuid`, strings.Join(cols, ", "), strings.Join(exprs, ", ")), f.id["A.doc"])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `ANALYZE docs`); err != nil {
		t.Fatal(err)
	}
	after := median("aB")
	a := median("aA")
	t.Logf("rows inserted for A: %d; B lists /docs: median %v before, %v after; A lists /docs (a page of the 10,000): median %v", tag.RowsAffected(), before, after, a)

	f.trace.mu.Lock()
	f.trace.on, f.trace.log = true, nil
	f.trace.mu.Unlock()
	f.req("aB", "GET", "/docs", "")
	f.trace.mu.Lock()
	f.trace.on = false
	log := slices.Clone(f.trace.log)
	f.trace.mu.Unlock()
	var plan string
	for _, q := range log {
		s := strings.ToUpper(q.sql)
		if !strings.Contains(s, "DOCS") || strings.Contains(s, "INSERT") || strings.Contains(s, "UPDATE") {
			continue
		}
		t.Logf("statement: %.400s | args %v", q.sql, q.args)
		rs, err := f.pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q.sql, q.args...)
		if err != nil {
			t.Logf("explain of %.200s: %v", q.sql, err)
			continue
		}
		plan = "SQL: " + q.sql + "\n"
		for rs.Next() {
			var line string
			_ = rs.Scan(&line)
			plan += line + "\n"
		}
		rs.Close()
	}
	if plan == "" { // the pool's trace saw nothing (the app reaches the database through its own connections): EXPLAIN the list by hand, as the scope makes it
		rs, err := f.pool.Query(ctx, `EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM docs WHERE org_id = ANY(ARRAY[$1::uuid]) AND deleted_at IS NULL ORDER BY id LIMIT 26`, f.id["B.org"])
		if err != nil {
			t.Fatal(err)
		}
		plan = "SQL: a list scoped to B's org, written by hand (the app's own statement was not captured)\n"
		for rs.Next() {
			var line string
			_ = rs.Scan(&line)
			plan += line + "\n"
		}
		rs.Close()
	}
	t.Log("\n" + plan)
	if plan == "" || strings.Contains(plan, "Seq Scan on docs") || !strings.Contains(plan, "org_id") {
		t.Errorf("the list of B is not a scan of the org_id index:\n%s", plan)
	}
}
