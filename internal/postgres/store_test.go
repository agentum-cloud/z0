// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultDSN is a PostgreSQL 18 on the local machine (user and password z0, port 5464); Z0_TEST_PG overrides it.
const defaultDSN = "postgres://z0:z0@127.0.0.1:5464/postgres"

func testDSN() string {
	if dsn := os.Getenv("Z0_TEST_PG"); dsn != "" {
		return dsn
	}
	return defaultDSN
}

// newDB makes a database of its own for one test and drops it afterwards.
// The tests are skipped when no PostgreSQL answers.
func newDB(t *testing.T, rs []model.Resource) *pgxpool.Pool {
	t.Helper()
	dsn := testDSN()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err == nil {
		err = admin.Ping(ctx)
	}
	if err != nil {
		storetest.NoPostgres(t, dsn, err)
	}
	t.Cleanup(admin.Close)

	var b [6]byte
	rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(context.Background(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)") })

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

	ddl, err := migrate.DDL(rs, model.OutboxTable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), ddl); err != nil {
		t.Fatal(err)
	}
	return pool
}

func newStore(t *testing.T, rs []model.Resource) model.Store {
	s, err := postgres.New(context.Background(), newDB(t, rs), rs, model.OutboxTable)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStore(t *testing.T)          { storetest.Run(t, newStore) }
func TestStoreOutbox(t *testing.T)    { storetest.RunOutbox(t, newStore) }
func TestStoreRunner(t *testing.T)    { storetest.RunRunner(t, newStore) }
func TestStoreAPI(t *testing.T)       { storetest.RunAPI(t, newStore) }
func TestStorePolicyAPI(t *testing.T) { storetest.RunPolicyAPI(t, newStore) }

// TestWritesRunAtSerializable pins the project rule: every write transaction is SERIALIZABLE.
func TestWritesRunAtSerializable(t *testing.T) {
	s, err := postgres.New(context.Background(), newDB(t, storetest.Resources()), storetest.Resources())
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
	if _, err := postgres.New(context.Background(), pool, storetest.Resources()); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("New on a database without tables: %v", err)
	}
}

// TestRetryRules pins what Do does with the errors PostgreSQL gives: a failed
// serialization is run again up to ten times and then reported as contention, a
// unique violation is run again once.
func TestRetryRules(t *testing.T) {
	s, err := postgres.New(context.Background(), newDB(t, storetest.Resources()), storetest.Resources())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	failWith := func(code string, succeedOn int) (runs int, err error) {
		err = s.RunForTest(ctx, func(tx pgx.Tx) error {
			runs++
			if runs == succeedOn {
				return nil
			}
			return &pgconn.PgError{Code: code}
		})
		return
	}
	for _, c := range []struct {
		code      string
		succeedOn int
		wantRuns  int
		wantErr   bool
	}{
		{"40001", 3, 3, false}, // fails twice, then goes through
		{"40P01", 2, 2, false}, // a deadlock is run again too
		{"23505", 2, 2, false}, // a unique violation once
		{"23P01", 2, 2, false},
		{"40001", 0, 10, true}, // never serializes: ten runs, then contention
		{"23505", 0, 2, true},  // a second violation is the answer
		{"22021", 2, 1, true},  // any other error is final
	} {
		runs, err := failWith(c.code, c.succeedOn)
		if runs != c.wantRuns || (err != nil) != c.wantErr {
			t.Errorf("%s succeeding on run %d: %d runs, err %v; want %d runs, error %v", c.code, c.succeedOn, runs, err, c.wantRuns, c.wantErr)
		}
		if c.code == "40001" && c.wantErr && !errors.Is(err, model.ErrContention) {
			t.Errorf("the end of a serialization failure should be ErrContention, got %v", err)
		}
	}
}

// The columns the Store writes are the columns of the Realm that migrate.DDL
// plans: both come from model.Resource.Columns, and this shows it.
func TestTheStoreWritesTheColumnsOfTheRealm(t *testing.T) {
	rs := []model.Resource{{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 100, Unique: true},
		{Name: "total", Type: model.Int, Optional: true, Filter: true},
	}}}
	s, err := postgres.New(context.Background(), newDB(t, rs), rs, model.OutboxTable)
	if err != nil {
		t.Fatal(err)
	}
	realm, err := migrate.Realm(rs)
	if err != nil {
		t.Fatal(err)
	}
	tbl, _ := realm.Schemas[0].Table("orders")
	var cols []string
	for _, c := range tbl.Columns {
		cols = append(cols, `"`+c.Name+`"`)
	}
	if got, want := s.InsertForTest("order"), `INSERT INTO "orders" (`+strings.Join(cols, ", ")+`) VALUES (`; !strings.HasPrefix(got, want) {
		t.Errorf("the INSERT of the Store is\n%s\nthe Realm has\n%s", got, want)
	}
}
