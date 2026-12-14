// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// An open serializable write transaction, in the module's database or in any other of the server, must not slow a login or the API
// GET of a user: the reads of the module wait for nothing (a DEFERRABLE read waits for every such transaction of the whole server).
//
//testhygiene:serial it measures a latency, which the other tests of the package would add to
func TestAnOpenWriteTransactionStallsNothing(t *testing.T) {
	r := newRig(t, []z0.Interface{identity.User{}}, "", nil)
	ctx := context.Background()
	if c, b, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"ann@example.com","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c, b)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE users SET email_verified_at = now()`); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := r.pool.QueryRow(ctx, `SELECT id FROM users`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	other, err := pgx.Connect(ctx, identity.AdminURL()) // the database "postgres" of the same server
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close(ctx) }()
	for name, begin := range map[string]func() (pgx.Tx, error){
		"same database":    func() (pgx.Tx, error) { return r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable}) },
		"another database": func() (pgx.Tx, error) { return other.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable}) },
	} {
		tx, err := begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
			t.Fatal(err)
		}
		// A wait for the open transaction would end only when the timer ends it, so the test asks whether the answers came while it was still
		// open (never how fast: a loaded machine takes seconds for a login, 1.4 s was seen); the timer is long against any load.
		var ended atomic.Bool
		timer := time.AfterFunc(20*time.Second, func() { ended.Store(true); _ = tx.Rollback(ctx) })
		start := time.Now()
		if c, b, _ := r.do(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`, "X-Forwarded-For", fmt.Sprint(name)); c != 200 {
			t.Errorf("%s: login %d %s", name, c, b)
		}
		login := time.Since(start)
		start = time.Now()
		if c, b, _ := r.do(t, "GET", "/users/"+id, "t-"+id, ""); c != 200 || !strings.Contains(b, id) {
			t.Errorf("%s: GET %d %s", name, c, b)
		}
		get := time.Since(start)
		if ended.Load() {
			t.Errorf("%s: login took %v, GET %v: they waited for the write transaction to end", name, login, get)
		}
		timer.Stop()
		_ = tx.Rollback(ctx)
	}
}
