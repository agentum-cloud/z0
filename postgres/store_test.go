package postgres_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/postgres"
	"github.com/agentum-cloud/z0/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultDSN is a PostgreSQL 18 on the local machine (user and password z0, port 5464); Z0_TEST_PG overrides it.
const defaultDSN = "postgres://z0:z0@127.0.0.1:5464/postgres"

// newDB makes a database of its own for one test and drops it afterwards.
// The tests are skipped when no PostgreSQL answers.
func newDB(t *testing.T, rs []z0.Resource) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = defaultDSN
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err == nil {
		err = admin.Ping(ctx)
	}
	if err != nil {
		t.Skipf("no PostgreSQL at %s: %v", dsn, err)
	}
	t.Cleanup(admin.Close)

	var b [6]byte
	rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(context.Background(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)") })

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	ddl, err := z0.SQL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), ddl); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T, rs []z0.Resource) z0.Store {
		s, err := postgres.New(newDB(t, rs), rs)
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// TestWritesRunAtSerializable pins the project rule: every write transaction is SERIALIZABLE.
func TestWritesRunAtSerializable(t *testing.T) {
	s, err := postgres.New(newDB(t, storetest.Resources), storetest.Resources)
	if err != nil {
		t.Fatal(err)
	}
	var level string
	err = s.RunForTest(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), "SHOW transaction_isolation").Scan(&level)
	})
	if err != nil || level != "serializable" {
		t.Fatalf("a write transaction runs at %q (%v), want serializable", level, err)
	}
}

func TestNewNeedsTheTables(t *testing.T) {
	pool := newDB(t, nil) // a database without the tables
	if _, err := postgres.New(pool, storetest.Resources); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("New on a database without tables: %v", err)
	}
}
