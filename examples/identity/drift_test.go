// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestIdentitySigningKeysHaveNoDrift: the migrations of the example, which hold the module's hand constraint signing_keys_one_live, reach
// what SigningKey declares (a deferred exclusion over alg and status): `migrate check` names no change of signing_keys. Needs PostgreSQL
// like provider_policy_test.go.
func TestIdentitySigningKeysHaveNoDrift(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL at %s: %v", dsn, err)
		}
		t.Skipf("no PostgreSQL at %s: %v", dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "z0_idrift_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(ctx)
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	cmd := exec.Command("go", "run", ".", "migrate", "check", "-dir", "z0/migrations")
	cmd.Env = append(os.Environ(), "Z0_DEV_DATABASE_URL="+u.String())
	out, _ := cmd.CombinedOutput() // it exits 1 while another table of the module (the grants) is still said to differ
	if !strings.Contains(string(out), "the migrations do not reach the declarations") && len(out) > 0 && !strings.Contains(string(out), "oauth_grants") {
		t.Fatalf("migrate check said something else:\n%s", out)
	}
	if strings.Contains(string(out), "signing_keys") {
		t.Errorf("migrate check names signing_keys:\n%s", out)
	}
}
