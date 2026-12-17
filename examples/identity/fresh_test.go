// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// pgURL makes a database of its own and returns the address of it (the test fails when no PostgreSQL answers).
func pgURL(t *testing.T, prefix string) string {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("no PostgreSQL at %s: %v", dsn, err)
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

// startOn applies files, in order, to a database of its own and starts the example's app on it (the module, its plugin, the mail plugin, the
// seed); edit runs between the two. It returns the error of the start.
func startOn(t *testing.T, files []string, edit string) error {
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
	if edit != "" {
		if _, err := pool.Exec(ctx, edit); err != nil {
			t.Fatal(err)
		}
	}
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: "http://localhost:8080", SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	_, mailPlugin := mail.New(sender)
	app, err := z0.New(resources(), m.Plugin(), mailPlugin, z0.WithSeed(seed), z0.WithPool(pool), z0.WithAuth("http://localhost:8080", m.Verify, m.Issuer()),
		z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
	if err == nil {
		app.Close()
	}
	return err
}

// runZ0 runs this example's own command (migrate diff) with a scratch database for the replay.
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

// TestAFreshAppIsOneDiffAndStarts (Plugin.SQL, ruling 3 of 18.8-P1b): one `migrate diff` writes every table, the module's Private ones included,
// and the module's SQL file after them, under its mark; the next diff plans nothing; the files start the app, and a database whose trigger of the
// module was dropped, or whose function was edited, refuses the start naming it.
func TestAFreshAppIsOneDiffAndStarts(t *testing.T) {
	t.Parallel()
	dev := pgURL(t, "z0_idfresh_dev_")
	dir := filepath.Join(t.TempDir(), "migrations")
	if got := runZ0(t, dev, "migrate", "diff", "-dir", dir, "init"); !strings.HasSuffix(got, "_init.sql") {
		t.Fatalf("the first diff: %q", got)
	}
	first, _ := filepath.Glob(filepath.Join(dir, "*_init.sql"))
	b, _ := os.ReadFile(first[0])
	for _, want := range []string{`CREATE TABLE "token"`, `CREATE TABLE "mfa"`, "-- Z0:sql identity ", "CREATE OR REPLACE FUNCTION identity.can_act"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the first file lacks %q", want)
		}
	}
	if got := runZ0(t, dev, "migrate", "diff", "-dir", dir, "second"); got != "no changes" {
		b, _ := os.ReadFile(got)
		t.Errorf("the second diff plans a change: %s\n%s", got, b)
	}
	all, _ := filepath.Glob(filepath.Join(dir, "*.sql"))
	sort.Strings(all)
	if err := startOn(t, all, ""); err != nil {
		t.Fatalf("the fresh files do not start the app: %v", err)
	}
	for edit, name := range map[string]string{
		`DROP TRIGGER users_marks ON users`: "users_marks",
		`CREATE OR REPLACE FUNCTION identity.can_act(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$ SELECT true $$`: "identity.can_act",
	} {
		if err := startOn(t, all, edit); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("a database after %q: the start says %v, want a refusal naming %s", edit, err, name)
		}
	}
}
