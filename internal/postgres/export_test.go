// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// RunForTest lets the tests of package postgres_test look inside a write transaction.
func (s *Store) RunForTest(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.run(ctx, fn)
}

// InsertForTest is the INSERT statement of a resource's table.
func (s *Store) InsertForTest(resource string) string { return s.tables[resource].insert }

// ClaimForTest runs Claim inside tx, so a test can look at what the statements do to the table.
func (s *Store) ClaimForTest(ctx context.Context, tx pgx.Tx, runner, handler string, now time.Time, lease time.Duration) (model.Message, bool, error) {
	return (&pgTx{ctx: ctx, s: s, q: tx, write: true}).Claim(runner, handler, now, lease)
}

// ClaimSQLForTest is the statement of Claim, with its parameters $1 runner, $2 lease end, $3 now, $4 handler.
func ClaimSQLForTest() string { return claimSQL }

// ViewForTest runs fn inside the read-only transaction of View.
func (s *Store) ViewForTest(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.View(ctx, func(tx model.Tx) error { return fn(tx.(*pgTx).q.(pgx.Tx)) })
}

// QuoteLiteralForTest is quoteLiteral.
func QuoteLiteralForTest(s string) string { return quoteLiteral(s) }
