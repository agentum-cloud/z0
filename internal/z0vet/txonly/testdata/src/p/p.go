package p

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const cols = "id, name"

type store struct{ pool *pgxpool.Pool }

func (s store) writes(ctx context.Context, dynamic string) {
	_, _ = s.pool.Exec(ctx, "INSERT INTO t VALUES (1)")                                              // want `Exec on a pool or a connection runs outside a transaction`
	_, _ = s.pool.Exec(ctx, "SELECT 1")                                                              // want `Exec on a pool`
	_ = s.pool.QueryRow(ctx, "INSERT INTO t VALUES (1) RETURNING id")                                // want `QueryRow on a pool or a connection runs outside a transaction and is not a plain SELECT`
	_ = s.pool.QueryRow(ctx, "SELECT id FROM t FOR UPDATE")                                          // want `QueryRow on a pool`
	_ = s.pool.QueryRow(ctx, "WITH x AS (DELETE FROM t RETURNING id) SELECT id FROM x")              // want `QueryRow on a pool`
	_, _ = s.pool.Query(ctx, dynamic)                                                                // want `Query on a pool`
	_, _ = s.pool.Query(ctx, dynamic+" SELECT 1")                                                    // want `Query on a pool`
	_, _ = s.pool.Query(ctx, "SELECT 1; DELETE FROM t")                                              // want `Query on a pool`
	_, _ = s.pool.CopyFrom(ctx, "t")                                                                 // want `CopyFrom on a pool`
	_, _ = s.pool.Begin(ctx)                                                                         // want `Begin on a pool`
	_, _ = s.pool.BeginTx(ctx, pgx.TxOptions{})                                                      // want `BeginTx on a pool with options that are not`
	_, _ = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})                          // want `BeginTx on a pool with options`
	_, _ = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadOnly}) // want `BeginTx on a pool with options`
	opts := pgx.TxOptions{IsoLevel: pgx.Serializable}
	_, _ = s.pool.BeginTx(ctx, opts)                                          // want `BeginTx on a pool with options`
	_ = pgx.BeginFunc(ctx, s.pool, func(pgx.Tx) error { return nil })         // want `pgx.BeginFunc on a pool begins at the default level`
	_ = pgx.BeginTxFunc(ctx, s.pool, opts, func(pgx.Tx) error { return nil }) // want `pgx.BeginTxFunc on a pool with options`
	// pgx runs BeginQuery in place of the level: Serializable here is only a label
	_, _ = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable, BeginQuery: "BEGIN ISOLATION LEVEL READ COMMITTED"})           // want `BeginTx on a pool with options`
	_ = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.Serializable, BeginQuery: "BEGIN"}, func(pgx.Tx) error { return nil }) // want `pgx.BeginTxFunc on a pool with options`
}

func conns(ctx context.Context, c *pgx.Conn, pc *pgxpool.Conn) {
	_, _ = c.Exec(ctx, "CREATE DATABASE x") // want `Exec on a pool or a connection`
	_, _ = pc.Exec(ctx, "DELETE FROM t")    // want `Exec on a pool or a connection`
}

func fine(ctx context.Context, s store, tx pgx.Tx) {
	// a transaction of the caller's own, at the level z0 runs its writes at
	_, _ = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable, DeferrableMode: pgx.Deferrable})
	_, _ = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	_ = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
		// inside it, the transaction is used, not the pool
		_, _ = tx.Exec(ctx, "INSERT INTO t VALUES (1)")
		return nil
	})
	// plain reads: one statement, one snapshot
	_ = s.pool.QueryRow(ctx, "SELECT 1")
	_ = s.pool.QueryRow(ctx, "  select "+cols+" from t where deleted_at is null and updated_at > $1")
	_, _ = s.pool.Query(ctx, "SELECT "+cols+" FROM t")
	// the transaction of the caller
	_, _ = tx.Exec(ctx, "DELETE FROM t")
	_ = tx.QueryRow(ctx, "INSERT INTO t VALUES (1) RETURNING id")
}

// allowedRunner stands for a function of the table of exceptions: it begins the transaction itself.
func allowedRunner(ctx context.Context, pool *pgxpool.Pool, opts pgx.TxOptions) error {
	return pgx.BeginTxFunc(ctx, pool, opts, func(pgx.Tx) error { return nil })
}

func (store) allowedMethod(ctx context.Context, pool *pgxpool.Pool) {
	_, _ = pool.Exec(ctx, "SELECT pg_notify('x', 'y')")
}

// a package-level function literal is code too
var pkgLevel = func(ctx context.Context, p *pgxpool.Pool) {
	_, _ = p.Exec(ctx, "DELETE FROM t") // want `Exec on a pool or a connection`
}
