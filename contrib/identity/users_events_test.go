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

// resetOf does what a password reset does to the user uid in its own Do (the stamp of the credential change, the tokens revoked) and then
// ends the keys after the commit, as the reset does.
func resetOf(t *testing.T, m *Module, uid string) {
	t.Helper()
	ctx := appCtx(m)
	err := m.asPerson(ctx, writeProof, uid, func(tx z0.Tx) error {
		if err := patchUser(tx, uid, map[string]any{"credentials_changed_at": instant(tx)}); err != nil {
			return err
		}
		return revokeTokensOf(ctx, tx.SQL(), uid)
	})
	if err != nil {
		t.Fatal(err)
	}
	m.endLeftKeys(ctx, uid)
}

// `init --owner` makes the first owner with a context that is no app's: it works and leaves no event (the first owner is made before any handler can
// match); CreateUser with the same context cannot leave the event of its create, so it makes no user and says why.
func TestInitOwnerMakesNoEvent(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background() // a context that is no app's
	id, created, err := m.ownerLookup(ctx, "owner@example.com")
	if err != nil || !created || id == "" {
		t.Fatalf("init --owner with a new address: %q %v %v", id, created, err)
	}
	if _, err := m.CreateUser(ctx, "bob@example.com", true); err == nil || !strings.Contains(err.Error(), "z0.Do") {
		t.Errorf("CreateUser with a context that is no app's: %v, want the error of z0.Do", err)
	}
	var n int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email = 'bob@example.com'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the user of a create whose event could not be left: %d %v, want none", n, err)
	}
	operatorReady(m.pool) // AddUser is judged by the rows in force: the app of the helper puts them there
	if _, err := AddUser(ctx, m.pool, "cy@example.com", "correct horse battery"); err != nil {
		t.Errorf("AddUser needs no app of the caller: %v", err)
	}
}

// ResetSecondFactor clears mfa_confirmed_at with the factor, as a write of the user (the version moves), and leaves no event: it runs with no app.
func TestResetSecondFactorClearsTheField(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	id := signed(t, m, "ann@example.com", "correct horse battery", true)
	if _, err := m.pool.Exec(ctx, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) VALUES ($1, 'x', now())`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pool.Exec(ctx, `UPDATE users SET mfa_confirmed_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	operatorReady(m.pool)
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
