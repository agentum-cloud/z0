// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

// Scenario 21, the measure of the plan (section 9): B lists its docs beside 10,000 docs of A. The test logs three medians of each side, and
// asserts the work bound of RT89 Q1: the buffers of docs (heap and indexes) that one list of B reads are the same beside A's rows as without
// them, within the descent of an index. A List binds the members of its scope's lists, so PostgreSQL answers each branch by its own index; as
// a subquery it had no estimate and the walk of the newest-first index read every doc of every org. The buffers are the table's statistics
// (the app's statements are not captured by the pool's tracer), which a backend flushes about a second after it goes idle. The claim is a
// work bound, not a closed timing channel: the time still depends on the planner's statistics and the shared buffers.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

//testhygiene:serial its medians are measured alone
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
	ctx := context.Background()
	f.owner()
	_, out := f.do("owner", "GET", "/decision_versions?limit=100", "")
	if i := strings.Index(out, "so that branch of a list reads the table"); i >= 0 { // each branch of a scoped list needs its index (the warning of a row, not of an input)
		t.Errorf("a seeded table warns of a branch with no index: %s", out[max(0, i-250):i+100])
	}
	buffers := func() (n int64) { // read until two reads 1.5 s apart agree: the counts of an idle backend are in by then
		for prev := int64(-1); n != prev; {
			prev = n
			time.Sleep(1500 * time.Millisecond) //testhygiene:ok the statistics of an idle backend are flushed after a second
			if err := f.pool.QueryRow(ctx, `SELECT coalesce(sum(heap_blks_read + heap_blks_hit + coalesce(idx_blks_read, 0) + coalesce(idx_blks_hit, 0)), 0)::bigint FROM pg_statio_user_tables WHERE relname = 'docs'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
		}
		return n
	}
	listBuffers := func() int64 { // what one list of B reads of docs
		start := buffers()
		f.req("aB", "GET", "/docs", "")
		return buffers() - start
	}
	for _, q := range []string{`ALTER TABLE docs SET (autovacuum_enabled = false)`, `ANALYZE docs`} { // a vacuum would read docs too
		if _, err := f.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { // the database goes back to pgtest's pool as it came: the pool's own cleanup runs after this one
		if _, err := f.pool.Exec(context.Background(), `ALTER TABLE docs RESET (autovacuum_enabled)`); err != nil {
			t.Error(err)
		}
	})
	before := median("aB")
	aloneBuffers := listBuffers()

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
	besideBuffers := listBuffers()
	after := median("aB")
	a := median("aA")
	t.Logf("rows inserted for A: %d; B lists /docs: median %v before, %v after; A lists /docs (a page of the 10,000): median %v", tag.RowsAffected(), before, after, a)

	t.Logf("buffers of docs read by B's list: %d alone, %d beside 10,000 docs of A", aloneBuffers, besideBuffers)
	if besideBuffers > aloneBuffers+20 { // the descent of an index, not the table (RT89 Q1)
		t.Errorf("B's list reads %d buffers of docs beside 10,000 docs of A, %d alone: it reads the table", besideBuffers, aloneBuffers)
	}
}
