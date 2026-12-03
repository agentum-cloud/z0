package outbox_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/outbox"
)

// TestMain lets the test binary print the DDL of the app: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("OUTBOX_DDL") != "" {
		schemas, err := outbox.Schemas()
		if err != nil {
			panic(err)
		}
		var fx outbox.Effects                                                                                                                        // the table of the outbox exists only for an app that has a handler
		z0.Run(schemas, append(outbox.Options(), z0.WithHandler(z0.Handler{Name: "task_handler", Func: fx.Handle, Resources: []string{"task"}}))...) // exits
	}
	os.Exit(m.Run())
}

var errNoPostgres = errors.New("no PostgreSQL")

// create makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the app and the SQL of the policy module, and
// points DATABASE_URL at it. drop removes it.
func create() (drop func(), err error) {
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("%w at %s: %v", errNoPostgres, dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return nil, err
	}
	drop = func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return drop, err
	}
	u.Path = "/" + name
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "OUTBOX_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		return drop, fmt.Errorf("ddl: %w", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return drop, err
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		return drop, fmt.Errorf("apply the ddl: %w", err)
	}
	files, _ := fs.Glob(policy.Migrations(), "*.sql")
	for _, f := range files {
		sql, _ := fs.ReadFile(policy.Migrations(), f)
		if _, err := c.Exec(ctx, string(sql)); err != nil {
			return drop, fmt.Errorf("%s: %w", f, err)
		}
	}
	_ = os.Setenv("Z0_STORE", "")
	_ = os.Setenv("Z0_SCHEMA_CHECK", "warn") // the two indexes of the module's SQL are not declarations of z0
	_ = os.Setenv("DATABASE_URL", u.String())
	return drop, nil
}

// database is create for a test: dropped with it, skipped when no PostgreSQL answers.
func database(t *testing.T) {
	t.Helper()
	drop, err := create()
	if errors.Is(err, errNoPostgres) {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
}
