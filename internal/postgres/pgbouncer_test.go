// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests serve a database through PgBouncer in transaction mode (compose.yaml: 1.26.2 or later, max_prepared_statements above 0).
// The database is made on the PostgreSQL behind it and reached under its own name; Z0_TEST_PGBOUNCER names the pooler.
const defaultPooler = "127.0.0.1:6432"

// pingBudget bounds the first ping of a pooler: the start's own budget (app.go, 30 s), because the gate's load makes a connect through
// the pooler take longer than the few seconds a quiet machine needs.
const pingBudget = 30 * time.Second

// poolOf opens a pool of the database of direct, at addr when it is not empty (a pooler), configured as the server configures its own
// (postgres.Config), after change has altered the configuration.
func poolOf(t *testing.T, direct *pgxpool.Pool, addr string, change func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	u, err := url.Parse(pgtest.DSN())
	if err != nil {
		t.Fatal(err)
	}
	if addr != "" {
		u.Host = addr
	}
	u.Path = "/" + direct.Config().ConnConfig.Database
	cfg, err := postgres.Config(u.String())
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(cfg)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // before the drop of the database, as cleanups run last to first
	return pool
}

// pooled is poolOf at the pooler, which ends the test when none answers.
func pooled(t *testing.T, direct *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	addr := os.Getenv("Z0_TEST_PGBOUNCER")
	if addr == "" {
		addr = defaultPooler
	}
	pool := poolOf(t, direct, addr, nil)
	ctx, cancel := context.WithTimeout(context.Background(), pingBudget)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		testdb.NoPooler(t, addr, err)
	}
	return pool
}

// TestStoreThroughPgBouncer runs the tests of every Store, and of the API over it, with the database behind the pooler.
func TestStoreThroughPgBouncer(t *testing.T) {
	t.Parallel()
	mk := func(t *testing.T, rs []model.Resource) model.Store {
		s, err := postgres.New(context.Background(), pooled(t, newDB(t, rs)), rs, model.OutboxTable)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	Run(t, mk)
	RunAPI(t, mk)
	RunOutbox(t, mk)
	RunRunner(t, mk)
}

func TestThroughPgBouncer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rs := Resources()
	pgtest.Own(t) // the test adds a table
	direct := newDB(t, rs)
	pool := pooled(t, direct)
	s, err := postgres.New(ctx, pool, rs)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a write skew commits one writer and retries the other", func(t *testing.T) {
		if _, err := direct.Exec(ctx, `CREATE TABLE edges (n int)`); err != nil {
			t.Fatal(err)
		}
		var attempts atomic.Int32
		var wg, arrived sync.WaitGroup
		arrived.Add(2)
		errs := make([]error, 2)
		for i := range errs {
			wg.Go(func() {
				var once sync.Once
				errs[i] = s.RunForTest(ctx, func(tx pgx.Tx) error {
					attempts.Add(1)
					var n int
					if err := tx.QueryRow(ctx, `SELECT count(*) FROM edges`).Scan(&n); err != nil {
						return err
					}
					if n > 0 {
						return nil // the other writer's edge is there: nothing to add
					}
					once.Do(arrived.Done)
					arrived.Wait() // both have read an empty table
					_, err := tx.Exec(ctx, `INSERT INTO edges VALUES (1)`)
					return err
				})
			})
		}
		wg.Wait()
		var n int
		_ = direct.QueryRow(ctx, `SELECT count(*) FROM edges`).Scan(&n)
		if n != 1 || attempts.Load() < 3 || errs[0] != nil || errs[1] != nil {
			t.Fatalf("one edge commits and the other writer runs again: edges=%d attempts=%d errs=%v", n, attempts.Load(), errs)
		}
	})

	t.Run("a statement that fails in a batch leaves the pool healthy", func(t *testing.T) {
		for range 8 { // more than the pooler has server connections
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			b := &pgx.Batch{}
			b.Queue("SELECT $1::int", 1)
			b.Queue("SELECT 1/0")
			b.Queue("SELECT $1::int", 3)
			err = tx.SendBatch(ctx, b).Close()
			_ = tx.Rollback(ctx)
			if pe := new(pgconn.PgError); !errors.As(err, &pe) || pe.Code != "22012" {
				t.Fatalf("the division by zero is the answer: %v", err)
			}
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT 7`).Scan(&n); err != nil || n != 7 {
			t.Fatalf("and the pool is fine after: %d %v", n, err)
		}
	})

	t.Run("a cancelled statement frees the connection", func(t *testing.T) {
		for range 6 {
			c, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			start := time.Now()
			_, err := pool.Exec(c, `SELECT pg_sleep(5)`)
			cancel()
			if err == nil || time.Since(start) > 2*time.Second {
				t.Fatalf("pg_sleep(5) must be cancelled at 300 ms: after %v, %v", time.Since(start), err)
			}
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT 7`).Scan(&n); err != nil || n != 7 {
			t.Fatalf("the pool works after the cancellations: %d %v", n, err)
		}
	})
}

// commitDropper closes its connection right after the COMMIT is written: the server gets it, the client never hears.
type commitDropper struct {
	net.Conn
	armed *atomic.Bool
}

func (c commitDropper) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err == nil && c.armed.Load() && len(b) > 5 && b[0] == 'Q' && strings.EqualFold(strings.TrimRight(string(b[5:]), "\x00"), "commit") {
		_ = c.Close()
	}
	return n, err
}

