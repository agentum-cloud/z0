// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// pgURL makes a database of its own and returns the address of it (the test is skipped when no PostgreSQL answers).
func pgURL(t *testing.T, prefix string) string {
	t.Helper()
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
	name := prefix + hex.EncodeToString(b[:])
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
	return u.String()
}

// startsOn applies the files of dir, in order, to a database of its own and starts the module on it with an Issuer: the probe of New
// finds the key constraint, and the signing key is made.
func startsOn(t *testing.T, files []string) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgURL(t, "z0_idfresh_"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
	if n := keyConstraints(t, pool); n != 1 {
		t.Errorf("%d equal constraints on signing_keys, want 1", n)
	}
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: "http://localhost:8080", Issuer: "http://localhost:8080"}, identity.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.Close()
}

func keyConstraints(t *testing.T, pool *pgxpool.Pool) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_constraint WHERE conrelid = 'public.signing_keys'::regclass AND contype = 'x'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// runZ0 runs this example's own command (migrate diff, hash) with a scratch database for the replay.
func runZ0(t *testing.T, dev string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"run", "."}, args...)...)
	cmd.Env = append(os.Environ(), "Z0_DEV_DATABASE_URL="+dev)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestAFreshAppKeepsOneKeyConstraintAndStarts: an app that runs `migrate diff` today gets the declared constraint signing_keys_alg_status_key in
// its own first file; the module's files then follow it. They leave ONE equal constraint (not the declared and the hand one), the next
// `migrate diff` plans nothing (it used to plan the drop of the hand one, and New then refused to start), and New starts. A database made
// by the example's older directory, which holds only the hand constraint signing_keys_one_live, starts too.
func TestAFreshAppKeepsOneKeyConstraintAndStarts(t *testing.T) {
	dev := pgURL(t, "z0_idfresh_dev_")
	dir := filepath.Join(t.TempDir(), "migrations")
	if got := runZ0(t, dev, "migrate", "diff", "-dir", dir, "init"); !strings.HasSuffix(got, "_init.sql") {
		t.Fatalf("the first diff: %q", got)
	}
	first, _ := filepath.Glob(filepath.Join(dir, "*_init.sql"))
	if b, _ := os.ReadFile(first[0]); !strings.Contains(string(b), "signing_keys_alg_status_key") {
		t.Fatalf("the first file declares no key constraint:\n%s", b)
	}
	mine, _ := filepath.Glob("../../contrib/identity/migrations/*.sql")
	sort.Strings(mine)
	for i, f := range mine { // the module's files come after the first one, in their order
		b, _ := os.ReadFile(f)
		name := fmt.Sprintf("30000101%06d_%s", i, strings.SplitN(filepath.Base(f), "_", 2)[1])
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runZ0(t, dev, "migrate", "hash", "-dir", dir)
	if got := runZ0(t, dev, "migrate", "diff", "-dir", dir, "second"); got != "no changes" {
		b, _ := os.ReadFile(got)
		t.Errorf("the second diff plans a change: %s\n%s", got, b)
	}
	all, _ := filepath.Glob(filepath.Join(dir, "*.sql"))
	sort.Strings(all)
	t.Run("fresh", func(t *testing.T) { startsOn(t, all) })
	old, _ := filepath.Glob("z0/migrations/*.sql")
	sort.Strings(old)
	t.Run("example", func(t *testing.T) { startsOn(t, old) })
}
