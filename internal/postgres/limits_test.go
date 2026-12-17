// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// W6-ISO: every transaction z0 begins carries two server-side bounds, local to it (set_config(..., true) in the BEGIN, so they hold behind a pooler
// and on a pool the app gave): idle_in_transaction_session_timeout, and, for Run, transaction_timeout.

// bounds reads, inside tx, the isolation level, the idle bound and the length bound, the last two in seconds.
func bounds(tx pgx.Tx) (level string, idle, length float64, err error) {
	err = tx.QueryRow(context.Background(), `SELECT current_setting('transaction_isolation'), extract(epoch FROM current_setting('idle_in_transaction_session_timeout')::interval)::float8,
		extract(epoch FROM current_setting('transaction_timeout')::interval)::float8`).Scan(&level, &idle, &length)
	return level, idle, length, err
}

// Anomaly ruled out: a transaction that nobody ends. The idle bound is 5 s unless told, the length is the time left to the request's deadline, or the
// housekeeping minute for the app's own background work (the shorter of the two), and none for a context that is neither (a program that gave no
// deadline: a set of 5,000 records is as long as it is); each try has its own, and the setting dies with the transaction (the next one on the
// connection starts clean).
func TestRunBeginsWithItsBounds(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	deadline, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	house := postgres.WithHousekeeping(context.Background())
	houseDeadline, cancel2 := context.WithTimeout(house, 20*time.Second)
	defer cancel2()
	for _, c := range []struct {
		name         string
		ctx          context.Context
		o            postgres.RunOptions
		idle, length [2]float64 // the least and the most
	}{
		{"no deadline, not housekeeping: no length bound", context.Background(), postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{0, 0}},
		{"housekeeping: the housekeeping minute", house, postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{60, 60}},
		{"housekeeping with a nearer deadline: the deadline", houseDeadline, postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{19, 20}},
		{"a request: the time left to its deadline", deadline, postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{19, 20}},
		{"an explicit bound beats the deadline", deadline, postgres.RunOptions{Timeout: 7 * time.Second, Idle: 2 * time.Second}, [2]float64{2, 2}, [2]float64{7, 7}},
		{"read committed", house, postgres.RunOptions{ReadCommitted: true}, [2]float64{5, 5}, [2]float64{60, 60}},
		{"read only", deadline, postgres.RunOptions{ReadOnly: true}, [2]float64{5, 5}, [2]float64{19, 20}},
	} {
		var level string
		var idle, length float64
		err := postgres.Run(c.ctx, pool, c.o, func(tx pgx.Tx) (e error) {
			level, idle, length, e = bounds(tx)
			return e
		})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if idle < c.idle[0] || idle > c.idle[1] || length < c.length[0] || length > c.length[1] {
			t.Errorf("%s: idle %vs, length %vs (%s), want idle %v and length %v", c.name, idle, length, level, c.idle, c.length)
		}
	}
	var after string
	if err := pool.QueryRow(context.Background(), `SHOW transaction_timeout`).Scan(&after); err != nil || after != "0" {
		t.Errorf("a connection after the transactions: transaction_timeout %q (%v), want 0: the bound must be local to its transaction", after, err)
	}
}

// Each level is the option's and nothing else's: the default is SERIALIZABLE, ReadOnly is REPEATABLE READ READ ONLY, ReadCommitted READ COMMITTED.
func TestRunLevelsAreTheOptions(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	for o, want := range map[string]string{"": "serializable", "ro": "repeatable read", "rc": "read committed"} {
		opts := postgres.RunOptions{ReadOnly: o == "ro", ReadCommitted: o == "rc"}
		var level, ro string
		if err := postgres.Run(context.Background(), pool, opts, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&level, &ro)
		}); err != nil || level != want || (ro == "on") != (o == "ro") {
			t.Errorf("option %q: level %q, read only %q (%v), want %q", o, level, ro, err, want)
		}
	}
}

