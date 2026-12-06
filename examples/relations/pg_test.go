package relations_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/relations"
)

// all are the resources of the example.
func all() []z0.Interface {
	return []z0.Interface{relations.Customer{}, relations.Order{}, relations.Tag{}, relations.OrderTag{}, relations.Client{}, relations.Job{}}
}

// engine is the example with its policy: the tables of policy/seed.json, and ann and bob who manage the decisions.
func engine() ([]z0.Interface, []z0.Option, error) {
	seed, err := os.ReadFile("policy/seed.json")
	if err != nil {
		return nil, nil, err
	}
	return all(), []z0.Option{z0.WithDecisionTables([]string{"ann", "bob"}), z0.WithSeed(seed)}, nil
}

// TestMain lets the test binary print the DDL of the example: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("RELATIONS_DDL") != "" {
		schemas, opts, err := engine()
		if err != nil {
			panic(err)
		}
		z0.Run(schemas, opts...) // prints the DDL for the argument "ddl" and exits
	}
	os.Exit(m.Run())
}

// postgres makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the example, drops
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
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the app is closed
	return z0.WithPool(pool)
}
