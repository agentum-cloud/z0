// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func serializablePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Serializable is the retry rule of core's own writes (internal/postgres, Run), for a module that writes with its own SQL.
func TestSerializableKeepsTheStoreRules(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx := context.Background()
	failWith := func(code string, succeedOn int, opts ...TxOption) (runs int, err error) {
		err = Serializable(ctx, pool, func(pgx.Tx) error {
			if runs++; runs == succeedOn {
				return nil
			}
			return &pgconn.PgError{Code: code}
		}, opts...)
		return runs, err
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
		{"23505", 0, 2, true}, // a second violation is the answer: PostgreSQL's own error
		{"23P01", 0, 2, true},
		{"22021", 2, 1, true}, // any other error is final
	} {
		runs, err := failWith(c.code, c.succeedOn, RetryFor(time.Minute))
		if runs != c.wantRuns || (err != nil) != c.wantErr {
			t.Errorf("%s succeeding on run %d: %d runs, err %v; want %d runs, error %v", c.code, c.succeedOn, runs, err, c.wantRuns, c.wantErr)
		}
		var pe *pgconn.PgError
		if c.wantErr && (!errors.As(err, &pe) || pe.Code != c.code || errors.Is(err, ErrContention)) {
			t.Errorf("%s: %v is not PostgreSQL's own error", c.code, err)
		}
	}

	// more than ten runs, as long as the budget lasts; a transaction that never serializes ends in ErrContention with PostgreSQL's error inside
	if runs, err := failWith("40001", 26, RetryFor(time.Minute)); err != nil || runs != 26 {
		t.Errorf("%d runs, err %v; want 26 runs and no error", runs, err)
	}
	// The loop gives up only when its next pause (at most 64 ms: 1 to 64 ms once six runs failed) would end at or after the deadline, which is
	// at least start+budget, so it cannot stop before budget-64ms. An upper bound would measure the machine, not the loop.
	const budget, longestPause = 400 * time.Millisecond, 64 * time.Millisecond
	runs := 0
	start := time.Now()
	err := Serializable(ctx, pool, func(pgx.Tx) error { runs++; return &pgconn.PgError{Code: "40001"} }, RetryFor(budget))
	var pe *pgconn.PgError
	if !errors.Is(err, ErrContention) || !errors.As(err, &pe) || pe.Code != "40001" || time.Since(start) < budget-longestPause || runs < 2 {
		t.Errorf("a budget of %v: %d runs after %v, err %v; want ErrContention after at least %v", budget, runs, time.Since(start), err, budget-longestPause)
	}

	// the deadline of the request cuts the budget, put inside the transaction so the answer does not depend on timing
	runs = 0
	dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err = Serializable(dctx, pool, func(pgx.Tx) error {
		if runs++; runs == 3 {
			<-dctx.Done()
		}
		return &pgconn.PgError{Code: "40001"}
	}, RetryFor(time.Minute))
	if !errors.Is(err, ErrContention) || errors.Is(err, context.DeadlineExceeded) || runs != 3 {
		t.Errorf("at the deadline: %d runs, err %v; want 3 runs and ErrContention", runs, err)
	}

	// PostgreSQL reports a deadlock only after deadlock_timeout (1 s): one that takes 2.2 s (it is the FIRST run that is slow, so a machine that
	// is late only makes it later) outlasts the default 2 s, not RetryFor(15s)
	deadlockWait := 2200 * time.Millisecond
	slow := func(runs *int) func(pgx.Tx) error {
		return func(pgx.Tx) error {
			if *runs++; *runs == 1 {
				time.Sleep(deadlockWait) // it stands for the deadlock_timeout of PostgreSQL (1 s) that an attempt takes before it reports 40P01: the retry budget is wall-clock time
				return &pgconn.PgError{Code: "40P01"}
			}
			return nil
		}
	}
	runs = 0
	if err := Serializable(ctx, pool, slow(&runs)); !errors.Is(err, ErrContention) || !errors.Is(err, model.ErrTimeout) || runs != 1 { // the first run outlasted the budget: a timeout too
		t.Errorf("the default budget: %d runs, err %v; want 1 run, ErrContention and ErrTimeout", runs, err)
	}
	runs = 0
	if err := Serializable(ctx, pool, slow(&runs), RetryFor(15*time.Second)); err != nil || runs != 2 {
		t.Errorf("RetryFor(15s): %d runs, err %v; want 2 runs and no error", runs, err)
	}
}

