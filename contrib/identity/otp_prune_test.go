// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// W6-AF3 (PRIVACY-1): the hourly prune deletes the codes of a mail that have expired, used or not, of a user or of none. A code of no user holds
// an address nothing else removes: a stranger's /otp, the sign-up or the change to a taken address.

// putCode inserts a code of the user (nil: none) for the address, made at created and ending at expires (SQL instants), and returns its id.
func putCode(t *testing.T, pool *pgxpool.Pool, user any, email, created, expires string) (id string) {
	t.Helper()
	err := pool.QueryRow(context.Background(), `INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, created_at, expires_at)
		VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), encode(sha256(gen_random_uuid()::text::bytea), 'hex'), $1, $2, 'reset', `+created+`, `+expires+`)
		RETURNING id::text`, user, email).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// An expired code of no user is gone after one prune; a live one stays.
func TestThePruneDeletesAnExpiredCodeOfNoUserAndKeepsALiveOne(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	expired := putCode(t, pool, nil, "stranger@example.org", "now() - interval '11 minutes'", "now() - interval '1 minute'")
	live := putCode(t, pool, nil, "stranger@example.org", "now()", "now() + interval '10 minutes'")
	if _, err := m.prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "otp", "id = $1", expired); n != 0 {
		t.Error("the expired code of no user is still there after the prune")
	}
	if n := countWhere(t, pool, "otp", "id = $1", live); n != 1 {
		t.Error("the prune deleted a live code")
	}
}

// Offboard.raise: an expired code of a user is gone after the prune, and the user's next mark is still above every row left. The code was the
// newest row of the user (made last, with a shorter life: the setting was lowered), so it was what issued_max read; the mark keeps its own value,
// so the delete lowers none, and a mark asked lower after it still rises above issued_max.
func TestAnExpiredCodeOfAUserGoesAndTheNextMarkIsStillAboveEveryRowLeft(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	live := putCode(t, pool, uid, "ann@example.com", "now() - interval '2 minutes'", "now() + interval '8 minutes'")
	gone := putCode(t, pool, uid, "ann@example.com", "now() - interval '1 minute'", "now() - interval '1 second'")
	exec(t, pool, `UPDATE users SET sessions_valid_after = now() - interval '1 day' WHERE id = $1`, uid) // a mark, raised above the newest row
	if n := countWhere(t, pool, "users", "id = $1 AND sessions_valid_after > (SELECT created_at FROM otp WHERE id = $2)", uid, gone); n != 1 {
		t.Fatal("the first mark is not above the expired code, the newest row of the user")
	}
	var first string
	if err := pool.QueryRow(context.Background(), `SELECT sessions_valid_after::text FROM users WHERE id = $1`, uid).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if _, err := m.prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	if countWhere(t, pool, "otp", "id = $1", gone) != 0 || countWhere(t, pool, "otp", "id = $1", live) != 1 {
		t.Fatal("the prune did not take the expired code alone")
	}
	exec(t, pool, `UPDATE users SET sessions_valid_after = now() - interval '2 days' WHERE id = $1`, uid) // the next mark, asked lower
	if n := countWhere(t, pool, "users", `id = $1 AND sessions_valid_after >= $2::timestamptz AND sessions_valid_after > identity.issued_max(id)
		AND sessions_valid_after > (SELECT max(created_at) FROM otp WHERE user_id = $1)`, uid, first); n != 1 {
		t.Error("the next mark is below the first one or below a row left of the user")
	}
}

// The audit's probe aud-privacy-1: a code of /otp for an unknown address and one of a sign-up of a taken address, both expired 400 days ago, are
// gone after one prune.
func TestAStrangersCodesAreGoneAfterThePrune(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	if c, b, _ := post(m, "/auth/otp", "192.0.2.1:1", map[string]string{"email": "stranger@example.org", "purpose": "reset"}); c != 202 {
		t.Fatalf("/otp for an unknown address: %d %s", c, b)
	}
	if c, b, _ := post(m, "/auth/signup", "192.0.2.2:1", cr("ann@example.com", goodPassword)); c != 202 {
		t.Fatalf("the sign-up of a taken address: %d %s", c, b)
	}
	if n := countWhere(t, pool, "otp", "user_id IS NULL"); n != 2 {
		t.Fatalf("%d codes of no user, want the two", n)
	}
	exec(t, pool, `UPDATE otp SET created_at = created_at - interval '400 days', expires_at = expires_at - interval '400 days' WHERE user_id IS NULL`)
	if _, err := m.prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "otp", "user_id IS NULL"); n != 0 {
		t.Errorf("%d codes of no user aged 400 days are still there after the prune", n)
	}
}
