package allowed

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// the path of this package is in allowedPkgs for the test: nothing here is reported
func write(ctx context.Context, pool *pgxpool.Pool) {
	_, _ = pool.Exec(ctx, "INSERT INTO t VALUES (1)")
}
