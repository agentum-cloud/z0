// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"net/url"
	"os"
	"testing"
)

// NoPostgres ends a test for which no PostgreSQL answered at dsn: it skips the test, and fails it when Z0_REQUIRE_PG is
// set (bin/check sets it), so a gate cannot go green without the tests that need the database.
func NoPostgres(t testing.TB, dsn string, err error) {
	t.Helper()
	where := dsn
	if u, perr := url.Parse(dsn); perr == nil {
		where = u.Redacted() // the password stays out of a log
	}
	if os.Getenv("Z0_REQUIRE_PG") != "" {
		t.Fatalf("no PostgreSQL at %s and Z0_REQUIRE_PG is set: %v\nstart PostgreSQL 18 at 127.0.0.1:5464 (user and password z0) or set Z0_TEST_PG", where, err)
	}
	t.Skipf("no PostgreSQL at %s: %v", where, err)
}
