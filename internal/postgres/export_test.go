// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// RunForTest lets the tests of package postgres_test look inside a write transaction.
func (s *Store) RunForTest(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.run(ctx, fn)
}

// InsertForTest is the INSERT statement of a resource's table.
func (s *Store) InsertForTest(resource string) string { return s.tables[resource].insert }
