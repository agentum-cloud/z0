// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Every transaction z0 begins carries two server-side bounds, local to it (set_config(..., true) in the BEGIN, so they hold behind a pooler
// and on a pool the app gave): idle_in_transaction_session_timeout, and, for Run, transaction_timeout.

// bounds reads, inside tx, the isolation level, the idle bound and the length bound, the last two in seconds.
func bounds(tx pgx.Tx) (level string, idle, length float64, err error) {
	err = tx.QueryRow(context.Background(), `SELECT current_setting('transaction_isolation'), extract(epoch FROM current_setting('idle_in_transaction_session_timeout')::interval)::float8,
		extract(epoch FROM current_setting('transaction_timeout')::interval)::float8`).Scan(&level, &idle, &length)
	return level, idle, length, err
}

// Anomaly ruled out: a transaction that nobody ends. The idle bound is 5 s unless told, the length is the time left to the request's deadline, or the
// housekeeping bound (ten minutes) for the app's own background work (the shorter of the two), and none for a context that is neither (a program that gave no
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
		{"housekeeping: the housekeeping bound, ten minutes", house, postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{600, 600}},
		{"housekeeping with a nearer deadline: the deadline", houseDeadline, postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{19, 20}},
		{"a request: the time left to its deadline", deadline, postgres.RunOptions{}, [2]float64{5, 5}, [2]float64{19, 20}},
		{"an explicit bound beats the deadline", deadline, postgres.RunOptions{Timeout: 7 * time.Second, Idle: 2 * time.Second}, [2]float64{2, 2}, [2]float64{7, 7}},
		{"read committed", house, postgres.RunOptions{ReadCommitted: true}, [2]float64{5, 5}, [2]float64{600, 600}},
		{"read only", deadline, postgres.RunOptions{ReadOnly: true}, [2]float64{5, 5}, [2]float64{19, 20}},
		{"bounds past an int of milliseconds are its most", context.Background(), postgres.RunOptions{Timeout: 30 * 24 * time.Hour, Idle: 30 * 24 * time.Hour},
			[2]float64{2147483, 2147484}, [2]float64{2147483, 2147484}},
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

