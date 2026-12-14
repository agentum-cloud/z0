// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// poolOption is z0.WithPool over a database of its own with the tables of the apps of these tests (testdata/schema.sql: `ddl` of an app
// of Note and Verdict). With no PostgreSQL it fails.
func poolOption(t *testing.T) z0.Option {
	t.Helper()
	schema, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), testdb.FromDDL(t, string(schema)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return z0.WithPool(pool)
}
