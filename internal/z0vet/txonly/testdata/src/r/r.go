package r

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// with -reads, a plain read on a pool is reported too
func read(ctx context.Context, pool *pgxpool.Pool) {
	_ = pool.QueryRow(ctx, "SELECT 1") // want `QueryRow of a plain SELECT on a pool or a connection`
}
