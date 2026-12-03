package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/contrib/policy"
)

// TestMain lets the test binary print the DDL of the app: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("SETTINGS_DDL") != "" {
		main() // exits
	}
	os.Exit(m.Run())
}

// database makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the app and the SQL of the policy module, points
// DATABASE_URL at it, and drops it with the test; the test is skipped when none answers.
func database(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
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
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "SETTINGS_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		t.Fatalf("apply the ddl: %v", err)
	}
	files, _ := fs.Glob(policy.Migrations(), "*.sql")
	for _, f := range files {
		sql, _ := fs.ReadFile(policy.Migrations(), f)
		if _, err := c.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	t.Setenv("Z0_STORE", "")
	t.Setenv("Z0_SCHEMA_CHECK", "warn") // the two indexes of the module's SQL are not declarations of z0
	t.Setenv("DATABASE_URL", u.String())
}
