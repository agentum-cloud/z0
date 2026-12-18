// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newDB is testdb.NewDB for a slice of Resources.
func newDB(t testing.TB, rs []model.Resource) *pgxpool.Pool { return testdb.NewDB(t, rs...) }

func newStore(t *testing.T, rs []model.Resource) model.Store {
	return newStoreOver(t, newDB(t, rs), rs...)
}

// newStoreOver is the Store over a database that newDB made (the Resources of the suite when none are given).
func newStoreOver(t *testing.T, db *pgxpool.Pool, rs ...model.Resource) model.Store {
	if len(rs) == 0 {
		rs = Resources()
	}
	s, err := postgres.New(context.Background(), db, rs, model.OutboxTable, model.OutboxInstancesTable)
	if err != nil {
		t.Fatal(err)
	}
	s.Keys = sealKeys
	return s
}

// sealKeys are the key encryption keys of a Store of the tests that writes a Secret.
var sealKeys, _ = model.NewKeys([]byte("0123456789abcdef0123456789abcdef"))

func TestStore(t *testing.T) {
	t.Parallel()
	Run(t, newStore)
}
func TestStoreOutbox(t *testing.T) {
	t.Parallel()
	RunOutbox(t, newStore)
}
func TestStoreFiles(t *testing.T) {
	t.Parallel()
	RunFiles(t, newStore)
}
func TestStoreFileClaim(t *testing.T) {
	t.Parallel()
	RunFileClaim(t, newStore)
}
func TestStoreFileServe(t *testing.T) {
	t.Parallel()
	RunFileServe(t, newStore)
}
func TestStoreFileSweep(t *testing.T) {
	t.Parallel()
	RunFileSweep(t, newStore)
}

// claim_exclusive costs a runner no waiting: while one runner holds a claim that is not committed yet, another claims a different
// message at once, instead of waiting for the first (FOR UPDATE SKIP LOCKED; plain FOR UPDATE would make it wait, or retry).
func TestAClaimDoesNotWaitForARunnerThatHasNotCommitted(t *testing.T) {
	t.Parallel()
	s := newStore(t, Resources())
	testdb.Runs(t, s, "h")
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for i := range 2 {
			if err := tx.EnqueueAll([]model.Message{model.Message{ID: model.NewID(), Handler: "h", Resource: "order", RecordID: model.NewID(), Op: "create", Version: 1, At: at.Add(time.Duration(i))}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	holding, release, done := make(chan string, 8), make(chan struct{}), make(chan error) // a transaction PostgreSQL cannot serialize runs again: its sends must not block
	go func() {
		done <- s.Do(t.Context(), func(tx model.Tx) error {
			m, ok, err := testdb.Claim(tx, "a", "h", at, time.Minute)
			if err != nil || !ok {
				return fmt.Errorf("first claim: %v %v", ok, err)
			}
			holding <- m.ID
			<-release // the claim stays uncommitted
			return nil
		})
	}()
	first := <-holding
	got := make(chan model.Message, 8)
	go func() {
		_ = s.Do(t.Context(), func(tx model.Tx) error {
			m, ok, err := testdb.Claim(tx, "b", "h", at, time.Minute)
			if err != nil || !ok {
				m = model.Message{}
			}
			got <- m
			return err
		})
	}()
	select {
	case m := <-got:
		if m.ID == "" || m.ID == first {
			t.Errorf("the second runner got %q, the first holds %q", m.ID, first)
		}
	case <-time.After(pgtest.Patience):
		t.Error("the second claim waited for the first runner's uncommitted claim")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestStoreRunner(t *testing.T) {
	t.Parallel()
	RunRunner(t, newStore)
}
func TestStoreAPI(t *testing.T) {
	t.Parallel()
	RunAPI(t, newStore)
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestStorePolicyAPI(t *testing.T) { RunPolicyAPI(t, newStore) }

// The whole API holds when every write runs twice, as after a 40001: a write closure that keeps state across runs breaks only here.
func TestStoreRunsAgain(t *testing.T) {
	t.Parallel()
	RunAPI(t, func(t *testing.T, rs []model.Resource) model.Store { return Rerun(newStore(t, rs)) })
}

func TestCreatedKindVia(t *testing.T) {
	t.Parallel()
	RunCreatedKindVia(t, newStore)
}
func TestMatchReadsInTx(t *testing.T) {
	t.Parallel()
	MatchReadsInTx(t, newStore)
}
func TestMatchReaderIsReadOnly(t *testing.T) {
	t.Parallel()
	MatchReaderIsReadOnly(t, newStore)
}
func TestMatchRerunsOnRetry(t *testing.T) {
	t.Parallel()
	MatchRerunsOnRetry(t, newStore)
}

// TestRunBeginsAtSerializableByDefault pins the default of Run and of Store.Do: with no option the transaction is SERIALIZABLE. A case that chooses
// another level says so in its RunOptions (ReadOnly, ReadCommitted) and has its own test (TestRunLevelsAreTheOptions).
func TestRunBeginsAtSerializableByDefault(t *testing.T) {
	t.Parallel()
	s, err := postgres.New(context.Background(), newDB(t, Resources()), Resources())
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
	t.Parallel()
	pool := newDB(t, nil) // a database without the tables
	if _, err := postgres.New(context.Background(), pool, Resources()); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("New on a database without tables: %v", err)
	}
}

// TestRetryRules pins what Do does with the errors PostgreSQL gives: a failed
// serialization is run again while the time budget lasts (retry_test.go has the end of it), a
// unique violation is run again once.
func TestRetryRules(t *testing.T) {
	t.Parallel()
	s, err := postgres.New(context.Background(), newDB(t, Resources()), Resources())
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
		{"23505", 0, 2, true}, // a second violation is the answer
		{"22021", 2, 1, true}, // any other error is final
	} {
		runs, err := failWith(c.code, c.succeedOn)
		if runs != c.wantRuns || (err != nil) != c.wantErr {
			t.Errorf("%s succeeding on run %d: %d runs, err %v; want %d runs, error %v", c.code, c.succeedOn, runs, err, c.wantRuns, c.wantErr)
		}
	}
}

// The columns the Store writes are the columns of the Realm that migrate.DDL
// plans: both come from model.Resource.Columns, and this shows it.
func TestTheStoreWritesTheColumnsOfTheRealm(t *testing.T) {
	t.Parallel()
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
