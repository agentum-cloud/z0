// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/contrib/identity"
)

func runCmd(args []string, stdin string, env map[string]string) (code int, out, errs string) {
	var o, e bytes.Buffer
	code = run(context.Background(), args, strings.NewReader(stdin), &o, &e, func(k string) string { return env[k] })
	return code, o.String(), e.String()
}

func TestAPasswordIsNeverAnArgumentAndNothingSecretIsPrinted(t *testing.T) {
	for name, args := range map[string][]string{
		"password flag":    {"user", "add", "--email", "a@example.com", "--password", "hunter2hunter2"},
		"no stdin flag":    {"user", "add", "--email", "a@example.com"},
		"no email":         {"user", "add", "--password-stdin"},
		"unknown command":  {"user", "remove"},
		"too few words":    {"user"},
		"key without kek":  {"key", "rotate"},
		"key bad alg flag": {"key", "rotate", "--alg"},
	} {
		code, out, errs := runCmd(args, "hunter2hunter2\n", map[string]string{"DATABASE_URL": "postgres://127.0.0.1:1/none"})
		if code == 0 || strings.Contains(out+errs, "hunter2hunter2") {
			t.Errorf("%s: exit %d, output %q %q", name, code, out, errs)
		}
	}
	if code, _, errs := runCmd([]string{"user", "add", "--email", "a@example.com", "--password-stdin"}, "x\n", nil); code != 1 || !strings.Contains(errs, "DATABASE_URL") {
		t.Errorf("no database: %d %q", code, errs)
	}
}

// TestTheCommandsRunOnADatabase makes a database of its own (skipped when none answers), runs user add and the two key commands on it.
func TestTheCommandsRunOnADatabase(t *testing.T) {
	ctx := context.Background()
	base := os.Getenv("Z0_TEST_PG")
	if base == "" {
		base = "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	}
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Skipf("no PostgreSQL: %v", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	name := fmt.Sprintf("z0_identity_cmd_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)") }()
	cfg, _ := pgx.ParseConfig(base)
	cfg.Database = name
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	schema, err := os.ReadFile("../../testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(identity.Migrations(), "*.sql")
	for _, f := range files { // sorted by name: the order of the files
		sql, _ := fs.ReadFile(identity.Migrations(), f)
		if _, err := db.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	url := strings.Replace(base, "/postgres?", "/"+name+"?", 1)
	env := map[string]string{"DATABASE_URL": url, "Z0_IDENTITY_KEK": strings.Repeat("ab", 32), "Z0_IDENTITY_ISSUER": "https://id.example.com"}
	step := func(args []string, stdin string, want int) string {
		t.Helper()
		code, out, errs := runCmd(args, stdin, env)
		if code != want || strings.Contains(out+errs, "hunter2hunter2") {
			t.Fatalf("%v: exit %d, %q %q", args, code, out, errs)
		}
		return out
	}
	if out := step([]string{"user", "add", "--email", "first@example.com", "--password-stdin"}, "hunter2hunter2\n", 0); !strings.HasPrefix(out, "created user ") {
		t.Errorf("%q", out)
	}
	step([]string{"user", "add", "--email", "first@example.com", "--password-stdin"}, "hunter2hunter2\n", 1) // taken
	out := step([]string{"client", "add", "--name", "Console", "--redirect", "https://app.example.com/cb", "--scope", "notes:read notes:write", "--ceiling", "person", "--auth", "client_secret_basic", "--trusted", "--no-pkce"}, "", 0)
	f := strings.Fields(out)
	if len(f) < 5 || f[0] != "created" || f[2] == "" || f[3] != "secret" || len(f[4]) < 32 {
		t.Fatalf("client add printed %q", out)
	}
	var trusted, pkce bool
	var by string
	if err := db.QueryRow(ctx, `SELECT trusted, pkce_required, trusted_set_by_kind FROM oauth_clients WHERE client_id = $1`, f[2]).Scan(&trusted, &pkce, &by); err != nil || !trusted || pkce || by != "operator" {
		t.Errorf("the client row: %v %v %v %v", trusted, pkce, by, err)
	}
	step([]string{"client", "set", "--id", f[2], "--trusted=false", "--ceiling", "agent"}, "", 0)
	if err := db.QueryRow(ctx, `SELECT trusted, pkce_required, kind_ceiling FROM oauth_clients WHERE client_id = $1`, f[2]).Scan(&trusted, &pkce, &by); err != nil || trusted || pkce || by != "agent" {
		t.Errorf("after set: %v %v %v %v", trusted, pkce, by, err)
	}
	step([]string{"client", "set", "--id", "unknown", "--trusted"}, "", 1)
	step([]string{"client", "add", "--name", "x", "--scope", "a", "--redirect", "http://evil.example.com/cb"}, "", 1)
	step([]string{"key", "add-next"}, "", 1) // the application has not started: the command makes no first key
	var n0 int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM signing_keys`).Scan(&n0); err != nil || n0 != 0 {
		t.Fatalf("the command made %d keys, %v", n0, err)
	}
	pool, err := pgxpool.New(ctx, url) // the application's start makes the first key
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	kek, _ := hex.DecodeString(env["Z0_IDENTITY_KEK"])
	app, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: "https://id.example.com", Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(kek))
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	step([]string{"key", "add-next"}, "", 0)
	good := env["Z0_IDENTITY_KEK"]
	env["Z0_IDENTITY_KEK"] = strings.Repeat("cd", 32) // a mistyped key encryption key: refused, and no row is written
	step([]string{"key", "add-next"}, "", 1)
	env["Z0_IDENTITY_KEK"] = good
	step([]string{"key", "add-next", "--alg", "ES256"}, "", 1) // no ES256 key: the command makes none
	step([]string{"key", "add-next"}, "", 1)                   // one next key at a time
	step([]string{"key", "rotate"}, "", 1)                     // published for ten minutes first
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM signing_keys WHERE status IN ('active', 'next')`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d live keys, %v", n, err)
	}
}
