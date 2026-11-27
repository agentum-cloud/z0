package postgres_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/postgres"
	"github.com/agentum-cloud/z0/storetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultDSN is the PostgreSQL of tools/gate-pg.compose.yaml; Z0_TEST_PG overrides it.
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
