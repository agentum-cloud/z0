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
	} {
		var got string
		if err := pool.QueryRow(context.Background(), "SELECT coalesce(("+expr+")::text, 'null')").Scan(&got); err != nil || got != want {
			t.Errorf("%s is %s (%v), want %s", expr, got, err, want)
		}
	}
}
