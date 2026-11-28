// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package postgres is the PostgreSQL Store of z0. Its tables are the ones
// migrate.DDL writes. Every write transaction runs at SERIALIZABLE and is run again
// when PostgreSQL asks for it.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"
)

// maxAttempts bounds the runs of a transaction that PostgreSQL could not serialize.
const maxAttempts = 10

type table struct {
	r      model.Resource
	cols   map[string]bool   // column names
	unique map[string]string // unique index name to its field
	name   string            // quoted
	sel    string            // SELECT <columns> FROM <table>
	insert string
	update string // UPDATE: every column but id, WHERE id = $1
}

// Store keeps the records of the resources it was built with.
type Store struct {
	pool   *pgxpool.Pool
	tables map[string]*table // by resource name
}

// Config parses a connection URL for a pool that works behind a pooler in transaction mode: the session carries no state, and a request
// whose context ends cancels its statement and keeps the connection, where pgx by default closes it. The deploy rules are in the README,
// "Behind a pooler".
func Config(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: time.Second}
	}
	return cfg, nil
}

// New returns a Store over pool for rs, whose tables must already exist (see migrate.DDL).
func New(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource) (*Store, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	s := &Store{pool: pool, tables: map[string]*table{}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.needTable(ctx, keysTable, "Idempotency-Keys"); err != nil {
		return nil, err
	}
	for _, r := range rs {
		if err := s.needTable(ctx, r.Plural, fmt.Sprintf("resource %q", r.Name)); err != nil {
			return nil, err
		}
		t := &table{r: r, name: `"` + r.Plural + `"`, cols: map[string]bool{}, unique: map[string]string{}}
		for _, u := range r.UniqueIndexes() {
			t.unique[u.Name] = u.Field
		}
		t.unique[r.Plural+"_pkey"] = "id" // a client-chosen id that is taken, even by a deleted record
		var cols, marks, sets []string
		for i, c := range r.Columns() {
			t.cols[c.Name] = true
			q := `"` + c.Name + `"`
			cols = append(cols, q)
			marks = append(marks, fmt.Sprintf("$%d", i+1))
			if i > 0 { // column 0 is id
				sets = append(sets, fmt.Sprintf("%s = $%d", q, i+1))
			}
		}
		t.sel = "SELECT " + strings.Join(cols, ", ") + " FROM " + t.name
		t.insert = "INSERT INTO " + t.name + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
		t.update = "UPDATE " + t.name + " SET " + strings.Join(sets, ", ") + ` WHERE "id" = $1`
		s.tables[r.Name] = t
	}
	return s, nil
}

// keysTable is the table of the Idempotency-Keys; its columns are those of
// model.KeysTable, in order: actor, key, fingerprint, value, created_at.
var (
	keysTable  = model.KeysTable.Name
	keysSelect = quoteAll(model.KeysTable.Columns[2:])
	keysInsert = quoteAll(model.KeysTable.Columns)
	keysMarks  = marks(len(model.KeysTable.Columns))
)

func quoteAll(cs []model.Column) string {
	var q []string
	for _, c := range cs {
		q = append(q, `"`+c.Name+`"`)
	}
	return strings.Join(q, ", ")
}

func marks(n int) string {
	var m []string
	for i := 1; i <= n; i++ {
		m = append(m, fmt.Sprintf("$%d", i))
	}
	return strings.Join(m, ", ")
}

func (s *Store) needTable(ctx context.Context, name, what string) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", `"`+name+`"`).Scan(&exists); err != nil {
		return fmt.Errorf("postgres: looking for the table of %s: %w", what, err)
	}
	if !exists {
		return fmt.Errorf("postgres: the table %q of %s does not exist; run migrate.DDL first", name, what)
	}
	return nil
}

func (s *Store) table(resource string) (*table, error) {
	t := s.tables[resource]
	if t == nil {
		return nil, fmt.Errorf("postgres: unknown resource %q", resource)
	}
	return t, nil
}

