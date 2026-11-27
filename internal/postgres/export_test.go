package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// RunForTest lets the tests of package postgres_test look inside a write transaction.
func (s *Store) RunForTest(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.run(ctx, fn)
}
