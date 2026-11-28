// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

var keyPassword = regexp.MustCompile(`(?i)(password\s*=\s*)('(?:[^'\\]|\\.)*'|[^\s&]+)`)

// NoPostgres ends a test for which no PostgreSQL answered at dsn: it skips the test, and fails it when Z0_REQUIRE_PG is
// set (bin/check sets it), so a gate cannot go green without the tests that need the database.
func NoPostgres(t testing.TB, dsn string, err error) {
	t.Helper()
	where := dsn
	if u, perr := url.Parse(dsn); perr == nil && strings.Contains(dsn, "://") {
		where = u.Redacted() // the password of the userinfo stays out of a log
	}
	where = keyPassword.ReplaceAllString(where, "${1}xxxxx") // key=value, and ?password= of a URL
	if os.Getenv("Z0_REQUIRE_PG") != "" {
		t.Fatalf("no PostgreSQL at %s and Z0_REQUIRE_PG is set: %v\nstart PostgreSQL 18 at 127.0.0.1:5464 (user and password z0) or set Z0_TEST_PG", where, err)
	}
	t.Skipf("no PostgreSQL at %s: %v", where, err)
}

// NoPooler is NoPostgres for the PgBouncer at addr (the tests that run behind a pooler in transaction mode).
func NoPooler(t testing.TB, addr string, err error) {
	t.Helper()
	if os.Getenv("Z0_REQUIRE_PG") != "" {
		t.Fatalf("no PgBouncer at %s and Z0_REQUIRE_PG is set: %v\nstart it with `docker compose up -d` (compose.yaml) or set Z0_TEST_PGBOUNCER", addr, err)
	}
	t.Skipf("no PgBouncer at %s: %v", addr, err)
}