// fail turns the violation of a unique index into the ConflictError of its
// field. The error keeps the database's, so the retry rule in run still sees 23505.
func (t *table) fail(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		if field, ok := t.unique[pe.ConstraintName]; ok {
			return &model.ConflictError{Field: field, Err: err}
		}
	}
	return err
}

// db is what a pool and a transaction both do.
type db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// pgTx is the model.Tx of one transaction.
type pgTx struct {
	ctx   context.Context
	s     *Store
	q     db
	write bool
}

// Do runs fn in a SERIALIZABLE transaction, again from the start when PostgreSQL
// cannot serialize it (40001, 40P01, up to maxAttempts runs) and once when a
// unique index says no (23505, 23P01), so a writer that lost a race to the same
// value is told so by the second run.
func (s *Store) Do(ctx context.Context, fn func(tx model.Tx) error) error {
	return s.run(ctx, func(tx pgx.Tx) error { return fn(&pgTx{ctx: ctx, s: s, q: tx, write: true}) })
}

// View runs fn in one read-only REPEATABLE READ transaction, so every read of fn sees the same snapshot and a
// write fails in the database as well as in pgTx. It takes no SIREAD locks, so the read-only anomaly of
// SERIALIZABLE writers stays possible; SERIALIZABLE READ ONLY DEFERRABLE would close it at the price of waiting.
// Each read costs BEGIN, its statement and COMMIT. Only the memory Store is run twice by storetest.Rerun.
func (s *Store) View(ctx context.Context, fn func(tx model.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return fn(&pgTx{ctx: ctx, s: s, q: tx})
	})
}

func (s *Store) run(ctx context.Context, fn func(tx pgx.Tx) error) error {
	serial, unique := 0, 0
	for {
		committing := false // fn is done: what fails next is COMMIT
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
			if err := fn(tx); err != nil {
				return err
			}
			committing = true
			return nil
		})
		var pe *pgconn.PgError
		isPg := errors.As(err, &pe)
		if err != nil && committing && !errors.Is(err, pgx.ErrTxCommitRollback) && !pgconn.SafeToRetry(err) && (!isPg || lostConn(pe)) {
			// No answer to COMMIT (the connection dropped, or the request ended), or the server or the pooler said the
			// connection is gone (a FATAL, or class 08): the transaction may be written. Any other answer (a PgError,
			// a COMMIT the server turned into a rollback, or a context that was done before COMMIT was sent) is final. Never run again: that could write twice.
			return fmt.Errorf("%w: %w", model.ErrOutcomeUnknown, err)
		}
		if !isPg {
			return err
		}
		switch pe.Code {
		case "40001", "40P01":
			if serial++; serial < maxAttempts {
				// a short random pause, longer each time, so the writers that clashed do not clash again at once
				pause := time.Duration(rand.IntN(1<<min(serial, 6))+1) * time.Millisecond
				select {
				case <-time.After(pause):
					continue
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return fmt.Errorf("%w: %w", model.ErrContention, err)
		case "23505", "23P01":
			if unique++; unique < 2 {
				continue
			}
		}
		return err
	}
}

// lostConn is an error that says the connection died, not that the statement failed:
// a backend that was killed (57P01), a pooler's "server conn crashed?" (08P01).
func lostConn(pe *pgconn.PgError) bool {
	return pe.Severity == "FATAL" || pe.SeverityUnlocalized == "FATAL" || strings.HasPrefix(pe.Code, "08")
}

// rows reads the rows of a query into records, up to the one that takes them over model.PageBytes (a page needs no more).
func (t *table) rows(ctx context.Context, q db, sql string, args ...any) ([]model.Record, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Record
	size := 0
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		out = append(out, t.r.FromValues(vals))
		if size += model.RecordSize(out[len(out)-1]); size > model.PageBytes && len(out) > 1 {
			break
		}
	}
	return out, rows.Err()
}

