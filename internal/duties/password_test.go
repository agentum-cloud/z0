// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package duties

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type recordRole struct {
	pgx.Tx
	statement string
}

func (r *recordRole) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	r.statement = sql
	return r.Tx.Exec(ctx, sql, args...)
}

func TestRoleStatementsCarryOnlyTheVerifier(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := pgx.Connect(ctx, pgtest.DSN())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	cfg := db.Config()
	cfg.User = "z0_login_" + strings.ToLower(rand.Text())
	defer func() {
		if _, err := db.Exec(ctx, "DROP ROLE IF EXISTS "+ident(cfg.User)); err != nil {
			t.Error(err)
		}
	}()
	for _, create := range []bool{true, false} {
		cfg.Password = rand.Text()
		err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			r := &recordRole{Tx: tx}
			e := RolePassword(ctx, r, cfg.User, cfg.Password, create)
			if strings.Contains(r.statement, cfg.Password) || !strings.Contains(r.statement, "SCRAM-SHA-256$") {
				t.Error("unsafe role statement")
			}
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		login, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		_ = login.Close(ctx)
	}
}
