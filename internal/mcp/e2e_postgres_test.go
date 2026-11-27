// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/storetest"
)

// defaultDSN is a PostgreSQL 18 on the local machine (user and password z0, port 5464); Z0_TEST_PG overrides it.
const defaultDSN = "postgres://z0:z0@127.0.0.1:5464/postgres"

// newPostgres makes a database of its own for one test, applies the DDL that the application prints
// with its command ddl (the test plays the team's tool), drops the database afterwards and returns its
// URL. The test is skipped when no PostgreSQL answers.
func newPostgres(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = defaultDSN
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		storetest.NoPostgres(t, dsn, err)
	}
	buildApp(t)
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_e2e_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name

	ddl, err := exec.Command(appBinary, "ddl").Output()
	if err != nil {
		t.Fatalf("app ddl: %v", err)
	}
	db, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.Background()) }()
	if _, err := db.Exec(ctx, string(ddl)); err != nil {
		t.Fatal(err)
	}
	return u.String()
}
