// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"os"
	"testing"
)

// NoPostgres ends a test for which no PostgreSQL answered at dsn: it skips the test, and fails it when Z0_REQUIRE_PG is
// set (bin/check sets it), so a gate cannot go green without the tests that need the database.
func NoPostgres(t testing.TB, dsn string, err error) {
	t.Helper()
	if os.Getenv("Z0_REQUIRE_PG") != "" {
		t.Fatalf("no PostgreSQL at %s and Z0_REQUIRE_PG is set: %v", dsn, err)
	}
	t.Skipf("no PostgreSQL at %s: %v", dsn, err)
}