// TestALostCommitIsOutcomeUnknown: a connection that drops after COMMIT was sent leaves a write that may be done, so it is not run again
// and the API answers 503 outcome_unknown; the same, through the pooler.
func TestALostCommitIsOutcomeUnknown(t *testing.T) {
	t.Parallel()
	rs := Resources()
	direct := newDB(t, rs)
	pooler := os.Getenv("Z0_TEST_PGBOUNCER")
	if pooler == "" {
		pooler = defaultPooler
	}
	for name, addr := range map[string]string{"direct": "", "pooler": pooler} {
		t.Run(name, func(t *testing.T) {
			var armed atomic.Bool
			var commits atomic.Int32
			pool := poolOf(t, direct, addr, func(cfg *pgxpool.Config) {
				cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
					c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
					return commitDropper{Conn: c, armed: &armed}, err
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), pingBudget)
			defer cancel()
			if err := pool.Ping(ctx); err != nil {
				if addr != "" {
					testdb.NoPooler(t, addr, err)
				}
				t.Fatal(err)
			}
			s, err := postgres.New(context.Background(), pool, rs)
			if err != nil {
				t.Fatal(err)
			}
			armed.Store(true)
			err = s.RunForTest(context.Background(), func(tx pgx.Tx) error {
				commits.Add(1)
				return nil
			})
			if !errors.Is(err, model.ErrOutcomeUnknown) || commits.Load() != 1 {
				t.Fatalf("a lost COMMIT is ErrOutcomeUnknown and the transaction is not run again: %v after %d runs", err, commits.Load())
			}
			code, body, err := Post(rs, s, "/orders", `{"number":"lost"}`)
			if err != nil || code != http.StatusServiceUnavailable || !strings.Contains(body, "outcome_unknown") {
				t.Fatalf("POST answers %d %s (%v), want 503 outcome_unknown", code, body, err)
			}
		})
	}
}

// TestAKilledBackendAtCommitIsOutcomeUnknown: the backend dies after the transaction's last statement and before COMMIT (a restart, a
// fail-over); the client hears a FATAL from the server or from the pooler, not silence, and the write is still not run again.
func TestAKilledBackendAtCommitIsOutcomeUnknown(t *testing.T) {
	t.Parallel()
	rs := Resources()
	direct := newDB(t, rs)
	pooler := os.Getenv("Z0_TEST_PGBOUNCER")
	if pooler == "" {
		pooler = defaultPooler
	}
	for name, addr := range map[string]string{"direct": "", "pooler": pooler} {
		t.Run(name, func(t *testing.T) {
			pool := poolOf(t, direct, addr, nil)
			ctx, cancel := context.WithTimeout(context.Background(), pingBudget)
			defer cancel()
			if err := pool.Ping(ctx); err != nil {
				if addr != "" {
					testdb.NoPooler(t, addr, err)
				}
				t.Fatal(err)
			}
			s, err := postgres.New(ctx, pool, rs)
			if err != nil {
				t.Fatal(err)
			}
			var runs int
			err = s.RunForTest(ctx, func(tx pgx.Tx) error {
				runs++
				var pid int
				if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
					return err
				}
				if _, err := direct.Exec(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
					return err
				}
				for { // the signal is asynchronous: wait until the backend is gone
					var n int
					if err := direct.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n); err != nil {
						return err
					}
					if n == 0 {
						return nil
					}
					time.Sleep(10 * time.Millisecond)
				}
			})
			if !errors.Is(err, model.ErrOutcomeUnknown) || runs != 1 {
				t.Fatalf("a backend killed before COMMIT is ErrOutcomeUnknown and the transaction is not run again: %v after %d runs", err, runs)
			}
		})
	}
}

// TestAContextDoneBeforeCommitIsNotOutcomeUnknown: COMMIT was never sent, so the write is not done and the caller is told the
// request ended, not that the outcome is unknown.
func TestAContextDoneBeforeCommitIsNotOutcomeUnknown(t *testing.T) {
	t.Parallel()
	rs := Resources()
	pool := poolOf(t, newDB(t, rs), "", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := postgres.New(ctx, pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	err = s.RunForTest(ctx, func(pgx.Tx) error { cancel(); return nil })
	if errors.Is(err, model.ErrOutcomeUnknown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("a context done before COMMIT: %v", err)
	}
}

// TestAnErrorAtCommitThatIsNoLostConnectionIsFinal: a deferred foreign key fails at COMMIT with a PgError of its own; it is returned
// as it is, not as an unknown outcome, and the transaction is not run again.
func TestAnErrorAtCommitThatIsNoLostConnectionIsFinal(t *testing.T) {
	t.Parallel()
	rs := Resources()
	pgtest.Own(t) // the test adds tables
	direct := newDB(t, rs)
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	if _, err := direct.Exec(ctx, "CREATE TABLE tc_p (id int PRIMARY KEY); CREATE TABLE tc_c (p int REFERENCES tc_p DEFERRABLE INITIALLY DEFERRED)"); err != nil {
		t.Fatal(err)
	}
	s, err := postgres.New(ctx, direct, rs)
	if err != nil {
		t.Fatal(err)
	}
	var runs int
	err = s.RunForTest(ctx, func(tx pgx.Tx) error {
		runs++
		_, err := tx.Exec(ctx, "INSERT INTO tc_c VALUES (1)")
		return err
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23503" || errors.Is(err, model.ErrOutcomeUnknown) || runs != 1 {
		t.Fatalf("a deferred constraint failing at COMMIT: %v after %d runs", err, runs)
	}
}
