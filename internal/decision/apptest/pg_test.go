// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/testdb"
)

// emptyPG is a new database with the tables of the file ddl, and the pool of the apps of the test (z0.WithPool; no ambient DATABASE_URL).
func emptyPG(t *testing.T, ddl string) (*pgx.Conn, *pgxpool.Pool) {
	t.Helper()
	u := testdb.Scratch(t, "")
	ctx := context.Background()
	d, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(ctx) })
	schema, err := os.ReadFile(ddl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = testdb.MaxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the apps close, which leave the pool open
	return d, pool
}
