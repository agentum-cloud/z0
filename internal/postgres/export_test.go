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

// ListSQLForTest is the statement List runs for q inside tx, and its parameters.
func (s *Store) ListSQLForTest(ctx context.Context, tx pgx.Tx, resource string, q model.Query) (string, []any, error) {
	r := &recorder{db: tx}
	_, err := (&pgTx{ctx: ctx, s: s, q: r}).List(resource, q)
	return r.sql, r.args, err
}

// WalkPagesForTest is how many pages of the sort index the walk of a list page of several partitions reads at most.
const WalkPagesForTest = walkPages

// ListStatementsForTest is the page List reads for q inside tx, and every statement it ran with its parameters (a page of a list of
// several partitions runs one or two).
func (s *Store) ListStatementsForTest(ctx context.Context, tx pgx.Tx, resource string, q model.Query) ([]model.Record, []string, [][]any, error) {
	r := &recorder{db: tx}
	recs, err := (&pgTx{ctx: ctx, s: s, q: r}).List(resource, q)
	return recs, r.sqls, r.argss, err
}

// ReadSQLForTest is the statement Aggregate (e an aggregate) or Members (e a list) runs for e.
func (s *Store) ReadSQLForTest(ctx context.Context, tx pgx.Tx, e *model.Expr) (string, error) {
	r := &recorder{db: tx}
	t := &pgTx{ctx: ctx, s: s, q: r}
	var err error
	if e.Op == model.ExprAgg {
		_, _, err = t.Aggregate(e.Resource, e.Agg, e.Field, e.Where)
	} else {
		_, _, err = t.Members(e)
	}
	return r.sql, err
}

type recorder struct {
	db
	sql   string // the last statement
	args  []any
	sqls  []string // every statement
	argss [][]any
}

func (r *recorder) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	r.sql, r.args = sql, args
	r.sqls, r.argss = append(r.sqls, sql), append(r.argss, args)
	return r.db.QueryRow(ctx, sql, args...)
}

func (r *recorder) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.sql, r.args = sql, args
	r.sqls, r.argss = append(r.sqls, sql), append(r.argss, args)
	return r.db.Query(ctx, sql, args...)
}