// failing makes the function name(), which raises 40001 in its first n calls (a sequence counts them: a rollback does not reset it, setval does).
func failing(t *testing.T, pool *pgxpool.Pool, name string, n int) {
	t.Helper()
	for _, s := range []string{
		"CREATE SEQUENCE " + name + "_calls",
		fmt.Sprintf(`CREATE FUNCTION %s() RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
		  IF nextval('%s_calls') <= %d THEN RAISE EXCEPTION 'serialize' USING ERRCODE = '40001'; END IF; RETURN true; END $$`, name, name, n),
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
}

// An attempt is judged by PostgreSQL's latest error that is not 25P02 (the first, when no savepoint recovered from one), whatever fn did with it.
func TestTheLatestErrorDecidesTheAttempt(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx := context.Background()
	failing(t, pool, "once", 1)
	failing(t, pool, "twice", 2)
	if _, err := pool.Exec(ctx, `CREATE TABLE kept (x int)`); err != nil {
		t.Fatal(err)
	}
	raise := func(code string) string {
		return `DO $$ BEGIN RAISE EXCEPTION 'x' USING ERRCODE = '` + code + `'; END $$`
	}
	mine := errors.New("mine")
	for _, c := range []struct {
		name string
		fn   func(tx pgx.Tx, run int) error
		runs int    // the runs the answer took
		code string // the SQLSTATE of the PgError the answer carries; "" when none
		own  bool   // the answer is mine
		rows int    // the rows of kept at the end
	}{
		{"a swallowed 40001, then a 25P02 returned", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, "SELECT once()")
			_, err := tx.Exec(ctx, "SELECT 1")
			return err
		}, 2, "", false, 0},
		{"b a swallowed 23514, nil returned", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, raise("23514"))
			return nil
		}, 1, "23514", false, 0},
		{"c a swallowed 40001, an own error returned", func(tx pgx.Tx, run int) error {
			_, _ = tx.Exec(ctx, "SELECT once()")
			if run == 1 {
				return mine
			}
			return nil
		}, 2, "", false, 0},
		{"c1 a 40001 swallowed through QueryRow and Scan, nil returned", func(tx pgx.Tx, _ int) error {
			var b bool
			_ = tx.QueryRow(ctx, "SELECT once()").Scan(&b)
			return nil
		}, 2, "", false, 0},
		{"c2 a 40001 swallowed through rows Close alone, nil returned", func(tx pgx.Tx, _ int) error {
			rows, _ := tx.Query(ctx, "SELECT once()")
			rows.Close()
			return nil
		}, 2, "", false, 0},
		{"c3 a 40001 swallowed through rows Next to the end, no Close, nil returned", func(tx pgx.Tx, _ int) error {
			rows, _ := tx.Query(ctx, "SELECT once() FROM generate_series(1, 2)")
			for rows.Next() {
			}
			return nil
		}, 2, "", false, 0},
		{"d a swallowed 22012, an own error returned", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, "SELECT 1/0")
			return mine
		}, 1, "", true, 0},
		{"d' a swallowed 23505 that fn maps to its own error", func(tx pgx.Tx, _ int) error {
			_, _ = tx.Exec(ctx, raise("23505"))
			return mine
		}, 1, "", true, 0},
		{"a 40001 a savepoint recovered from is not a retry: the attempt committed", func(tx pgx.Tx, _ int) error {
			for _, s := range []string{"SAVEPOINT s", "SELECT once()", "ROLLBACK TO SAVEPOINT s", "INSERT INTO kept VALUES (1)"} {
				_, _ = tx.Exec(ctx, s)
			}
			return nil
		}, 1, "", false, 1},
		{"the latest error decides: a recovered 23505, then a 40001 that fires twice", func(tx pgx.Tx, _ int) error {
			for _, s := range []string{"SAVEPOINT s", raise("23505"), "ROLLBACK TO SAVEPOINT s", "SELECT twice()"} {
				_, _ = tx.Exec(ctx, s)
			}
			return nil
		}, 3, "", false, 0},
	} {
		for _, s := range []string{"SELECT setval('once_calls', 1, false)", "SELECT setval('twice_calls', 1, false)", "DELETE FROM kept"} {
			if _, err := pool.Exec(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		runs := 0
		err := Serializable(ctx, pool, func(tx pgx.Tx) error { runs++; return c.fn(tx, runs) })
		var pe *pgconn.PgError
		gotCode := ""
		if errors.As(err, &pe) {
			gotCode = pe.Code
		}
		var rows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM kept`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if runs != c.runs || gotCode != c.code || errors.Is(err, mine) != c.own || (err == nil) != (c.code == "" && !c.own) || rows != c.rows {
			t.Errorf("%s: %d runs, answer %v, %d rows; want %d runs, code %q, own %v, %d rows", c.name, runs, err, rows, c.runs, c.code, c.own, c.rows)
		}
	}
}

// A COMMIT whose answer was lost may have written: it is ErrOutcomeUnknown and fn is never run again.
func TestSerializableLostCommitIsOutcomeUnknownOfZ0(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	runs := 0
	err := Serializable(ctx, pool, func(tx pgx.Tx) error {
		runs++
		var pid int
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
			return err
		}
		for { // the signal is asynchronous: wait until the backend is gone
			var n int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	if !errors.Is(err, ErrOutcomeUnknown) || errors.Is(err, ErrContention) || runs != 1 {
		t.Fatalf("a backend killed before COMMIT: %v after %d runs, want ErrOutcomeUnknown and one run", err, runs)
	}
}

// ReadOnlyTx is one snapshot that cannot write; ReadCommittedTx is READ COMMITTED, a deadlock run again; the default is SERIALIZABLE; each carries
// the actor of the context as z0.actor.
func TestSerializableLevelsAndActor(t *testing.T) {
	t.Parallel()
	pool := serializablePool(t)
	ctx := WithActor(context.Background(), "user-7")
	state := func(opts ...TxOption) (level, readOnly, actor string) {
		t.Helper()
		err := Serializable(ctx, pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only'), coalesce(current_setting('z0.actor', true), '')`).Scan(&level, &readOnly, &actor)
		}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		return level, readOnly, actor
	}
	if l, ro, a := state(); l != "serializable" || ro != "off" || a != "user-7" {
		t.Errorf("a write: %s %s actor %q", l, ro, a)
	}
	if l, ro, a := state(ReadOnlyTx()); l != "repeatable read" || ro != "on" || a != "user-7" {
		t.Errorf("a read: %s %s actor %q", l, ro, a)
	}
	if l, ro, a := state(ReadCommittedTx()); l != "read committed" || ro != "off" || a != "user-7" {
		t.Errorf("a write that reads nothing it decides by: %s %s actor %q", l, ro, a)
	}
	// a deadlock at READ COMMITTED (a deferred trigger locks a second row at COMMIT) is run again, as at SERIALIZABLE
	runs := 0
	if err := Serializable(ctx, pool, func(pgx.Tx) error {
		if runs++; runs == 1 {
			return &pgconn.PgError{Code: "40P01"}
		}
		return nil
	}, ReadCommittedTx()); err != nil || runs != 2 {
		t.Errorf("a deadlock at READ COMMITTED: %v after %d runs, want nil after 2", err, runs)
	}
	err := Serializable(ctx, pool, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `CREATE TABLE zz (x int)`)
		return e
	}, ReadOnlyTx())
	if pe := (*pgconn.PgError)(nil); !errors.As(err, &pe) || pe.Code != "25006" {
		t.Errorf("a write in a read: %v, want 25006", err)
	}
	// no actor in the context, none in the transaction (a pooled connection that held one reads '', never the old value)
	if err := Serializable(context.Background(), pool, func(tx pgx.Tx) error {
		var a string
		if err := tx.QueryRow(ctx, `SELECT coalesce(current_setting('z0.actor', true), '')`).Scan(&a); err != nil || a != "" {
			t.Errorf("no actor: %q %v", a, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
