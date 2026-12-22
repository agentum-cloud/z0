// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0/pgtest"
)

// 19.13e, 941 (Passkey.opts_commutes): the anonymous options of a passkey login insert their challenge at READ COMMITTED, as one blind INSERT ... VALUES
// (the database's default is serializable here, so a statement that does not name its level would run at it). The anomaly it rules out is the false
// pivot: at SERIALIZABLE every committed insert of a flood stays tracked while an older transaction is open, and PostgreSQL cancels another user's
// SERIALIZABLE write for it (SQLSTATE 40001, 18.8-P1b); at READ COMMITTED the insert is in no dependency cycle. Two requests make two rows, the
// UNIQUE index passkey_challenge_digest_key still refuses a repeated digest (23505, never a second row), and the replay and the race of one answer stay
// refused (TestAPasskeyChallengeServesOnceAndItsOwnCeremony).
func TestThePasskeyOptionsInsertRunsAtReadCommitted(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes a setting of the database and adds a trigger
	r := newTokRig(t)
	ctx := context.Background()
	for _, q := range []string{
		`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = serializable', current_database()); END $$`,
		`CREATE TABLE identity.iso_log (op text, iso text)`,
		`CREATE FUNCTION identity.iso_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO identity.iso_log VALUES (TG_TABLE_NAME || ' ' || TG_OP, current_setting('transaction_isolation')); RETURN NULL; END $$`,
		`CREATE TRIGGER iso_note AFTER INSERT ON passkey_challenge FOR EACH ROW EXECUTE FUNCTION identity.iso_note()`,
	} {
		r.sql(t, q)
	}
	r.pool.Reset() // the new connections take the database's default
	var def string
	if err := r.pool.QueryRow(ctx, `SHOW default_transaction_isolation`).Scan(&def); err != nil || def != "serializable" {
		t.Fatalf("the control: the connections' default_transaction_isolation is %q (%v), want serializable", def, err)
	}
	_, a := r.passkeyOptions(t, "")
	_, b := r.passkeyOptions(t, "")
	if s(a, "challenge") == "" || s(a, "challenge") == s(b, "challenge") {
		t.Fatalf("two options requests answered %v and %v, want two challenges", a, b)
	}
	rows, err := r.pool.Query(ctx, `SELECT op, iso FROM identity.iso_log`)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Op, Iso string }])
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 2 {
		t.Fatalf("%d inserts of passkey_challenge noted, want the two", len(ops))
	}
	for _, o := range ops {
		if o.Iso != "read committed" {
			t.Errorf("an options insert ran at %s, want read committed", o.Iso)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM passkey_challenge WHERE purpose = 'authentication'`); n != 2 {
		t.Errorf("%d challenges after two requests, want two rows", n)
	}
	// the unique index stays: a row with a digest that is there is refused, and no second row is made
	_, err = r.pool.Exec(ctx, `INSERT INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at)
		SELECT digest, purpose, bound, session, rp_id, expires_at FROM passkey_challenge LIMIT 1`)
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23505" || pe.ConstraintName != "passkey_challenge_digest_key" {
		t.Errorf("a repeated digest: %v, want 23505 on passkey_challenge_digest_key", err)
	}
	if n := r.count(t, `SELECT count(*) FROM passkey_challenge WHERE purpose = 'authentication'`); n != 2 {
		t.Errorf("%d challenges after the refused insert, want the two", n)
	}
}
