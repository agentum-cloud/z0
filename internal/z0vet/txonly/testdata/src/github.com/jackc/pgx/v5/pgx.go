// Package pgx is the part of pgx that the analyzer looks at, with the same names and import path.
package pgx

import "context"

type TxIsoLevel string

const (
	Serializable   TxIsoLevel = "serializable"
	RepeatableRead TxIsoLevel = "repeatable read"
	ReadCommitted  TxIsoLevel = "read committed"
)

type TxAccessMode string

const (
	ReadWrite TxAccessMode = "read write"
	ReadOnly  TxAccessMode = "read only"
)

type TxDeferrableMode string

const Deferrable TxDeferrableMode = "deferrable"

type TxOptions struct {
	IsoLevel       TxIsoLevel
	AccessMode     TxAccessMode
	DeferrableMode TxDeferrableMode
	BeginQuery     string
}

type Row interface{ Scan(dest ...any) error }

type Rows interface{ Close() }

type Tag struct{}

type Tx interface {
	Exec(ctx context.Context, sql string, args ...any) (Tag, error)
	Query(ctx context.Context, sql string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) Row
}

type Conn struct{}

func (*Conn) Exec(ctx context.Context, sql string, args ...any) (Tag, error) { return Tag{}, nil }
func (*Conn) Query(ctx context.Context, sql string, args ...any) (Rows, error) {
	return nil, nil
}
func (*Conn) QueryRow(ctx context.Context, sql string, args ...any) Row { return nil }

type Beginner interface {
	Begin(ctx context.Context) (Tx, error)
	BeginTx(ctx context.Context, opts TxOptions) (Tx, error)
}

func BeginFunc(ctx context.Context, db Beginner, fn func(Tx) error) error { return nil }

func BeginTxFunc(ctx context.Context, db Beginner, opts TxOptions, fn func(Tx) error) error {
	return nil
}
