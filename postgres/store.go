// Package postgres is the PostgreSQL Store of z0. Its tables are the ones
// z0.SQL writes. Every write runs at SERIALIZABLE and is retried when
// PostgreSQL asks for it.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// maxAttempts bounds the retries of a write that PostgreSQL could not serialize.
// ponytail: no back-off between attempts; add jitter if contention shows it is needed.
const maxAttempts = 10

type table struct {
	r      z0.Resource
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

// New returns a Store over pool for rs, which must already have its tables (see z0.SQL).
func New(pool *pgxpool.Pool, rs []z0.Resource) (*Store, error) {
	if _, err := z0.SQL(rs); err != nil { // validates rs
		return nil, err
	}
	s := &Store{pool: pool, tables: map[string]*table{}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, r := range rs {
		var exists bool
		if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", `"`+r.Plural+`"`).Scan(&exists); err != nil {
			return nil, fmt.Errorf("postgres: looking for the table of %q: %w", r.Name, err)
		}
		if !exists {
			return nil, fmt.Errorf("postgres: the table %q of resource %q does not exist; run the DDL of z0.SQL first", r.Plural, r.Name)
		}
		t := &table{r: r, name: `"` + r.Plural + `"`, cols: map[string]bool{}, unique: map[string]string{}}
		for _, u := range r.UniqueIndexes() {
			t.unique[u.Name] = u.Field
		}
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

// fail turns the violation of a unique index into the ConflictError of its field.
func (t *table) fail(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		if field, ok := t.unique[pe.ConstraintName]; ok {
			return &z0.ConflictError{Field: field}
		}
	}
	return err
}

func (s *Store) table(resource string) (*table, error) {
	t := s.tables[resource]
	if t == nil {
		return nil, fmt.Errorf("postgres: unknown resource %q", resource)
	}
	return t, nil
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// uuid parses an id; ok is false for text that is no UUID, which no record has.
func uuid(id string) (u [16]byte, ok bool) {
	var p pgtype.UUID
	if err := p.Scan(id); err != nil || !p.Valid {
		return u, false
	}
	return p.Bytes, true
}

// rows reads every row of a query into records.
func (t *table) rows(ctx context.Context, q querier, sql string, args ...any) ([]z0.Record, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []z0.Record
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		out = append(out, t.r.FromValues(vals))
	}
	return out, rows.Err()
}

// find returns the record with id; live restricts it to the not deleted ones.
func (t *table) find(ctx context.Context, q querier, id string, live bool) (z0.Record, bool, error) {
	u, ok := uuid(id)
	if !ok {
		return nil, false, nil
	}
	sql := t.sel + ` WHERE "id" = $1`
	if live {
		sql += ` AND "deleted_at" IS NULL`
	}
	recs, err := t.rows(ctx, q, sql, u)
	if err != nil || len(recs) == 0 {
		return nil, false, err
	}
	return recs[0], true, nil
}

func (t *table) write(ctx context.Context, tx pgx.Tx, rec z0.Record) error {
	_, err := tx.Exec(ctx, t.update, t.r.Values(rec)...)
	return err
}

// ops maps the operators of a Filter to SQL; the names are a fixed set.
var ops = map[string]string{"eq": "=", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

func (s *Store) List(ctx context.Context, resource string, q z0.Query) ([]z0.Record, error) {
	t, err := s.table(resource)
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
		where = append(where, `"deleted_at" IS NULL`)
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
		id, idok := uuid(q.After.ID)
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
	recs, err := t.rows(ctx, s.pool, sql, args...)
	if recs == nil {
		recs = []z0.Record{}
	}
	return recs, err
}

func (s *Store) Get(ctx context.Context, resource, id string) (z0.Record, bool, error) {
	t, err := s.table(resource)
	if err != nil {
		return nil, false, err
	}
	return t.find(ctx, s.pool, id, true)
}

func (s *Store) Create(ctx context.Context, resource string, rec z0.Record, by z0.Stamp) (z0.Record, error) {
	t, err := s.table(resource)
	if err != nil {
		return nil, err
	}
	var out z0.Record
	err = s.run(ctx, func(tx pgx.Tx) error {
		out = z0.StampCreate(rec, by)
		_, err := tx.Exec(ctx, t.insert, t.r.Values(out)...)
		return err
	})
	return out, t.fail(err)
}

func (s *Store) Update(ctx context.Context, resource, id string, rec z0.Record, by z0.Stamp, ifMatch int64) (z0.Record, bool, error) {
	return s.change(ctx, resource, id, true, ifMatch, func(old z0.Record) z0.Record { return z0.StampUpdate(old, rec, by) })
}

func (s *Store) Delete(ctx context.Context, resource, id string, by z0.Stamp, ifMatch int64) (bool, error) {
	_, ok, err := s.change(ctx, resource, id, true, ifMatch, func(old z0.Record) z0.Record { return z0.StampDelete(old, by) })
	return ok, err
}

func (s *Store) Restore(ctx context.Context, resource, id string, by z0.Stamp) (z0.Record, bool, error) {
	return s.change(ctx, resource, id, false, 0, func(old z0.Record) z0.Record { return z0.StampRestore(old, by) })
}

// change reads a record, derives its replacement and writes it, in one
// SERIALIZABLE transaction. live true needs a live record, false a deleted one.
// A set ifMatch must be the version read inside the transaction, so a writer
// that got in between makes this one fail (40001, retried, then the check fails).
func (s *Store) change(ctx context.Context, resource, id string, live bool, ifMatch int64, next func(old z0.Record) z0.Record) (z0.Record, bool, error) {
	t, err := s.table(resource)
	if err != nil {
		return nil, false, err
	}
	var out z0.Record
	var found bool
	err = s.run(ctx, func(tx pgx.Tx) error {
		out, found = nil, false
		old, ok, err := t.find(ctx, tx, id, live)
		if err != nil {
			return err
		}
		if _, deleted := old["deleted_at"]; !live && ok && !deleted { // Restore of a live record
			ok = false
		}
		if !ok {
			return nil
		}
		if ifMatch != 0 && z0.Version(old) != ifMatch {
			return z0.ErrPreconditionFailed
		}
		out, found = next(old), true
		return t.write(ctx, tx, out)
	})
	if err != nil { // no record when the write failed
		return nil, false, t.fail(err)
	}
	return out, found, nil
}

// run executes fn in a SERIALIZABLE transaction. It retries on 40001 and 40P01
// (up to maxAttempts) and once on 23505 and 23P01.
func (s *Store) run(ctx context.Context, fn func(tx pgx.Tx) error) error {
	serial, unique := 0, 0
	for {
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, fn)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) {
			return err
		}
		switch pe.Code {
		case "40001", "40P01":
			if serial++; serial < maxAttempts {
				continue
			}
		case "23505", "23P01":
			if unique++; unique < 2 {
				continue
			}
		}
		return err
	}
}
