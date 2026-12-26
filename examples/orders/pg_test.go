package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestMain lets the test binary print the DDL of the app: the database of a test is made from it, as a team makes theirs. "web" is the app of
// webui_test.go, which has the resource claim and the two of the theme too; "psql" is the psql of readme_test.go. Any other value is the app itself.
func TestMain(m *testing.M) {
	switch os.Getenv("ORDERS_DDL") {
	case "":
		os.Exit(pgtest.Run(m))
	case "web":
		z0.Run(webSchemas) // exits
	case "psql":
		if err := psql(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	default:
		main() // exits
	}
}

// database makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the app, returns the pool of the app
// of the test (z0.WithPool), and drops it with the test; the test fails when none answers.
func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, drop, err := newDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop) // after the app closes, which leaves the pool open
	return pool
}

// newDatabase is database for a caller with no *testing.T (an Example): drop closes the pool and drops the database.
func newDatabase() (pool *pgxpool.Pool, drop func(), err error) {
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("no PostgreSQL: %w", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		_ = admin.Close(ctx)
		return nil, nil, err
	}
	drop = func() {
		if pool != nil {
			pool.Close()
		}
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	}
	fail := func(f string, a ...any) (*pgxpool.Pool, func(), error) { drop(); return nil, nil, fmt.Errorf(f, a...) }
	u, err := url.Parse(dsn)
	if err != nil {
		return fail("%w", err)
	}
	u.Path = "/" + name
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "ORDERS_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		return fail("ddl: %w", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return fail("%w", err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		return fail("apply the ddl: %w", err)
	}
	if pool, err = pgxpool.New(ctx, u.String()); err != nil {
		return fail("%w", err)
	}
	return pool, drop, nil
}
