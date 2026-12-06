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
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestIdentitySigningKeysHaveNoDrift: the migrations of the example, which hold the module's hand constraint signing_keys_one_live and the
// grants' index, reach what SigningKey (a deferred exclusion over alg and status) and OAuthGrant (one live grant for a person, a client and
// a resource) declare: `migrate check` finds nothing to add or drop. Needs PostgreSQL like provider_policy_test.go.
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
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("migrate check: %v\n%s", err, out) // the signing keys and the grants are declared: nothing is left to say
	}
}
