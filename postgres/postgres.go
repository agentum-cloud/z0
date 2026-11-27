// Package postgres is the PostgreSQL Store of z0. Its tables are the ones
// z0.SQL writes. Every write transaction runs at SERIALIZABLE and is run again
// when PostgreSQL asks for it.
//
// The code is in internal/postgres; this package keeps the public names until the public face is closed.
package postgres

import (
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the PostgreSQL Store.
type Store = postgres.Store

// New returns a Store over pool for rs, whose tables must already exist (see z0.SQL).
func New(pool *pgxpool.Pool, rs []model.Resource) (*Store, error) { return postgres.New(pool, rs) }
