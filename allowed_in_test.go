// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AllowedIn asks the rules through a transaction the caller opened: the question takes no connection of the pool, so a caller that holds the only one
// (a module's issue, which a pool of n deadlocks under n concurrent callers if its question takes a second) is answered; Allowed from the same
// place waits for a connection that is never free.
//
// Law: SessionAsk.asked_keeps_cut
func TestAllowedInTakesNoSecondConnection(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Order{}}
	opts := allowAllSeed(schemas)
	cfg, err := pgxpool.ParseConfig(pgDB(t, schemas, opts...))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), io.Discard, newConfig(append(opts, WithPool(pool))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	ctx := app.carry(context.Background())
	who := Principal{Actor: "ann", Kind: KindPerson}
	req := Request{Resource: "order", Op: OpCreate, New: map[string]any{}}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable}) // the one connection
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := AllowedIn(ctx, tx, req, who); err != nil {
		t.Errorf("AllowedIn with the only connection held by its transaction: %v", err)
	}
	for name, q := range map[string]Request{"a resource that is not there": {Resource: "ghost", Op: OpCreate, New: map[string]any{}}, "a shape no request has": {Resource: "order", Op: OpCreate}} {
		if err := AllowedIn(ctx, tx, q, who); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
	if err := AllowedIn(context.Background(), tx, req, who); !errors.Is(err, ErrForbidden) {
		t.Errorf("a context that is no app's: %v, want a refusal", err)
	}
	var noTx pgx.Tx
	if err := AllowedIn(ctx, noTx, req, who); !errors.Is(err, ErrForbidden) { // W6-SA L1: a refusal, never a panic on the nil transaction
		t.Errorf("a nil transaction: %v, want a refusal", err)
	}
	// the control: the same question through Allowed needs a connection of its own, and the transaction holds the only one
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if err := Allowed(short, req, who); err == nil || errors.Is(err, ErrForbidden) {
		t.Errorf("Allowed with the only connection held: %v, want a failure to ask that is no refusal", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Allowed(ctx, req, who); err != nil {
		t.Errorf("Allowed after the transaction ended: %v", err)
	}
}
