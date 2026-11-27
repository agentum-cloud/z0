// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests serve a database through PgBouncer in transaction mode (compose.yaml: 1.21 or later, max_prepared_statements above 0).
// The database is made on the PostgreSQL behind it and reached under its own name; Z0_TEST_PGBOUNCER names the pooler.
const defaultPooler = "127.0.0.1:6432"

// poolOf opens a pool of the database of direct, at addr when it is not empty (a pooler), configured as the server configures its own
// (postgres.Config), after change has altered the configuration.
func poolOf(t *testing.T, direct *pgxpool.Pool, addr string, change func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	u, err := url.Parse(testDSN())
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

// pooled is poolOf at the pooler, which ends the test (or skips it) when none answers.
func pooled(t *testing.T, direct *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	addr := os.Getenv("Z0_TEST_PGBOUNCER")
	if addr == "" {
		addr = defaultPooler
	}
	pool := poolOf(t, direct, addr, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		storetest.NoPooler(t, addr, err)
	}
	return pool
}

// TestStoreThroughPgBouncer runs the tests of every Store, and of the API over it, with the database behind the pooler.
func TestStoreThroughPgBouncer(t *testing.T) {
	mk := func(t *testing.T, rs []model.Resource) model.Store {
		s, err := postgres.New(context.Background(), pooled(t, newDB(t, rs)), rs)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	storetest.Run(t, mk)
	storetest.RunAPI(t, mk)
}

func TestThroughPgBouncer(t *testing.T) {
	ctx := context.Background()
	rs := storetest.Resources()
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
		_ = c.Conn.Close()
	}
	return n, err
}

// TestALostCommitIsOutcomeUnknown: a connection that drops after COMMIT was sent leaves a write that may be done, so it is not run again
// and the API answers 503 outcome_unknown; the same, through the pooler.
func TestALostCommitIsOutcomeUnknown(t *testing.T) {
	rs := storetest.Resources()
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
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := pool.Ping(ctx); err != nil {
				if addr != "" {
					storetest.NoPooler(t, addr, err)
				}
				t.Fatal(err)
			}
			s, err := postgres.New(context.Background(), pool, rs)
			if err != nil {
				t.Fatal(err)
			}
			h, err := rest.Handler(rs, s)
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
			req := httptest.NewRequest("POST", "/orders", strings.NewReader(`{"number":"lost"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "outcome_unknown") {
				t.Fatalf("POST answers %d %s, want 503 outcome_unknown", w.Code, w.Body.String())
			}
		})
	}
}
