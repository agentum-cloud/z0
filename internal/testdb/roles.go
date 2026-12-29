// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package testdb

import (
	"context"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func Roles(t testing.TB) (string, func(string) string) {
	t.Helper()
	prefix := "z0_" + strings.ReplaceAll(model.NewID(), "-", "")
	t.Cleanup(func() {
		ctx := context.Background()
		db, err := pgx.Connect(ctx, pgtest.DSN())
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = db.Close(ctx) }()
		for _, suffix := range []string{"biz", "ctl", "mig", "inst"} {
			if _, err := db.Exec(ctx, "DROP ROLE IF EXISTS "+prefix+suffix); err != nil {
				t.Error(err)
			}
		}
	})
	ctx := context.Background()
	db, err := pgx.Connect(ctx, pgtest.DSN())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	if err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := duties.RolePassword(ctx, tx, prefix+"inst", prefix, true); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "ALTER ROLE "+prefix+"inst CREATEROLE")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	u := pgtest.Scratch(t, "OWNER "+prefix+"inst")
	env := map[string]string{"Z0_PROTECTED": "1"}
	for k, suffix := range map[string]string{"Z0_INSTALLER_DATABASE_URL": "inst", "DATABASE_URL": "biz", "Z0_CONTROL_DATABASE_URL": "ctl", "Z0_MIGRATOR_DATABASE_URL": "mig"} {
		v, _ := url.Parse(u)
		v.User = url.UserPassword(prefix+suffix, prefix)
		env[k] = v.String()
	}
	return u, func(k string) string { return env[k] }
}

// Protected selects the same suites with real runtime logins.
func Protected() bool { return os.Getenv("Z0_TEST_PROTECTED") == "1" }

// Split installs the platform first, then applies the application SQL as migrator.
func Split(t testing.TB, platform, business string, tune func(*pgxpool.Config)) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	admin, get := Roles(t)
	ctx := context.Background()
	ddl := func(...string) (string, error) { return platform, nil }
	if err := duties.Install(ctx, get, ddl, strings.Contains(platform, `"audits"`), true); err != nil {
		t.Fatal(err)
	}
	db, err := pgx.Connect(ctx, get("Z0_MIGRATOR_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, business)
	_ = db.Close(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pool := func(key string) *pgxpool.Pool {
		cfg, err := pgxpool.ParseConfig(get(key))
		if err != nil {
			t.Fatal(err)
		}
		cfg.MaxConns = MaxConns
		if tune != nil && key == "DATABASE_URL" {
			tune(cfg)
		}
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	b := pool("DATABASE_URL")
	control := pool("Z0_CONTROL_DATABASE_URL")
	fixtures.Store(b, fixture{admin, get("Z0_MIGRATOR_DATABASE_URL"), control})
	t.Cleanup(func() { fixtures.Delete(b) })
	return b, control
}

type fixture struct {
	admin, migrator string
	control         *pgxpool.Pool
}

var fixtures sync.Map

func Control(b *pgxpool.Pool) *pgxpool.Pool {
	if v, ok := fixtures.Load(b); ok {
		return v.(fixture).control
	}
	return nil
}
func Migrator(t testing.TB, b *pgxpool.Pool) *pgxpool.Pool {
	return fixturePool(t, b, true)
}

// Fixture is for a test that changes the database behind the program's back.
func Fixture(t testing.TB, b *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	return fixturePool(t, b, false)
}
func fixturePool(t testing.TB, b *pgxpool.Pool, migrator bool) *pgxpool.Pool {
	raw, ok := fixtures.Load(b)
	if !ok {
		return b
	}
	url := raw.(fixture).admin
	if migrator {
		url = raw.(fixture).migrator
	}
	db, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// Reconnect carries the fixture across a change of business connection settings.
func Reconnect(t testing.TB, b, next *pgxpool.Pool) {
	if v, ok := fixtures.Load(b); ok {
		fixtures.Store(next, v)
		t.Cleanup(func() { fixtures.Delete(next) })
	}
}
