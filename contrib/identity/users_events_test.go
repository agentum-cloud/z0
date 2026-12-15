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

// resetOf does what a password reset does to the user uid in its own Do: the stamp of the credential change, the tokens revoked, the keys, grants
// and links deleted (the cut, in that transaction).
func resetOf(t *testing.T, m *Module, uid string) {
	t.Helper()
	ctx := appCtx(m)
	err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		if err := actUser(tx, uid, "proof", map[string]any{"credentials_changed_at": instant(tx)}); err != nil {
			return err
		}
		if err := revokeTokensOf(ctx, tx.SQL(), uid); err != nil {
			return err
		}
		return m.cutRows(tx, uid)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// factorResetOf does what an administrator's factor reset does to the user uid, after the rows judged the administrator, in the module's own Do:
// the mark, the factor and its codes, the keys, grants and links deleted (resetFactor, in that transaction).
func factorResetOf(t *testing.T, m *Module, uid string) {
	t.Helper()
	if err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error { _, err := m.resetFactor(tx, uid); return err }); err != nil {
		t.Fatal(err)
	}
}

// CreateUser with a context that is no app's cannot leave the event of its create, so it makes no user and says why. (The owner the deploy
// declares is made in the declaration's transaction, through the engine, and has its event: TestADeployNamesTheOwnerAndStarts.)
func TestCreateUserOutsideAnAppMakesNoUser(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background() // a context that is no app's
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
