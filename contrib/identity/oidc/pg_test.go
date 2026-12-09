// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// poolOption is z0.WithPool over a database of its own with the tables of the apps of these tests (testdata/schema.sql: `ddl` of an app
// of Note and Verdict). With no PostgreSQL it fails.
func poolOption(t *testing.T) z0.Option {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("no PostgreSQL: %v", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "z0_oidc_" + hex.EncodeToString(b[:])
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) }) // runs after the pool is closed
	cfg, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	schema, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	return z0.WithPool(pool)
}
