// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// alwaysSerialization is a transaction PostgreSQL never serializes: it counts its runs.
func alwaysSerialization(runs *int) func(pgx.Tx) error {
	return func(pgx.Tx) error {
		*runs++
		return &pgconn.PgError{Code: "40001"}
	}
}

func newRunStore(t *testing.T) *postgres.Store {
	t.Helper()
	s, err := postgres.New(context.Background(), newDB(t, storetest.Resources()), storetest.Resources())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A write that PostgreSQL cannot serialize is run again while the time budget lasts, not ten times: a store that fails 25 times and
// then goes through is committed.
func TestARetriedWriteIsNotLimitedToTenRuns(t *testing.T) {
	s := newRunStore(t)
	runs := 0
	err := s.RunForTest(context.Background(), func(pgx.Tx) error {
		if runs++; runs <= 25 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	})
	if err != nil || runs != 26 {
		t.Fatalf("%d runs, err %v; want 26 runs and no error", runs, err)
	}
}

// A write that can never succeed ends in ErrContention when the budget is spent: not before (a budget cut short would pass the test of
// the measurement by luck), and not much after.
func TestAWriteThatNeverSerializesEndsInContentionAtTheBudget(t *testing.T) {
	s := newRunStore(t)
	runs := 0
	start := time.Now()
	err := s.RunForTest(context.Background(), alwaysSerialization(&runs))
	took := time.Since(start)
	if !errors.Is(err, model.ErrContention) {
		t.Fatalf("err %v, want ErrContention", err)
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "40001" {
		t.Errorf("the PostgreSQL error is not inside: %v", err)
	}
	if took < 1800*time.Millisecond || took > 3*time.Second {
		t.Errorf("gave up after %v; the budget is 2s", took)
	}
	if runs < 20 {
		t.Errorf("%d runs in the budget", runs)
	}
}

// The request's deadline cuts the budget: the answer is contention at the deadline, not the deadline's own error (a run that the deadline
// falls inside of ends in that one, so most of ten tries are enough), and well before the budget; a cancelled request is its own error.
func TestTheDeadlineOfTheRequestEndsTheRetry(t *testing.T) {
	s := newRunStore(t)
	runs, contention := 0, 0
	for range 10 {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		start := time.Now()
		err := s.RunForTest(ctx, alwaysSerialization(&runs))
		took := time.Since(start)
		cancel()
		if errors.Is(err, model.ErrContention) {
			contention++
		} else if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err %v, want ErrContention", err)
		}
		if took < 30*time.Millisecond || took > 500*time.Millisecond {
			t.Errorf("gave up after %v; the deadline is 100ms", took)
		}
	}
	if contention < 8 {
		t.Errorf("%d of 10 ended in ErrContention at the deadline; the others in the deadline's error", contention)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if err := s.RunForTest(ctx, alwaysSerialization(&runs)); !errors.Is(err, context.Canceled) || errors.Is(err, model.ErrContention) {
		t.Errorf("a cancelled request: %v, want context.Canceled", err)
	}
}

// Twenty writers update different records of one small table at once. SERIALIZABLE's index read locks cover a page, and every update changes
// the indexed updated_at, so they abort each other: ten runs left 7 to 15% of them in contention. Under the time budget none is.
func TestWritersOfDifferentRecordsDoNotEndInContention(t *testing.T) {
	s := newRunStore(t)
	ctx := context.Background()
	const writers, rounds = 20, 8
	recs := make([]model.Record, writers)
	for i := range recs {
		recs[i] = model.NewRecord(model.Record{"number": fmt.Sprint(i)}, model.Stamp{At: time.Now()})
		if err := s.Do(ctx, func(tx model.Tx) error { return tx.Insert("order", recs[i]) }); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for i := range writers {
		wg.Go(func() {
			for r := range rounds {
				err := s.Do(ctx, func(tx model.Tx) error {
					cur, ok, err := tx.Get("order", recs[i]["id"].(string))
					if err != nil || !ok {
						return fmt.Errorf("get: %v %v", ok, err)
					}
					time.Sleep(2 * time.Millisecond) // the reads and the write of one transaction overlap the others
					return tx.Update("order", model.StampUpdate(cur, model.Record{"number": fmt.Sprint(i, "-", r)}, model.Stamp{At: time.Now()}))
				})
				if err != nil {
					mu.Lock()
					failed++
					mu.Unlock()
					t.Logf("writer %d round %d: %v", i, r, err)
				}
			}
		})
	}
	wg.Wait()
	if failed > 0 {
		t.Errorf("%d of %d writes ended in an error", failed, writers*rounds)
	}
}
