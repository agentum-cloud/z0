// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// The value a handler or a verifier panics with may hold what the app holds (a token, a record): it reaches an error, a row and a log by its
// type only. (The analyzer panicvalue of internal/z0vet keeps every recover of the module so.)
const panicSecret = "tok-SECRET-4711"

// A handler that panics: the error of the call, which the runner logs and stores, names the handler and the type of the value, never the value.
func TestAHandlerPanicNamesTheTypeNotTheValue(t *testing.T) {
	t.Parallel()
	err := callHandler(context.Background(), Handler{Name: "charge", Func: func(context.Context, http.Handler, Event) error { panic(panicSecret) }}, nil, Event{})
	if err == nil || !strings.Contains(err.Error(), "handler charge:") || !strings.Contains(err.Error(), "panicked") || !strings.Contains(err.Error(), "string") {
		t.Fatalf("the error of a panicking handler: %v", err)
	}
	if strings.Contains(err.Error(), panicSecret) {
		t.Errorf("the error holds the value of the panic: %v", err)
	}
}

// The same panic, with PostgreSQL: the row of the outbox a handler fails on holds the type of the value in last_error, never the value.
func TestAHandlerPanicIsStoredAsItsTypeInLastError(t *testing.T) {
	boom := Handler{Name: "boom", Attempts: 1, Resources: []string{"beacon"}, Func: func(context.Context, http.Handler, Event) error { panic(panicSecret) }}
	a, pool, _ := wroteApp(t, WithHandler(boom))
	ctx := a.carry(t.Context())
	id := model.NewID()
	if err := inTx(t, pool, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, putBeacon, id, "a"); err != nil {
			return err
		}
		return Wrote(ctx, tx, Request{Resource: "beacon", Op: OpCreate, New: map[string]any{"id": id}})
	}); err != nil {
		t.Fatal(err)
	}
	var status, last string
	until(t, "the row is dead", func() bool {
		var lerr *string
		if err := pool.QueryRow(t.Context(), `SELECT status, last_error FROM z0_outbox WHERE handler = 'boom'`).Scan(&status, &lerr); err != nil || lerr == nil {
			return false
		}
		last = *lerr
		return status == model.MsgDead
	})
	if strings.Contains(last, panicSecret) || !strings.Contains(last, "string") || !strings.Contains(last, "handler boom:") {
		t.Errorf("last_error is %q: want the handler and the type of the value, never the value", last)
	}
}

// A verifier that panics with the token in its value: the error of the call, which reaches a log, no longer holds it.
func TestAVerifierPanicNamesTheTypeNotTheToken(t *testing.T) {
	t.Parallel()
	a := authConfig{verify: func(_ context.Context, token string) (Principal, error) { panic("bad token " + token) }}
	_, err := a.call(t.Context(), panicSecret)
	if err == nil || !strings.Contains(err.Error(), errPanic.Error()) || !strings.Contains(err.Error(), "string") {
		t.Fatalf("the error of a panicking verifier: %v", err)
	}
	if strings.Contains(err.Error(), panicSecret) {
		t.Errorf("the error holds the token: %v", err)
	}
}
