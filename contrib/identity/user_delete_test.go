// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The delete of a user (the tests that need the browser's pages and the module's internals; the others are user_delete_z0_test.go): a session names its user by an edge, and
// a login of a deleted user makes no record.

// A login and a browser login each make a record whose user is an edge: the column user_id is a uuid with a foreign key to users, and holds the user.
func TestASessionNamesItsUserByAnEdge(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := browse(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	if w = a.login(reqID(w), "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the browser login: %d", w.Code)
	}
	if _, err := m.loginPair(appCtx(m), ann, storedHash(t, pool, ann), amrPassword); err != nil {
		t.Fatalf("the API login: %v", err)
	}
	for _, kind := range []string{sessionBrowser, sessionLogin} {
		if n := countWhere(t, pool, "sessions", "kind = $1 AND user_id = $2::uuid AND deleted_at IS NULL", kind, ann); n != 1 {
			t.Errorf("%d records of kind %s name ann by user_id, want 1", n, kind)
		}
	}
	if n := countRows(t, pool, `SELECT count(*) FROM pg_constraint WHERE conrelid = 'public.sessions'::regclass AND contype = 'f' AND confrelid = 'public.users'::regclass`); n != 1 {
		t.Errorf("%d foreign keys from sessions to users, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'sessions' AND column_name = 'user_id' AND data_type = 'uuid'`); n != 1 {
		t.Errorf("sessions.user_id is not a uuid column")
	}
}

// A user deleted after the password check and before the issue gets no token and no record: the insert of the token asks that the user can act
// (canActSQL), so the answer is errCannotAct and nothing is written. The record is not the guard: a create of a session by the module's own Do that
// names a deleted user is refused by check A of its edge (422 unknown_reference), the same answer as a user that was never there.
// Law: SessionRecord.user_delete_ends_records (world item 9: the issue's own read of the user).
func TestALoginOfADeletedUserMakesNoRecord(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	checked := storedHash(t, pool, ann) // the hash the check compared, before the delete
	exec(t, pool, `UPDATE users SET deleted_at = now() WHERE id = $1::uuid`, ann)
	ctx := appCtx(m)
	// the record is made first (the tokens name it): check A of its edge refuses a deleted user, as the tokens' own read would
	if _, err := m.loginPair(ctx, ann, checked, amrPassword); !errors.Is(err, errCannotAct) && z0.Code(err) != "unknown_reference" {
		t.Errorf("the login of a deleted user: %v, want errCannotAct or unknown_reference", err)
	}
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid", ann); n != 0 {
		t.Errorf("%d token rows for a deleted user", n)
	}
	if n := countWhere(t, pool, "sessions", "user_id = $1::uuid", ann); n != 0 {
		t.Errorf("%d session records for a deleted user", n)
	}
	err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		_, e := tx.Create("session", map[string]any{"id": newUUID(), "user_id": ann, "kind": sessionLogin})
		return e
	})
	if z0.Code(err) != "unknown_reference" {
		t.Errorf("a module's create of a session that names a deleted user: %v (code %q), want unknown_reference", err, z0.Code(err))
	}
	if n := countWhere(t, pool, "sessions", "user_id = $1::uuid", ann); n != 0 {
		t.Errorf("%d session records after the refused create", n)
	}
}
