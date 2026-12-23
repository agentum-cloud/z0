// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"strings"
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
func (s *Store) ClaimForTest(ctx context.Context, tx pgx.Tx, runners []string, handler string, now time.Time, lease time.Duration) ([]model.Message, error) {
	return (&pgTx{ctx: ctx, s: s, q: tx, write: true}).Claim(runners, handler, now, lease)
}

// ClaimSQLForTest is the statement of Claim, with its parameters $1 the claim ids, $2 lease end, $3 now, $4 handler, $5 the instance.
func ClaimSQLForTest() string { return claimSQL }

// ChunkInsertForTest is the statement of a chunk of Files.Put, with its parameters $1 the file id, $2 the sequence and $3 the bytes.
func ChunkInsertForTest() string { return chunkInsert }

// InstanceForTest is the id of the instance of s in z0_outbox_instances.
func (s *Store) InstanceForTest() string { return s.instance }

// ViewForTest runs fn inside the read-only transaction of View.
func (s *Store) ViewForTest(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.View(ctx, func(tx model.Tx) error { return fn(tx.(*pgTx).q.(pgx.Tx)) })
}

// LimitsForTest is limits.
func LimitsForTest(ctx context.Context, idle, timeout time.Duration, withLength bool) []string {
	return limits(ctx, idle, timeout, withLength)
}

// QuoteLiteralForTest is quoteLiteral.
func QuoteLiteralForTest(s string) string { return quoteLiteral(s) }

// ListSQLForTest is the statement List runs for q inside tx, and its parameters.
func (s *Store) ListSQLForTest(ctx context.Context, tx pgx.Tx, resource string, q model.Query) (string, []any, error) {
	r := &recorder{db: tx}
	_, err := (&pgTx{ctx: ctx, s: s, q: r}).List(resource, q)
	return r.sql, r.args, err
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

// BoundedMembersForTest is Members as a List asks it of the lists it binds: at most MaxIn+1 members.
func (s *Store) BoundedMembersForTest(ctx context.Context, tx pgx.Tx, e *model.Expr) ([]any, bool, error) {
	return bounded{&pgTx{ctx: ctx, s: s, q: tx}}.Members(e)
}

// ExplainReadForTest is PostgreSQL's plan of the statement Members runs for the list e (a list that names no record is asked on its own
// and bound by a List, so its walk is not in the list's plan).
func (s *Store) ExplainReadForTest(ctx context.Context, tx pgx.Tx, e *model.Expr) (string, error) {
	r := &recorder{db: tx}
	if _, _, err := (&pgTx{ctx: ctx, s: s, q: r}).Members(e); err != nil {
		return "", err
	}
	rows, err := tx.Query(ctx, "EXPLAIN "+r.sql, r.args...)
	if err != nil {
		return "", err
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return strings.Join(lines, "\n"), err
}

// NamingSQLForTest is, for each input table the store has (by resource name), the SELECT of the rows the mask of an erase of ids of resource
// takes (the WHERE of namingInput), and its parameters.
func (s *Store) NamingSQLForTest(resource string, ids []string) (map[string]string, map[string][]any) {
	sqls, params := map[string]string{}, map[string][]any{}
	for _, it := range inputTables {
		if at, ok := s.tables[it.resource]; ok {
			where, args := namingInput(it, s.tables[resource], ids)
			sqls[it.resource], params[it.resource] = "SELECT id FROM "+at.name+" WHERE input IS NOT NULL AND ("+where+")", args
		}
	}
	return sqls, params
}

type recorder struct {
	db
	sql  string
	args []any
}

func (r *recorder) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	r.sql, r.args = sql, args
	return r.db.QueryRow(ctx, sql, args...)
}

func (r *recorder) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.sql, r.args = sql, args
	return r.db.Query(ctx, sql, args...)
}
