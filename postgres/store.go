// Package postgres is the PostgreSQL Store of z0. Its tables are the ones
// z0.SQL writes. Every write runs at SERIALIZABLE and is retried when
// PostgreSQL asks for it.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	name   string // quoted
	sel    string // SELECT <columns> FROM <table>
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
	for _, r := range rs {
		t := &table{r: r, name: `"` + r.Plural + `"`}
		var cols, marks, sets []string
		for i, c := range r.Columns() {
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

func (s *Store) List(ctx context.Context, resource, after string, limit int) ([]z0.Record, error) {
	t, err := s.table(resource)
	if err != nil {
		return nil, err
	}
	var cursor any // nil: from the start
	if after != "" {
		u, ok := uuid(after)
		if !ok {
			return nil, z0.ErrBadCursor
		}
		var one int
		err := s.pool.QueryRow(ctx, `SELECT 1 FROM `+t.name+` WHERE "id" = $1`, u).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, z0.ErrBadCursor
		}
		if err != nil {
			return nil, err
		}
		cursor = u
	}
	// the order is the one of the index z0.SQL creates: oldest first, id breaks ties
	recs, err := t.rows(ctx, s.pool, t.sel+` WHERE "deleted_at" IS NULL AND ($1::uuid IS NULL OR ("created_at", "id") >
		(SELECT "created_at", "id" FROM `+t.name+` WHERE "id" = $1::uuid)) ORDER BY "created_at", "id" LIMIT $2`, cursor, limit)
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
	return out, err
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
	return out, found, err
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
