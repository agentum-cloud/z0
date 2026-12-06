// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// SET2 S11: the paths that run with no app in their context.

// `init --owner` makes the first owner with a context that is no app's: it works and leaves no event (the first owner is made before any handler can
// match); CreateUser with the same context cannot leave the event of its create, so it makes no user and says why.
func TestInitOwnerMakesNoEvent(t *testing.T) {
	m := newModule(t, newDB(t, nil), nil)
	m.wrote = z0.Wrote // the real call, with a context that is no app's
	ctx := context.Background()
	id, created, err := m.ownerLookup(ctx, "owner@example.com")
	if err != nil || !created || id == "" {
		t.Fatalf("init --owner with a new address: %q %v %v", id, created, err)
	}
	if _, err := m.CreateUser(ctx, "bob@example.com", true); err == nil || !strings.Contains(err.Error(), "z0.Wrote") {
		t.Errorf("CreateUser with a context that is no app's: %v, want the error of z0.Wrote", err)
	}
	var n int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email = 'bob@example.com'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the user of a create whose event could not be left: %d %v, want none", n, err)
	}
	if _, err := AddUser(ctx, m.pool, "cy@example.com", "correct horse battery"); err != nil {
		t.Errorf("AddUser leaves no event and needs no app: %v", err)
	}
}

// ResetSecondFactor clears mfa_confirmed_at with the factor, as a write of the user (the version moves), and leaves no event: it runs with no app.
func TestResetSecondFactorClearsTheField(t *testing.T) {
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	id := signed(t, m, "ann@example.com", "correct horse battery", true)
	if _, err := m.pool.Exec(ctx, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) VALUES ($1, 'x', now())`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pool.Exec(ctx, `UPDATE users SET mfa_confirmed_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	got, err := ResetSecondFactor(ctx, m.pool, "ann@example.com")
	if err != nil || got != id {
		t.Fatalf("ResetSecondFactor: %q %v", got, err)
	}
	var at *string
	var version int
	if err := m.pool.QueryRow(ctx, `SELECT mfa_confirmed_at::text, version FROM users WHERE id = $1`, id).Scan(&at, &version); err != nil || at != nil || version != 2 {
		t.Errorf("after the reset: mfa_confirmed_at %v, version %d (%v), want null and 2", at, version, err)
	}
}