// Anomaly ruled out: a session that holds locks and an old snapshot for ever because the code that owns the transaction stopped (a Hook that calls out,
// a debugger, a starved pod). A transaction left idle is ended by the server at its idle bound: the next statement fails with 25P03.
func TestATransactionLeftIdleIsEndedByTheServer(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	ctx := context.Background()
	start := time.Now()
	err := postgres.Run(ctx, pool, postgres.RunOptions{Idle: 300 * time.Millisecond}, func(tx pgx.Tx) error {
		var pid int
		if e := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); e != nil {
			return e
		}
		// the code of the app stalls with the transaction open: wait, with a deadline, until the server has ended the session
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			var n int
			if e := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, pid).Scan(&n); e != nil {
				return e
			}
			if n == 0 {
				break
			}
		}
		_, e := tx.Exec(ctx, `SELECT 1`)
		return e
	})
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pe.Code != "25P03" {
		t.Fatalf("a transaction idle past a bound of 0.3 s: %v, want PostgreSQL's 25P03", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

// A transaction that does not stall is not touched by the idle bound: statements in a row and a pause well inside it commit.
func TestAnActiveTransactionIsNotEndedByTheIdleBound(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	err := postgres.Run(context.Background(), pool, postgres.RunOptions{Idle: 2 * time.Second}, func(tx pgx.Tx) error {
		for range 3 {
			if _, e := tx.Exec(context.Background(), `SELECT 1`); e != nil {
				return e
			}
			time.Sleep(100 * time.Millisecond)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Anomaly ruled out: a write that outlives its request (its client went away, a pooler kept the server connection). A try past its length bound is
// ended by the server (25P04) and Run answers ErrTimeout with ErrContention, the answer the API maps to 503 timeout; it is not run again. The context
// has no deadline here, so only the server can end it.
func TestATryPastItsBoundIsEndedWithTheTimeoutTheAPIMaps(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	runs := 0
	start := time.Now()
	err := postgres.Run(context.Background(), pool, postgres.RunOptions{Timeout: 300 * time.Millisecond}, func(tx pgx.Tx) error {
		runs++
		_, e := tx.Exec(context.Background(), `SELECT pg_sleep(20)`)
		return e
	})
	if !errors.Is(err, model.ErrTimeout) || !errors.Is(err, model.ErrContention) {
		t.Fatalf("a write past its bound: %v, want ErrTimeout and ErrContention", err)
	}
	if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "25P04" {
		t.Errorf("the cause: %v, want PostgreSQL's 25P04", err)
	}
	if runs != 1 {
		t.Errorf("%d runs, want 1: a timeout is not run again", runs)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the server took %v to end a 0.3 s transaction", d)
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT 1`).Scan(&n); err != nil { // the pool dropped the dead connection and serves the next one
		t.Errorf("the pool after the timeout: %v", err)
	}
}

// A request's deadline is the bound of its write: the same long statement under a request whose deadline is 300 ms ends at it, with the answer the
// API maps (ErrTimeout is what a first try that outlasts the deadline is already, TestATryThatOutlastsTheBudgetIsATimeout), whichever of the client
// and the server notices first.
func TestAWritePastTheRequestDeadlineIsEnded(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := postgres.Run(ctx, pool, postgres.RunOptions{}, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `SELECT pg_sleep(20)`)
		return e
	})
	if err == nil {
		t.Fatal("a write that sleeps 20 s under a deadline of 0.3 s committed")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, model.ErrTimeout) {
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || (pe.Code != "57014" && pe.Code != "25P04") { // the cancel of the client, or the server's bound
			t.Errorf("the error: %v", err)
		}
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}

// The View of a request carries the idle bound too (a long export or list holds a snapshot): 5 s, or the Store's.
func TestAViewCarriesTheIdleBound(t *testing.T) {
	t.Parallel()
	s := newRunStore(t)
	read := func() (idle float64) {
		if err := s.ViewForTest(context.Background(), func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT extract(epoch FROM current_setting('idle_in_transaction_session_timeout')::interval)::float8`).Scan(&idle)
		}); err != nil {
			t.Fatal(err)
		}
		return idle
	}
	if got := read(); got != 5 {
		t.Errorf("a View's idle bound is %vs, want 5", got)
	}
	s.IdleTimeout = 2 * time.Second
	if got := read(); got != 2 {
		t.Errorf("a View under Store.IdleTimeout of 2s: %vs", got)
	}
}
