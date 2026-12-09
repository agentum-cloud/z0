// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"context"
	"os/exec"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/testdb"
)

// newPostgres makes a database of its own for one test (testdb.Scratch), applies the DDL that the application prints
// with its command ddl (the test plays the team's tool) and returns its URL.
func newPostgres(t *testing.T) string {
	t.Helper()
	buildApp(t)
	u := testdb.Scratch(t, "")
	ddl, err := exec.Command(appBinary, "ddl").Output()
	if err != nil {
		t.Fatalf("app ddl: %v", err)
	}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.Background()) }()
	if _, err := db.Exec(ctx, string(ddl)); err != nil {
		t.Fatal(err)
	}
	return u
}
