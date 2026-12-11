// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// Scenario 21, the measure of the plan (section 9): B lists its docs beside 10,000 docs of A, and the test logs three medians of each side. B's
// list time GROWS with A's rows (a timing channel): its scope is an OR of CASE-wrapped IN lists, which PostgreSQL can only apply as a Filter on a scan in
// sort order, so it reads every doc of every org (README). The pool's tracer sees none of the app's statements; run with SAAS_AUTOEXPLAIN=1 to
// get them, with their plans, in the log of the server (the MARK-B statements bracket the one list of each side). The by-hand EXPLAIN at the end is
// only the plan of a list narrowed by org_id, which the app does not send.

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
	one := func(who string) time.Duration {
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
	median := func(who string) []time.Duration { // three medians of 31, to tell noise from growth
		return []time.Duration{one(who), one(who), one(who)}
	}
	mark := func(label string) { // a statement the server log shows in order (SAAS_AUTOEXPLAIN)
		if _, err := f.pool.Exec(context.Background(), "SELECT '"+label+"'"); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `ANALYZE docs`); err != nil {
		t.Fatal(err)
	}
	before := median("aB")
	mark("MARK-B-before-begin")
	f.req("aB", "GET", "/docs", "")
	mark("MARK-B-before-end")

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
	mark("MARK-B-after-begin")
	f.req("aB", "GET", "/docs", "")
	mark("MARK-B-after-end")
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
