// Package pgxpool is the part of pgxpool that the analyzer looks at, with the same names and import path.
package pgxpool

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type Pool struct{}

func (*Pool) Exec(ctx context.Context, sql string, args ...any) (pgx.Tag, error) {
	return pgx.Tag{}, nil
}
func (*Pool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return nil, nil
}
func (*Pool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row { return nil }
func (*Pool) Begin(ctx context.Context) (pgx.Tx, error)                     { return nil, nil }
func (*Pool) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	return nil, nil
}
func (*Pool) CopyFrom(ctx context.Context, table string) (int64, error) { return 0, nil }

type Conn struct{}

func (*Conn) Exec(ctx context.Context, sql string, args ...any) (pgx.Tag, error) {
	return pgx.Tag{}, nil
}
