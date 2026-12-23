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
	s, err := postgres.New(context.Background(), newDB(t, Resources()), Resources())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A write that PostgreSQL cannot serialize is run again while the time budget lasts, not ten times: a store that fails 25 times and
// then goes through is committed.
func TestARetriedWriteIsNotLimitedToTenRuns(t *testing.T) {
	t.Parallel()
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

// A try that outlasts the whole budget is a timeout, not a contention: the budget ended inside the first run, so the error is ErrTimeout
// and ErrContention both, with PostgreSQL's error inside, and the transaction is not run again.
func TestATryThatOutlastsTheBudgetIsATimeout(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	runs := 0
	err := postgres.Run(context.Background(), pool, postgres.RunOptions{Budget: 50 * time.Millisecond}, func(pgx.Tx) error {
		runs++
		time.Sleep(100 * time.Millisecond)
		return &pgconn.PgError{Code: "40001"}
	})
	var pe *pgconn.PgError
	if runs != 1 || !errors.Is(err, model.ErrTimeout) || !errors.Is(err, model.ErrContention) || !errors.As(err, &pe) || pe.Code != "40001" {
		t.Errorf("%d runs, err %v; want 1 run, ErrTimeout and ErrContention with the 40001 inside", runs, err)
	}
}

// A write that can never succeed ends in ErrContention when the budget is spent: not before (a budget cut short would pass the test of
// the measurement by luck), and not much after.
//
//testhygiene:serial it measures the time a 2 s budget takes
func TestAWriteThatNeverSerializesEndsInContentionAtTheBudget(t *testing.T) {
	s := newRunStore(t)
	runs := 0
	start := time.Now()
	err := s.RunForTest(context.Background(), alwaysSerialization(&runs))
	took := time.Since(start)
	if !errors.Is(err, model.ErrContention) || errors.Is(err, model.ErrTimeout) { // many tries: contended, not slow
		t.Fatalf("err %v, want ErrContention and not ErrTimeout", err)
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "40001" {
		t.Errorf("the PostgreSQL error is not inside: %v", err)
	}
	if took < 1800*time.Millisecond || took > 2*time.Second+time.Second*raceScale { // past the budget: the try that was running, under load
		t.Errorf("gave up after %v; the budget is 2s", took)
	}
	if runs < 20 {
		t.Errorf("%d runs in the budget", runs)
	}
}

// The request's deadline cuts the budget: a write that clashes until the deadline passes ends in ErrContention, not in the deadline's own
// error, and is not run again after it; a cancelled request is its own error. The test puts the deadline inside the transaction, where
// the answer does not depend on timing: a deadline that falls inside BEGIN or inside the pause is the deadline's own error (the
// context stops the driver's own round trip first), so a clock-driven test of 10 tries fails under load.
func TestTheDeadlineOfTheRequestEndsTheRetry(t *testing.T) {
	t.Parallel()
	s := newRunStore(t)
	if err := s.RunForTest(context.Background(), func(pgx.Tx) error { return nil }); err != nil { // a connection is open before the clock runs
		t.Fatal(err)
	}

	// Two clashes are run again (a store that stops at the first one fails here); the third waits for the deadline and clashes after it.
	runs := 0
	const deadline = 2 * time.Second // under -race and load, 300 ms fell inside the first BEGIN
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	start := time.Now()
	err := s.RunForTest(ctx, func(pgx.Tx) error {
		if runs++; runs == 3 {
			<-ctx.Done()
		}
		return &pgconn.PgError{Code: "40001"}
	})
	took := time.Since(start)
	if !errors.Is(err, model.ErrContention) || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v, want ErrContention and not the deadline's error", err)
	}
	if runs != 3 {
		t.Errorf("%d runs, want 3: two that clash, one the deadline ends", runs)
	}
	if took < deadline-50*time.Millisecond || took > deadline+3*time.Second*raceScale { // a run after the deadline is runs above
		t.Errorf("gave up after %v; the deadline is %v and the budget 2s", took, deadline)
	}

	// A deadline that is over before the first run is the deadline's own error, and no run starts.
	runs = 0
	past, cancelPast := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelPast()
	if err := s.RunForTest(past, alwaysSerialization(&runs)); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, model.ErrContention) || runs != 0 {
		t.Errorf("a deadline already past: %d runs, err %v; want none and the deadline's error", runs, err)
	}

	// A cancelled request is not a contention, however long the budget would last.
	runs = 0
	ctx, cancel = context.WithCancel(context.Background())
	err = s.RunForTest(ctx, func(pgx.Tx) error {
		if runs++; runs == 3 {
			cancel()
		}
		return &pgconn.PgError{Code: "40001"}
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, model.ErrContention) || runs != 3 {
		t.Errorf("a cancelled request: %d runs, err %v; want 3 runs and context.Canceled", runs, err)
	}
}

// Twenty writers update different records of one small table at once. SERIALIZABLE's index read locks cover a page, and every update changes
// the indexed updated_at, so they abort each other: ten runs left 7 to 15% of them in contention. Under the time budget none is.
func TestWritersOfDifferentRecordsDoNotEndInContention(t *testing.T) {
	t.Parallel()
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