// Each level is the option's and nothing else's: the default is SERIALIZABLE, ReadOnly is REPEATABLE READ READ ONLY (and wins over ReadCommitted),
// ReadCommitted READ COMMITTED; HoldsAQuestion is false for the last one alone.
func TestRunLevelsAreTheOptions(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	for o, want := range map[string]string{"": "serializable", "ro": "repeatable read", "rc": "read committed", "ro+rc": "repeatable read"} {
		opts := postgres.RunOptions{ReadOnly: strings.HasPrefix(o, "ro"), ReadCommitted: strings.HasSuffix(o, "rc")}
		var level, ro string
		var holds bool
		if err := postgres.Run(context.Background(), pool, opts, func(tx pgx.Tx) (e error) {
			if holds, e = postgres.HoldsAQuestion(context.Background(), tx); e != nil {
				return e
			}
			return tx.QueryRow(context.Background(), `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&level, &ro)
		}); err != nil || level != want || (ro == "on") != opts.ReadOnly || holds == (want == "read committed") {
			t.Errorf("option %q: level %q, read only %q, HoldsAQuestion %v (%v), want %q", o, level, ro, holds, err, want)
		}
	}
	// what Run did not begin is asked of the database too: a savepoint of a READ COMMITTED transaction, and a transaction an app began with pgx
	// at READ COMMITTED or at REPEATABLE READ that writes, hold no question; an app's SERIALIZABLE one does
	ctx := context.Background()
	if err := postgres.Run(ctx, pool, postgres.RunOptions{ReadCommitted: true}, func(tx pgx.Tx) error {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = sp.Rollback(ctx) }()
		if holds, err := postgres.HoldsAQuestion(ctx, sp); err != nil || holds {
			t.Errorf("a savepoint of a READ COMMITTED transaction: holds %v (%v), want false", holds, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// a transaction the database has aborted cannot be asked: the database's error, and never a yes
	aborted, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = aborted.Exec(ctx, `SELECT 1/0`)
	holds, err := postgres.HoldsAQuestion(ctx, aborted)
	_ = aborted.Rollback(ctx)
	if holds || err == nil {
		t.Errorf("an aborted transaction: holds %v (%v), want false and the database's error", holds, err)
	}
	for _, c := range []struct {
		opts pgx.TxOptions
		want bool
	}{
		{pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, false},
		{pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, false},
		{pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, true},
		{pgx.TxOptions{IsoLevel: pgx.Serializable}, true},
	} {
		tx, err := pool.BeginTx(ctx, c.opts)
		if err != nil {
			t.Fatal(err)
		}
		holds, err := postgres.HoldsAQuestion(ctx, tx)
		_ = tx.Rollback(ctx)
		if err != nil || holds != c.want {
			t.Errorf("an app's own transaction %+v: holds %v (%v), want %v", c.opts, holds, err, c.want)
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
	err := postgres.Run(ctx, pool, postgres.RunOptions{Idle: 300 * time.Millisecond}, func(tx pgx.Tx) error { return stallUntilEnded(ctx, pool, tx) })
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pe.Code != "25P03" {
		t.Fatalf("a transaction idle past a bound of 0.3 s: %v, want PostgreSQL's 25P03", err)
	}
	// the API maps ErrTimeout to 503 timeout, as for the length bound: a stalled transaction is not a fault of the server (it was a 500)
	if !errors.Is(err, model.ErrTimeout) || !errors.Is(err, model.ErrContention) {
		t.Errorf("a write ended at its idle bound: %v, want ErrTimeout and ErrContention", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

// stallUntilEnded is the code of the app that stalls with its transaction open: it waits, with a deadline, until the server has ended the
// session, and then runs a statement, which fails with the server's answer.
func stallUntilEnded(ctx context.Context, pool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, tx pgx.Tx) error {
	var pid int
	if e := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); e != nil {
		return e
	}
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
}

// The read of a request that stalls is ended at the idle bound too, and answers ErrTimeout (the API's 503 timeout), not a 500.
func TestAViewLeftIdleIsATimeout(t *testing.T) {
	t.Parallel()
	pool := newDB(t, Resources())
	ctx := context.Background()
	s, err := postgres.New(ctx, pool, Resources())
	if err != nil {
		t.Fatal(err)
	}
	s.IdleTimeout = 300 * time.Millisecond
	err = s.ViewForTest(ctx, func(tx pgx.Tx) error { return stallUntilEnded(ctx, pool, tx) })
	if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "25P03" {
		t.Fatalf("a view idle past a bound of 0.3 s: %v, want PostgreSQL's 25P03", err)
	}
	if !errors.Is(err, model.ErrTimeout) {
		t.Errorf("a view ended at its idle bound: %v, want ErrTimeout", err)
	}
}

// What a context makes of the two bounds, with no database: the idle bound is never under 1 ms (a time under a millisecond is 0 ms, which would turn
// the bound off), the length bound is for Run and not for a View (a View has its statement_timeout), and only a context made by WithHousekeeping has
// the housekeeping bound.
func TestLimitsOfAContext(t *testing.T) {
	t.Parallel()
	idleOf := func(sets []string) string { return sets[0] }
	if got := idleOf(postgres.LimitsForTest(context.Background(), 100*time.Microsecond, 0, false)); !strings.Contains(got, "'1ms'") {
		t.Errorf("an idle bound of 100 µs: %s, want 1ms", got)
	}
	if got := idleOf(postgres.LimitsForTest(context.Background(), 0, 0, false)); !strings.Contains(got, "'5000ms'") {
		t.Errorf("no idle bound given: %s, want the default 5000ms", got)
	}
	deadline, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if got := postgres.LimitsForTest(deadline, 0, time.Minute, false); len(got) != 1 {
		t.Errorf("a View's bounds under a deadline and a timeout: %v, want the idle bound alone", got)
	}
	if got := postgres.LimitsForTest(deadline, 0, 0, true); len(got) != 2 {
		t.Errorf("a Run's bounds under a deadline: %v, want both", got)
	}
	if got := postgres.LimitsForTest(context.Background(), 0, time.Millisecond+time.Nanosecond, true); len(got) != 2 || !strings.Contains(got[1], "'2ms'") {
		t.Errorf("a length of 1 ms and 1 ns: %v, want 2ms (rounded up: never shorter than asked)", got)
	}
	house := postgres.WithHousekeeping(context.Background())
	if got := postgres.LimitsForTest(house, 0, 0, true); len(got) != 2 || !strings.Contains(got[1], "'600000ms'") {
		t.Errorf("housekeeping: %v, want a length of 600000ms (ten minutes)", got)
	}
	if got := postgres.LimitsForTest(context.Background(), 0, 0, true); len(got) != 1 {
		t.Errorf("a context with no deadline and no housekeeping: %v, want the idle bound alone", got)
	}
	// both settings are an int of milliseconds: a bound past 24.8 days is the most PostgreSQL takes, never a BEGIN that fails with 22023
	month, cancel3 := context.WithTimeout(context.Background(), 30*24*time.Hour)
	defer cancel3()
	// a deadline past ~292 years saturates time.Until at MaxInt64: rounding it up must not wrap to a bound of 1 ms that ends every transaction
	far, cancel4 := context.WithDeadline(context.Background(), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
	defer cancel4()
	for name, got := range map[string][]string{
		"an idle bound and a timeout of 30 days": postgres.LimitsForTest(context.Background(), 30*24*time.Hour, 30*24*time.Hour, true),
		"a deadline 30 days away":                postgres.LimitsForTest(month, 30*24*time.Hour, 0, true),
		"a deadline in the year 9999":            postgres.LimitsForTest(far, 30*24*time.Hour, 0, true),
		"a timeout of the longest Duration":      postgres.LimitsForTest(context.Background(), 30*24*time.Hour, time.Duration(math.MaxInt64), true),
	} {
		if len(got) != 2 || !strings.Contains(got[0], "'2147483647ms'") || !strings.Contains(got[1], "'2147483647ms'") {
			t.Errorf("%s: %v, want both at 2147483647ms", name, got)
		}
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
	// and no length bound, whatever its context's deadline is: a read that runs past it is ended by its statement_timeout, and the deadline
	// cancels the client's call
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var length float64
	if err := s.ViewForTest(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT extract(epoch FROM current_setting('transaction_timeout')::interval)::float8`).Scan(&length)
	}); err != nil || length != 0 {
		t.Errorf("a View under a deadline: transaction_timeout %vs (%v), want 0", length, err)
	}
}

// begins keeps the statements that begin a transaction.
type begins struct{ sql []string }

func (b *begins) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(d.SQL, "BEGIN") {
		b.sql = append(b.sql, d.SQL)
	}
	return ctx
}
func (*begins) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Anomaly ruled out: a look at the rules that makes a write of the running version fail. A SERIALIZABLE read takes part in the conflicts of the
// writes beside it; a REPEATABLE READ one that is read only does not.
func TestTheRulesAreReadInAReadOnlyTransaction(t *testing.T) {
	t.Parallel()
	var seen begins
	c, err := pgxpool.ParseConfig(pgtest.Scratch(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	c.ConnConfig.Tracer = &seen
	pool, err := pgxpool.NewWithConfig(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := postgres.ReadRules(t.Context(), pool, nil); err != nil {
		t.Fatal(err)
	}
	if len(seen.sql) != 1 || !strings.HasPrefix(seen.sql[0], "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY") {
		t.Errorf("the rules are read in %q, want one transaction that is REPEATABLE READ READ ONLY", seen.sql)
	}
}
