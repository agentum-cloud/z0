// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/pgtest"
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

// clientCode is putCode of a sign-up through the client: the code holds signup_client, which a resend of a verify copies.
func clientCode(t *testing.T, pool *pgxpool.Pool, user any, email, client, created, expires string) (id string) {
	t.Helper()
	id = putCode(t, pool, user, email, created, expires)
	exec(t, pool, `UPDATE otp SET purpose = 'verify', signup_client = $2 WHERE id = $1`, id, client)
	return id
}

// Review M1 of W6-AF3: of the expired codes, the prune keeps the newest one that holds a sign-up's client while its user is live and unverified
// (a resend copies the client from it), and deletes the rest: the older codes of that client, a code of that user with no client, and every code of a
// verified or a deleted user, a client's included.
func TestThePruneKeepsTheNewestClientCodeOfAnUnverifiedUserOnly(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	unverified := signed(t, m, "ann@example.com", goodPassword, false)
	verified := signed(t, m, "bob@example.com", goodPassword, true)
	deleted := signed(t, m, "cat@example.com", goodPassword, false)
	older := clientCode(t, pool, unverified, "ann@example.com", "m-door", "now() - interval '3 hours'", "now() - interval '2 hours'")
	newest := clientCode(t, pool, unverified, "ann@example.com", "m-door", "now() - interval '2 hours'", "now() - interval '1 hour'")
	plain := putCode(t, pool, unverified, "ann@example.com", "now() - interval '1 hour'", "now() - interval '1 minute'")
	ofVerified := clientCode(t, pool, verified, "bob@example.com", "m-door", "now() - interval '2 hours'", "now() - interval '1 hour'")
	ofDeleted := clientCode(t, pool, deleted, "cat@example.com", "m-door", "now() - interval '2 hours'", "now() - interval '1 hour'")
	exec(t, pool, `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted)
	if _, err := m.prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string]struct {
		id   string
		kept bool
	}{
		"the newest client code of an unverified user": {newest, true},
		"an older client code of that user":            {older, false},
		"a code of that user with no client":           {plain, false},
		"a client code of a verified user":             {ofVerified, false},
		"a client code of a deleted user":              {ofDeleted, false},
	} {
		if got := countWhere(t, pool, "otp", "id = $1", c.id) == 1; got != c.kept {
			t.Errorf("%s: kept %v after the prune, want %v", what, got, c.kept)
		}
	}
}

// Review L1 of W6-AF3: the prune's delete of the codes runs at READ COMMITTED, named by its own BEGIN where the database's default is serializable
// (a trigger notes the level of every delete of otp). At SERIALIZABLE its scan of the table took a relation-wide SIRead lock, so any send, sign-up,
// judge or change of a code could be aborted (40001) by the hourly prune for nothing; the delete is one statement, which EvalPlanQual keeps sound
// (pruneCodes).
func TestThePruneOfCodesRunsAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx := context.Background()
	putCode(t, pool, nil, "stranger@example.org", "now() - interval '11 minutes'", "now() - interval '1 minute'")
	for _, q := range []string{
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = serializable', current_database()); END $$`,
		`CREATE TABLE identity.iso_log (op text, iso text)`,
		`CREATE FUNCTION identity.iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO identity.iso_log VALUES (TG_OP, current_setting('transaction_isolation')); RETURN NULL; END $$`,
		`CREATE TRIGGER iso_note AFTER DELETE ON otp FOR EACH ROW EXECUTE FUNCTION identity.iso_note()`,
	} {
		exec(t, m.pool, q)
	}
	m.pool.Reset() // the new connections take the database's default
	var def string
	if err := m.pool.QueryRow(ctx, `SHOW default_transaction_isolation`).Scan(&def); err != nil || def != "serializable" {
		t.Fatalf("the control: the connections' default_transaction_isolation is %q (%v), want serializable", def, err)
	}
	if _, err := m.prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	rows, err := m.pool.Query(ctx, `SELECT op, iso FROM identity.iso_log`)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Op, Iso string }])
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("%d deletes of otp noted, want the one expired code", len(ops))
	}
	if ops[0].Iso != "read committed" {
		t.Errorf("the prune's delete of a code ran at %s, want read committed", ops[0].Iso)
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
