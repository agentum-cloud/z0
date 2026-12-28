package policy_test

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/ownertest"
)

// rules is what the owner of these tests puts in force for Doc and Grant.
//
//go:embed testdata/rules.json
var rules []byte

const owner = "olga" // she says who may do what, and makes no record

// The deploy declares the owner by Z0_OWNER, as every app does.
func init() { _ = os.Setenv("Z0_OWNER", owner) }

// opened is an app whose owner has put rules in force. Her requests carry her name, and her token where the app has a login.
func opened(rules []byte, schemas []z0.Interface, opts ...z0.Option) (*z0.App, error) {
	app, err := z0.New(schemas, opts...)
	if err != nil {
		return nil, err
	}
	sign := func(r *http.Request) *http.Request {
		return ownertest.Bearer(owner)(r.WithContext(z0.WithActor(r.Context(), owner)))
	}
	if err := ownertest.PutInForce(app, sign, rules); err != nil {
		app.Close()
		return nil, err
	}
	return app, nil
}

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