func (tx *pgTx) Get(resource, id string) (model.Record, bool, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, false, err
	}
	u, ok := model.UUIDBytes(id)
	if !ok {
		return nil, false, nil
	}
	recs, err := t.rows(tx.ctx, tx.q, t.sel+` WHERE "id" = $1`, u)
	if err != nil || len(recs) == 0 {
		return nil, false, err
	}
	return recs[0], true, nil
}

func (tx *pgTx) Insert(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	_, err = tx.q.Exec(tx.ctx, t.insert, t.r.Values(rec)...)
	return t.fail(err)
}

func (tx *pgTx) Update(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	tag, err := tx.q.Exec(tx.ctx, t.update, t.r.Values(rec)...)
	if err != nil {
		return t.fail(err)
	}
	if tag.RowsAffected() == 0 {
		return model.ErrNotFound
	}
	return nil
}

// ops maps the operators of a Filter to SQL; the names are a fixed set.
var ops = map[string]string{"eq": "=", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

func (tx *pgTx) List(resource string, q model.Query) ([]model.Record, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, err
	}
	var where []string
	var args []any
	arg := func(v any) string { // a value is always a parameter, never part of the SQL text
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if !q.IncludeDeleted {
		where = append(where, model.LiveSQL)
	}
	for _, f := range q.Filters {
		op, ok := ops[f.Op]
		v, vok := t.r.ColumnValue(f.Field, f.Value)
		if !ok || !vok || !t.cols[f.Field] {
			return nil, fmt.Errorf("postgres: cannot filter %q by %q", f.Field, f.Op)
		}
		where = append(where, `"`+f.Field+`" `+op+" "+arg(v))
	}
	dir, after := "ASC", ">"
	if q.Desc {
		dir, after = "DESC", "<"
	}
	if !t.cols[q.SortField] {
		return nil, fmt.Errorf("postgres: cannot sort by %q", q.SortField)
	}
	if q.After != nil {
		v, ok := t.r.ColumnValue(q.SortField, q.After.Value)
		id, idok := model.UUIDBytes(q.After.ID)
		if !ok || !idok {
			return nil, fmt.Errorf("postgres: the position does not fit the sort")
		}
		where = append(where, fmt.Sprintf(`("%s", "id") %s (%s, %s)`, q.SortField, after, arg(v), arg(id)))
	}
	sql := t.sel
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	sql += fmt.Sprintf(` ORDER BY "%s" %s, "id" %s LIMIT %s`, q.SortField, dir, dir, arg(q.Limit))
	recs, err := t.rows(tx.ctx, tx.q, sql, args...)
	if recs == nil {
		recs = []model.Record{}
	}
	return recs, err
}

func (tx *pgTx) LoadKey(actor, key string, since time.Time) (model.KeyRecord, bool, error) {
	k := model.KeyRecord{Actor: actor, Key: key}
	err := tx.q.QueryRow(tx.ctx, `SELECT `+keysSelect+` FROM "`+keysTable+
		`" WHERE "actor" = $1 AND "key" = $2 AND "created_at" >= $3`, actor, key, since).
		Scan(&k.Fingerprint, &k.Value, &k.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.KeyRecord{}, false, nil
	}
	return k, err == nil, err
}

// SaveKey drops the same key if it is older than since, then inserts: a fresher
// one makes the insert fail on the primary key (23505), and Do runs the
// transaction again, which then finds the key and replays it.
func (tx *pgTx) SaveKey(k model.KeyRecord, since time.Time) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	if _, err := tx.q.Exec(tx.ctx, `DELETE FROM "`+keysTable+`" WHERE "actor" = $1 AND "key" = $2 AND "created_at" < $3`,
		k.Actor, k.Key, since); err != nil {
		return err
	}
	_, err := tx.q.Exec(tx.ctx, `INSERT INTO "`+keysTable+`" (`+keysInsert+`) VALUES (`+keysMarks+`)`, k.Actor, k.Key, k.Fingerprint, k.Value, k.At)
	return err
}

func (tx *pgTx) PurgeKeys(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `DELETE FROM "`+keysTable+`" WHERE "created_at" < $1`, before)
	return int(tag.RowsAffected()), err
}
