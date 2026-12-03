package relations_test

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
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/relations"
	"github.com/agentum-cloud/z0/lifecycle"
)

// all are the resources of the example.
func all() []z0.Interface {
	return []z0.Interface{relations.Customer{}, relations.Order{}, relations.Tag{}, relations.OrderTag{}, relations.Client{}, relations.Job{}}
}

// people are the persons the lock-out test of the seed counts: the two admins of the policy.
func people(context.Context) ([]lifecycle.Present, error) {
	return []lifecycle.Present{{Actor: "ann", Kind: z0.KindPerson}, {Actor: "bob", Kind: z0.KindPerson}}, nil
}

// TestMain lets the test binary print the DDL of the example: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("RELATIONS_DDL") != "" {
		schemas, err := policy.Schemas(all())
		if err != nil {
			panic(err)
		}
		z0.Run(schemas, policy.Options(policy.WithPopulation(people))...) // prints the DDL for the argument "ddl" and exits
	}
	os.Exit(m.Run())
}

// postgres makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the example and the SQL of the policy module, drops
// it with the test, and returns the option that gives the app its pool; the test is skipped when none answers.
func postgres(t *testing.T) z0.Option {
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
	cmd.Env = append(os.Environ(), "RELATIONS_DDL=1")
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
	t.Setenv("Z0_SCHEMA_CHECK", "warn") // the two indexes of the module's SQL are not declarations of z0
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the app is closed
	return z0.WithPool(pool)
}
