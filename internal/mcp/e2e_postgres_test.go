// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"os/exec"
	"testing"

	"github.com/agentum-cloud/z0/internal/testdb"
)

// newPostgres makes a database of its own for one test (testdb.FromDDL) with the DDL that the application prints
// with its command ddl (the test plays the team's tool) and returns its URL.
func newPostgres(t *testing.T) string {
	t.Helper()
	buildApp(t)
	ddl, err := exec.Command(appBinary, "ddl").Output()
	if err != nil {
		t.Fatalf("app ddl: %v", err)
	}
	return testdb.FromDDL(t, string(ddl))
}
