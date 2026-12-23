package policy_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// pgOption makes a database of its own with the tables of schemaFile (`ddl` of the app of the test) and returns z0.WithPool on it, and the
// function that drops it, to defer before the app is closed. With no PostgreSQL it returns an error: the test fails.
func pgOption(schemaFile string) (z0.Option, func(), error) {
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		return nil, func() {}, fmt.Errorf("no PostgreSQL: %w", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_policy_%x", b)
	var pool *pgxpool.Pool
	drop := func() {
		if pool != nil {
			pool.Close()
		}
		_, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = c.Close(ctx)
	}
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return nil, drop, err
	}
	cfg, err := pgxpool.ParseConfig(admin)
	if err != nil {
		return nil, drop, err
	}
	cfg.ConnConfig.Database = name
	if pool, err = pgxpool.NewWithConfig(ctx, cfg); err != nil {
		return nil, drop, err
	}
	schema, err := os.ReadFile(schemaFile)
	if err != nil {
		return nil, drop, err
	}
	if _, err := pool.Exec(ctx, string(schema)); err != nil {
		return nil, drop, err
	}
	return z0.WithPool(pool), drop, nil
}
