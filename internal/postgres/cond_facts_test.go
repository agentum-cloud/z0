// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"testing"
)

// The facts of PostgreSQL the Cond3 law assumes and does not prove (compile_faithful): what an empty array answers and that IS NULL is
// never NULL; a NULL in a list makes a miss NULL.
func TestCond3AssumedPostgresFacts(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	for expr, want := range map[string]string{
		`NULL::int = ANY('{}'::int[])`:  "false",
		`NULL::int <> ALL('{}'::int[])`: "true",
		`NULL::int = ANY('{1}'::int[])`: "null",
		`NULL::int IS NULL`:             "true",
		`(NULL::int = 1) IS NULL`:       "true",
		`(NULL::boolean) IS FALSE`:      "false",
		`1 IN (2, NULL)`:                "null",
		`1 NOT IN (2, NULL)`:            "null",
		`1 NOT IN (1, NULL)`:            "false",
		// the SQL of an expression: count(f) counts the values, an aggregate of nothing is NULL, a CASE not TRUE is NULL, div
		// truncates toward zero, the two percentile_disc are the two middles
		`(SELECT count(x) FROM (VALUES (1), (NULL::int)) v(x))`:                                              "1",
		`(SELECT sum(x) FROM (VALUES (1)) v(x) WHERE false)`:                                                 "null",
		`(SELECT count(*) FROM (VALUES (1)) v(x) WHERE false)`:                                               "0",
		`CASE WHEN NULL::boolean THEN 1 END`:                                                                 "null",
		`trim_scale(div(-1::numeric * 1e12, 3) * 1e-12)`:                                                     "-0.333333333333",
		`div(NULL::numeric * 1e12, NULLIF(0::numeric, 0))`:                                                   "null",
		`(SELECT percentile_disc(0.5) WITHIN GROUP (ORDER BY x) FROM (VALUES (4), (1), (3), (2)) v(x))`:      "2",
		`(SELECT percentile_disc(0.5) WITHIN GROUP (ORDER BY x DESC) FROM (VALUES (4), (1), (3), (2)) v(x))`: "3",
	} {
		var got string
		if err := pool.QueryRow(context.Background(), "SELECT coalesce(("+expr+")::text, 'null')").Scan(&got); err != nil || got != want {
			t.Errorf("%s is %s (%v), want %s", expr, got, err, want)
		}
	}
}
