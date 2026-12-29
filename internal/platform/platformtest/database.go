// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package platformtest

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Protected selects the same database mode for the module tests as for core.
func Protected() bool { return testdb.Protected() }

// Split runs the marked platform sections of the module fixtures as installer.
// Their unqualified table names refer to public in the empty test database.
func Split(t testing.TB, ddl string, tune func(*pgxpool.Config)) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	var platform, business strings.Builder
	platform.WriteString("SET LOCAL search_path=public,pg_temp;\n")
	for {
		head, rest, ok := strings.Cut(ddl, "-- z0:platform\n")
		business.WriteString(head)
		if !ok {
			break
		}
		var section string
		section, ddl, ok = strings.Cut(rest, "-- z0:business\n")
		if !ok {
			t.Fatal("unterminated platform fixture")
		}
		platform.WriteString(section)
	}
	platform.WriteString("SET LOCAL search_path=pg_catalog;")
	return testdb.Split(t, platform.String(), business.String(), tune)
}

// Pools reuses both runtime pools of a fixture across starts.
func Pools(b *pgxpool.Pool) z0.Option {
	if c := testdb.Control(b); c != nil {
		return z0.WithPools(b, c)
	}
	return z0.WithPool(b)
}
func FixtureDB(t testing.TB, b *pgxpool.Pool) *pgxpool.Pool { return testdb.Fixture(t, b) }
func Migrator(t testing.TB, b *pgxpool.Pool) *pgxpool.Pool  { return testdb.Migrator(t, b) }

// Reconnect carries the fixture across a change of business connection settings.
func Reconnect(t testing.TB, b, next *pgxpool.Pool) {
	testdb.Reconnect(t, b, next)
}
